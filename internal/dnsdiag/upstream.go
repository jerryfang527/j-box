package dnsdiag

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// dnsQueryID generates a monotonically increasing DNS transaction ID.
var dnsQueryID atomic.Uint32

func nextDNSQueryID() uint16 {
	id := uint16(dnsQueryID.Add(1) & 0xffff)
	if id == 0 {
		id = 1
	}
	return id
}

// buildDNSQuery encodes a standard recursive A/AAAA query for domain.
func buildDNSQuery(domain string, qtype uint16) ([]byte, uint16, error) {
	domain = strings.TrimSuffix(strings.TrimSpace(domain), ".")
	if domain == "" {
		return nil, 0, errors.New("empty domain")
	}
	id := nextDNSQueryID()
	buf := make([]byte, 12, 12+len(domain)+6)
	binary.BigEndian.PutUint16(buf[0:2], id)
	binary.BigEndian.PutUint16(buf[2:4], 0x0100) // RD
	binary.BigEndian.PutUint16(buf[4:6], 1)      // QDCOUNT
	for _, label := range strings.Split(domain, ".") {
		if label == "" {
			return nil, 0, fmt.Errorf("invalid domain %q", domain)
		}
		if len(label) > 63 {
			return nil, 0, fmt.Errorf("domain label too long in %q", domain)
		}
		buf = append(buf, byte(len(label)))
		buf = append(buf, label...)
	}
	buf = append(buf, 0)
	var tail [4]byte
	binary.BigEndian.PutUint16(tail[0:2], qtype)
	binary.BigEndian.PutUint16(tail[2:4], 1) // IN
	buf = append(buf, tail[:]...)
	return buf, id, nil
}

// skipDNSName advances past a (possibly compressed) DNS name.
func skipDNSName(msg []byte, off int) (int, error) {
	for {
		if off >= len(msg) {
			return 0, errors.New("truncated DNS name")
		}
		l := int(msg[off])
		if l == 0 {
			return off + 1, nil
		}
		if l&0xC0 == 0xC0 {
			if off+1 >= len(msg) {
				return 0, errors.New("truncated DNS pointer")
			}
			return off + 2, nil
		}
		if l&0xC0 != 0 {
			return 0, fmt.Errorf("invalid DNS label length byte 0x%02x", l)
		}
		off += 1 + l
		if off > len(msg) {
			return 0, errors.New("truncated DNS label")
		}
	}
}

func dnsRcodeString(rcode int) string {
	switch rcode {
	case 0:
		return "NOERROR"
	case 1:
		return "FORMERR"
	case 2:
		return "SERVFAIL"
	case 3:
		return "NXDOMAIN"
	case 4:
		return "NOTIMP"
	case 5:
		return "REFUSED"
	default:
		return fmt.Sprintf("RCODE%d", rcode)
	}
}

// parseDNSResponse extracts A/AAAA answers from a DNS wire response.
func parseDNSResponse(msg []byte, id uint16) (ips []string, truncated bool, err error) {
	if len(msg) < 12 {
		return nil, false, errors.New("short DNS response")
	}
	rid := binary.BigEndian.Uint16(msg[0:2])
	if rid != id {
		return nil, false, fmt.Errorf("DNS id mismatch: got %d want %d", rid, id)
	}
	flags := binary.BigEndian.Uint16(msg[2:4])
	if flags&0x8000 == 0 {
		return nil, false, errors.New("packet is not a DNS response")
	}
	truncated = flags&0x0200 != 0
	rcode := int(flags & 0x000F)
	qd := int(binary.BigEndian.Uint16(msg[4:6]))
	an := int(binary.BigEndian.Uint16(msg[6:8]))

	off := 12
	for i := 0; i < qd; i++ {
		off, err = skipDNSName(msg, off)
		if err != nil {
			return nil, truncated, err
		}
		if off+4 > len(msg) {
			return nil, truncated, errors.New("truncated DNS question")
		}
		off += 4
	}
	if truncated {
		return nil, true, nil
	}
	if rcode != 0 {
		return nil, false, fmt.Errorf("DNS rcode %s", dnsRcodeString(rcode))
	}

	seen := map[string]struct{}{}
	for i := 0; i < an; i++ {
		off, err = skipDNSName(msg, off)
		if err != nil {
			return nil, false, err
		}
		if off+10 > len(msg) {
			return nil, false, errors.New("truncated DNS answer")
		}
		rtype := binary.BigEndian.Uint16(msg[off : off+2])
		rdlen := int(binary.BigEndian.Uint16(msg[off+8 : off+10]))
		off += 10
		if off+rdlen > len(msg) {
			return nil, false, errors.New("truncated DNS rdata")
		}
		rdata := msg[off : off+rdlen]
		off += rdlen

		var ip string
		switch rtype {
		case 1:
			if rdlen == 4 {
				ip = net.IP(rdata).String()
			}
		case 28:
			if rdlen == 16 {
				ip = net.IP(rdata).String()
			}
		}
		if ip == "" {
			continue
		}
		if _, ok := seen[ip]; ok {
			continue
		}
		seen[ip] = struct{}{}
		ips = append(ips, ip)
	}
	return ips, false, nil
}

