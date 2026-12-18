// Package dnsrewrite provides a loopback-only UDP DNS server that rewrites
// Google's China-specific names to their global counterparts, mirroring
// Open-Box's obclient.StartGoogleCnRewrite. It depends on the Go standard
// library only.
//
// Wire-level behaviour: a query for a rewrite target is forwarded upstream
// with the QNAME replaced (e.g. www.google.cn -> www.google.com). The
// upstream answer is then re-emitted under the name the client asked for,
// so the resolver accepts it (a mismatched owner name would be discarded).
// Every other name is passed through untouched.
package dnsrewrite

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// upstreamTimeout bounds a single upstream lookup so a dead upstream yields a
// fast SERVFAIL instead of stalling the client's resolver.
const upstreamTimeout = 3 * time.Second

// maxDNSPacket is the largest UDP DNS message handled.
const maxDNSPacket = 4096

// GoogleCNZones lists the names this feature covers (for callers building
// route rules or UI hints): google.cn, googleapis.cn, g.cn, dl.google.com.
var GoogleCNZones = []string{"google.cn", "googleapis.cn", "g.cn", "dl.google.com"}

// rewriteSuffixes maps a queried suffix to the upstream suffix. These two
// are the mappings Open-Box documents (.google.cn -> .google.com,
// .googleapis.cn -> .googleapis.com). g.cn and dl.google.com are covered by
// the proxy route rules (see configgen) but have no verified rewrite target,
// so they are deliberately not rewritten here.
var rewriteSuffixes = []struct{ from, to string }{
	{"google.cn", "google.com"},
	{"googleapis.cn", "googleapis.com"},
}

// RewriteDomain returns the name to query upstream for a client-supplied
// name and whether it is a rewrite target. Names are normalised to lower
// case without a trailing dot.
func RewriteDomain(name string) (string, bool) {
	q := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
	if q == "" {
		return "", false
	}
	for _, r := range rewriteSuffixes {
		if q == r.from || strings.HasSuffix(q, "."+r.from) {
			return strings.TrimSuffix(q, r.from) + r.to, true
		}
	}
	return q, false
}

// GoogleCnServer is a lightweight loopback UDP DNS forwarder with Google
// China-domain rewriting. It is safe for concurrent use.
type GoogleCnServer struct {
	conn     *net.UDPConn
	upstream string

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

// Start binds a UDP socket on 127.0.0.1 with an ephemeral port and begins
// serving. upstreamDNS is a plain UDP resolver: a bare IP ("223.5.5.5"), an
// IP:port, or a "udp://" URL; port 53 is assumed when omitted.
func Start(upstreamDNS string) (*GoogleCnServer, error) {
	addr, err := normalizeUpstream(upstreamDNS)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, fmt.Errorf("dnsrewrite: listen: %w", err)
	}
	s := &GoogleCnServer{conn: conn, upstream: addr}
	s.wg.Add(1)
	go s.serve()
	return s, nil
}

// Addr returns the dialable listen address, e.g. "127.0.0.1:54321".
func (s *GoogleCnServer) Addr() string {
	if s == nil || s.conn == nil {
		return ""
	}
	return s.conn.LocalAddr().String()
}

// Stop terminates the serve loop and releases the socket. It is idempotent
// and safe on a nil server.
func (s *GoogleCnServer) Stop() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	err := s.conn.Close()
	s.wg.Wait()
	return err
}

func (s *GoogleCnServer) serve() {
	defer s.wg.Done()
	buf := make([]byte, maxDNSPacket)
	for {
		n, client, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 12 || client == nil {
			continue
		}
		query := make([]byte, n)
		copy(query, buf[:n])
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			if resp := s.exchange(query); len(resp) >= 12 {
				_, _ = s.conn.WriteToUDP(resp, client)
			}
		}()
	}
}

// exchange resolves one raw DNS query and returns the response for the
// client (SERVFAIL when the upstream fails or the upstream name is not a
// rewrite target).
func (s *GoogleCnServer) exchange(query []byte) []byte {
	name, ok := queryName(query)
	if !ok {
		return servfail(query)
	}
	upstreamQuery := query
	rewritten := false
	if to, hit := RewriteDomain(name); hit {
		upstreamQuery = replaceQNAME(query, to)
		rewritten = true
	}
	resp, err := s.upstreamExchange(upstreamQuery)
	if err != nil {
		// Fast SERVFAIL keeps the caller's resolver from waiting out its own
		// timeout; the original question is echoed back untouched.
		return servfail(query)
	}
	if !rewritten {
		return resp
	}
	if out, ok := buildRewrittenResponse(query, resp); ok {
		return out
	}
	return servfail(query)
}

// upstreamExchange performs one UDP query/answer round trip against the
// configured upstream and restores the client's transaction id.
func (s *GoogleCnServer) upstreamExchange(query []byte) ([]byte, error) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return nil, errors.New("dnsrewrite: server stopped")
	}
	conn, err := net.DialTimeout("udp", s.upstream, upstreamTimeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(upstreamTimeout))
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}
	buf := make([]byte, maxDNSPacket)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, err
	}
	if n < 12 {
		return nil, errors.New("dnsrewrite: short upstream response")
	}
	resp := buf[:n]
	resp[0], resp[1] = query[0], query[1]
	return resp, nil
}

// servfail builds a SERVFAIL response that echoes the client's question.
func servfail(query []byte) []byte {
	out := make([]byte, len(query))
	copy(out, query)
	// QR=1, opcode and RD copied, AA/TC cleared; RCODE=2 (SERVFAIL), RA=0.
	out[2] = 0x80 | (query[2] & 0x79)
	out[3] = 0x02
	binary.BigEndian.PutUint16(out[4:6], 1)  // QDCOUNT
	binary.BigEndian.PutUint16(out[6:8], 0)  // ANCOUNT
	binary.BigEndian.PutUint16(out[8:10], 0) // NSCOUNT
	binary.BigEndian.PutUint16(out[10:12], 0)
	return out
}

// questionEnd returns the offset just past the first question.
func questionEnd(msg []byte) (int, bool) {
	off, ok := skipName(msg, 12)
	if !ok || off+4 > len(msg) {
		return 0, false
	}
	return off + 4, true
}

// queryName decodes the uncompressed QNAME of a client query.
func queryName(query []byte) (string, bool) {
	if len(query) < 12 || query[2]&0x80 != 0 || binary.BigEndian.Uint16(query[4:6]) != 1 {
		return "", false
	}
	end, ok := questionEnd(query)
	if !ok || end-4 <= 12 {
		return "", false
	}
	return decodeName(query[12 : end-4])
}

// replaceQNAME returns msg with its first QNAME swapped for name.
func replaceQNAME(msg []byte, name string) []byte {
	end, ok := questionEnd(msg)
	if !ok {
		return msg
	}
	newName := encodeName(name)
	out := make([]byte, 0, len(msg)+len(newName))
	out = append(out, msg[:12]...)
	out = append(out, newName...)
	out = append(out, msg[end-4:]...)
	return out
}

// skipName advances past a (possibly compressed) domain name.
func skipName(msg []byte, off int) (int, bool) {
	for {
		if off >= len(msg) {
			return 0, false
		}
		l := int(msg[off])
		if l == 0 {
			return off + 1, true
		}
		if l&0xc0 != 0 {
			if off+2 > len(msg) {
				return 0, false
			}
			return off + 2, true
		}
		off += l + 1
	}
}

// decodeName decodes an uncompressed wire name into "a.b.c".
func decodeName(raw []byte) (string, bool) {
	var sb strings.Builder
	for i := 0; i < len(raw); {
		l := int(raw[i])
		if l == 0 {
			return strings.TrimSuffix(sb.String(), "."), true
		}
		if l&0xc0 != 0 || i+l >= len(raw) {
			return "", false
		}
		sb.Write(raw[i+1 : i+1+l])
		sb.WriteByte('.')
		i += l + 1
	}
	return "", false
}

// encodeName converts "a.b.c" to wire format terminated by a zero byte.
func encodeName(name string) []byte {
	var out []byte
	for _, label := range strings.Split(strings.Trim(name, "."), ".") {
		if len(label) == 0 || len(label) > 63 {
			continue
		}
		out = append(out, byte(len(label)))
		out = append(out, label...)
	}
	return append(out, 0)
}

// rr is one resource record with its RDATA copied verbatim.
type rr struct {
	typ   uint16
	class uint16
	ttl   uint32
	rdata []byte
}

// rdataMayContainName lists record types whose RDATA carries domain names,
// which may be compression pointers into the upstream message. Such records
// cannot be re-emitted safely under a different owner name and are dropped
// from a rewritten answer (a dropped CNAME is harmless: the address records
// that follow it are re-owned to the queried name).
var rdataMayContainName = map[uint16]bool{
	2: true, 3: true, 4: true, 5: true, 6: true, 7: true, 8: true, 9: true,
	12: true, 13: true, 14: true, 15: true, 17: true, 18: true, 24: true,
	26: true, 30: true, 33: true, 35: true, 36: true, 39: true, 46: true, 47: true,
}