func exchangeUDP(ctx context.Context, addr string, query []byte) ([]byte, error) {
	d := &net.Dialer{Timeout: 3 * time.Second}
	conn, err := d.DialContext(ctx, "udp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	deadline := time.Now().Add(4 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// exchangeStream performs a 2-byte length-prefixed DNS exchange (TCP/DoT).
func exchangeStream(conn net.Conn, query []byte) ([]byte, error) {
	if len(query) > 0xffff {
		return nil, errors.New("DNS query too large")
	}
	framed := make([]byte, 2+len(query))
	binary.BigEndian.PutUint16(framed[0:2], uint16(len(query)))
	copy(framed[2:], query)
	if _, err := conn.Write(framed); err != nil {
		return nil, err
	}
	var lenBuf [2]byte
	if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(lenBuf[:]))
	if n == 0 {
		return nil, errors.New("empty DNS stream response")
	}
	resp := make([]byte, n)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, err
	}
	return resp, nil
}

func ensurePort(addr, defaultPort string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return addr
	}
	if _, _, err := net.SplitHostPort(addr); err == nil {
		return addr
	}
	// Bracketed IPv6 without port, e.g. [::1]
	if strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]") {
		return addr + ":" + defaultPort
	}
	// Bare IPv6 literal (multiple colons) needs brackets.
	if strings.Count(addr, ":") > 1 {
		return net.JoinHostPort(addr, defaultPort)
	}
	return net.JoinHostPort(addr, defaultPort)
}

func probeTCP(ctx context.Context, addr string, query []byte, id uint16) ([]string, error) {
	d := &net.Dialer{Timeout: 3 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	deadline := time.Now().Add(4 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	resp, err := exchangeStream(conn, query)
	if err != nil {
		return nil, err
	}
	ips, _, err := parseDNSResponse(resp, id)
	return ips, err
}

// probePlain performs a UDP DNS query and falls back to TCP when the TC
// (truncated) bit is set in the response.
func probePlain(ctx context.Context, addr string, query []byte, id uint16) ([]string, string, error) {
	resp, err := exchangeUDP(ctx, addr, query)
	if err != nil {
		return nil, "udp", err
	}
	ips, truncated, perr := parseDNSResponse(resp, id)
	if truncated {
		tips, terr := probeTCP(ctx, addr, query, id)
		if terr != nil {
			return nil, "tcp", fmt.Errorf("UDP response truncated; TCP fallback failed: %w", terr)
		}
		return tips, "tcp", nil
	}
	if perr != nil {
		return nil, "udp", perr
	}
	return ips, "udp", nil
}

func probeDoT(ctx context.Context, hostport string, query []byte, id uint16) ([]string, error) {
	hostport = strings.TrimSuffix(strings.TrimSpace(hostport), "/")
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host = strings.Trim(hostport, "[]")
		port = "853"
	}
	addr := net.JoinHostPort(host, port)
	d := &net.Dialer{Timeout: 3 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(4 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = raw.SetDeadline(deadline)
	tlsConn := tls.Client(raw, &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	})
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	defer tlsConn.Close()
	resp, err := exchangeStream(tlsConn, query)
	if err != nil {
		return nil, err
	}
	ips, _, err := parseDNSResponse(resp, id)
	return ips, err
}

func (m *Manager) probeDoH(ctx context.Context, rawURL string, query []byte, id uint16) ([]string, error) {
	client := m.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 4 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(query))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("DoH server returned status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	ips, _, err := parseDNSResponse(body, id)
	return ips, err
}

// probeUpstream probes a DNS upstream using plain UDP/TCP, DoH or DoT.
func (m *Manager) probeUpstream(ctx context.Context, server, domain string) ([]string, string, error) {
	server = strings.TrimSpace(server)
	query, id, err := buildDNSQuery(domain, 1)
	if err != nil {
		return nil, "", err
	}
	lower := strings.ToLower(server)
	switch {
	case strings.HasPrefix(lower, "https://"):
		ips, err := m.probeDoH(ctx, server, query, id)
		return ips, "doh", err
	case strings.HasPrefix(lower, "tls://"), strings.HasPrefix(lower, "dot://"):
		hostport := server[strings.Index(server, "://")+3:]
		ips, err := probeDoT(ctx, hostport, query, id)
		return ips, "dot", err
	case strings.HasPrefix(lower, "tcp://"):
		addr := ensurePort(server[len("tcp://"):], "53")
		ips, err := probeTCP(ctx, addr, query, id)
		return ips, "tcp", err
	case strings.HasPrefix(lower, "udp://"):
		addr := ensurePort(server[len("udp://"):], "53")
		ips, proto, err := probePlain(ctx, addr, query, id)
		return ips, proto, err
	default:
		addr := ensurePort(server, "53")
		ips, proto, err := probePlain(ctx, addr, query, id)
		return ips, proto, err
	}
}