// parseSections walks an upstream response and returns its answer and
// additional records.
func parseSections(msg []byte) (ans, addl []rr, ok bool) {
	an := int(binary.BigEndian.Uint16(msg[6:8]))
	ns := int(binary.BigEndian.Uint16(msg[8:10]))
	ar := int(binary.BigEndian.Uint16(msg[10:12]))
	if an > 512 || ns > 512 || ar > 512 {
		return nil, nil, false
	}
	qd := int(binary.BigEndian.Uint16(msg[4:6]))
	off := 12
	for i := 0; i < qd; i++ {
		next, ok := skipName(msg, off)
		if !ok {
			return nil, nil, false
		}
		off = next + 4
	}
	read := func(count int) ([]rr, bool) {
		out := make([]rr, 0, count)
		for i := 0; i < count; i++ {
			next, ok := skipName(msg, off)
			if !ok || next+10 > len(msg) {
				return nil, false
			}
			r := rr{
				typ:   binary.BigEndian.Uint16(msg[next : next+2]),
				class: binary.BigEndian.Uint16(msg[next+2 : next+4]),
				ttl:   binary.BigEndian.Uint32(msg[next+4 : next+8]),
			}
			rdlen := int(binary.BigEndian.Uint16(msg[next+8 : next+10]))
			start := next + 10
			if rdlen < 0 || start+rdlen > len(msg) {
				return nil, false
			}
			r.rdata = msg[start : start+rdlen]
			off = start + rdlen
			out = append(out, r)
		}
		return out, true
	}
	if ans, ok = read(an); !ok {
		return nil, nil, false
	}
	if _, ok = read(ns); !ok {
		return nil, nil, false
	}
	addl, ok = read(ar)
	return ans, addl, ok
}

// buildRewrittenResponse re-emits an upstream answer (resolved for the
// rewritten name) under the client's original question: header flags are
// kept, answer records with name-free RDATA are re-owned to the queried
// name, and the EDNS OPT record is preserved.
func buildRewrittenResponse(query, upstream []byte) ([]byte, bool) {
	if binary.BigEndian.Uint16(query[4:6]) != 1 || upstream[2]&0x80 == 0 {
		return nil, false
	}
	end, ok := questionEnd(query)
	if !ok {
		return nil, false
	}
	ans, addl, ok := parseSections(upstream)
	if !ok {
		return nil, false
	}
	qname := query[12 : end-4]

	out := make([]byte, 12, 512)
	out[0], out[1] = query[0], query[1]
	copy(out[2:12], upstream[2:12])
	out = append(out, query[12:end]...)

	an := 0
	for _, r := range ans {
		if rdataMayContainName[r.typ] || (r.typ != 41 && len(r.rdata) == 0) {
			continue
		}
		out = append(out, qname...)
		out = binary.BigEndian.AppendUint16(out, r.typ)
		out = binary.BigEndian.AppendUint16(out, r.class)
		out = binary.BigEndian.AppendUint32(out, r.ttl)
		out = binary.BigEndian.AppendUint16(out, uint16(len(r.rdata)))
		out = append(out, r.rdata...)
		an++
	}
	ar := 0
	for _, r := range addl {
		if r.typ != 41 { // OPT: root owner, opaque payload
			continue
		}
		out = append(out, 0x00)
		out = binary.BigEndian.AppendUint16(out, r.typ)
		out = binary.BigEndian.AppendUint16(out, r.class)
		out = binary.BigEndian.AppendUint32(out, r.ttl)
		out = binary.BigEndian.AppendUint16(out, uint16(len(r.rdata)))
		out = append(out, r.rdata...)
		ar++
	}
	binary.BigEndian.PutUint16(out[6:8], uint16(an))
	binary.BigEndian.PutUint16(out[8:10], 0)
	binary.BigEndian.PutUint16(out[10:12], uint16(ar))
	if len(out) > maxDNSPacket {
		// Cannot fit without EDNS/truncation handling; report failure rather
		// than send a silently clipped message.
		return nil, false
	}
	return out, true
}

// normalizeUpstream turns a bare IP / IP:port / udp://host:port into a
// dialable UDP address (port 53 by default).
func normalizeUpstream(upstreamDNS string) (string, error) {
	s := strings.TrimSpace(upstreamDNS)
	if s == "" {
		return "", errors.New("dnsrewrite: 上游 DNS 地址为空")
	}
	if i := strings.Index(s, "://"); i >= 0 {
		if scheme := strings.ToLower(s[:i]); scheme != "udp" {
			return "", fmt.Errorf("dnsrewrite: 仅支持 UDP 上游 DNS，当前为 %q", scheme)
		}
		s = s[i+3:]
	}
	s = strings.Trim(strings.TrimSpace(s), "/")
	if s == "" {
		return "", errors.New("dnsrewrite: 上游 DNS 地址为空")
	}
	if _, _, err := net.SplitHostPort(s); err != nil {
		if net.ParseIP(s) == nil {
			return "", fmt.Errorf("dnsrewrite: 上游 DNS 地址无效: %q", upstreamDNS)
		}
		if strings.Contains(s, ":") {
			s = "[" + s + "]"
		}
		s += ":53"
	}
	return s, nil
}
