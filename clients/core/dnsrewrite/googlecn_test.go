package dnsrewrite

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// buildQuery builds a standard A (or AAAA) query for name.
func buildQuery(id uint16, name string, qtype uint16) []byte {
	msg := make([]byte, 12)
	binary.BigEndian.PutUint16(msg[0:2], id)
	msg[2] = 0x01 // RD
	binary.BigEndian.PutUint16(msg[4:6], 1)
	msg = append(msg, encodeName(name)...)
	msg = binary.BigEndian.AppendUint16(msg, qtype)
	msg = binary.BigEndian.AppendUint16(msg, 1) // IN
	return msg
}

// nameAt decodes a possibly compressed name at off and returns it with the
// offset just past the name field.
func nameAt(msg []byte, off int) (string, int, bool) {
	var labels []string
	ptr := -1
	for {
		if off >= len(msg) {
			return "", 0, false
		}
		l := int(msg[off])
		if l == 0 {
			off++
			break
		}
		if l&0xc0 != 0 {
			if off+2 > len(msg) {
				return "", 0, false
			}
			ptr = int(binary.BigEndian.Uint16(msg[off:off+2]) & 0x3fff)
			off += 2
			break
		}
		if off+1+l > len(msg) {
			return "", 0, false
		}
		labels = append(labels, string(msg[off+1:off+1+l]))
		off += l + 1
	}
	name := strings.Join(labels, ".")
	if ptr >= 0 {
		tail, _, ok := nameAt(msg, ptr)
		if !ok {
			return "", 0, false
		}
		if name == "" {
			name = tail
		} else {
			name = name + "." + tail
		}
	}
	return strings.TrimSuffix(name, "."), off, true
}

// upstreamAnswer builds a response whose single answer record owns a
// compression pointer to the question name, like real resolvers do.
func upstreamAnswer(query []byte, rcode uint16, answers map[uint16][]byte) []byte {
	resp := make([]byte, 0, 256)
	resp = append(resp, query[:2]...)
	resp = append(resp, 0x81, byte(rcode))
	qend, ok := questionEnd(query)
	if !ok {
		return nil
	}
	resp = binary.BigEndian.AppendUint16(resp, 1)
	resp = binary.BigEndian.AppendUint16(resp, uint16(len(answers)))
	resp = binary.BigEndian.AppendUint16(resp, 0) // NSCOUNT
	resp = binary.BigEndian.AppendUint16(resp, 0) // ARCOUNT
	resp = append(resp, query[12:qend]...)
	for qtype, rdata := range answers {
		resp = append(resp, 0xc0, 0x0c) // owner: pointer to QNAME
		resp = binary.BigEndian.AppendUint16(resp, qtype)
		resp = binary.BigEndian.AppendUint16(resp, 1)
		resp = binary.BigEndian.AppendUint32(resp, 300)
		resp = binary.BigEndian.AppendUint16(resp, uint16(len(rdata)))
		resp = append(resp, rdata...)
	}
	return resp
}

// fakeUpstream is a UDP DNS resolver that records the queried names.
type fakeUpstream struct {
	conn  *net.UDPConn
	names chan string
	serve func(name string, q []byte) []byte
}

func startFakeUpstream(t *testing.T, serve func(name string, q []byte) []byte) *fakeUpstream {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen upstream: %v", err)
	}
	f := &fakeUpstream{conn: conn, names: make(chan string, 16), serve: serve}
	go func() {
		buf := make([]byte, 1500)
		for {
			n, client, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			q := make([]byte, n)
			copy(q, buf[:n])
			name, ok := queryName(q)
			if !ok {
				continue
			}
			select {
			case f.names <- name:
			default:
			}
			resp := f.serve(name, q)
			if resp != nil {
				_, _ = conn.WriteToUDP(resp, client)
			}
		}
	}()
	t.Cleanup(func() { _ = conn.Close() })
	return f
}

func (f *fakeUpstream) addr() string { return f.conn.LocalAddr().String() }

func exchange(t *testing.T, serverAddr string, query []byte, timeout time.Duration) []byte {
	t.Helper()
	conn, err := net.DialTimeout("udp", serverAddr, timeout)
	if err != nil {
		t.Fatalf("dial rewrite server: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(query); err != nil {
		t.Fatalf("write query: %v", err)
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read answer: %v", err)
	}
	return buf[:n]
}

func TestRewriteDomain(t *testing.T) {
	cases := []struct {
		in, want string
		hit      bool
	}{
		{"www.google.cn", "www.google.com", true},
		{"google.cn", "google.com", true},
		{"Google.CN.", "google.com", true},
		{"www.googleapis.cn", "www.googleapis.com", true},
		{"example.com", "example.com", false},
		{"notgoogle.cn", "notgoogle.cn", false},
		{"www.google.com", "www.google.com", false},
	}
	for _, c := range cases {
		got, hit := RewriteDomain(c.in)
		if got != c.want || hit != c.hit {
			t.Errorf("RewriteDomain(%q) = %q,%v want %q,%v", c.in, got, hit, c.want, c.hit)
		}
	}
}

func TestGoogleCnServerRewritesAndRestoresQNAME(t *testing.T) {
	up := startFakeUpstream(t, func(name string, q []byte) []byte {
		// The upstream only knows the .com name.
		if !strings.HasSuffix(name, ".google.com") {
			return upstreamAnswer(q, 3, nil) // NXDOMAIN
		}
		return upstreamAnswer(q, 0, map[uint16][]byte{1: {142, 250, 72, 14}})
	})

	srv, err := Start(up.addr())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Stop() }()
	if addr := srv.Addr(); !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("Addr() = %q, want a loopback address", addr)
	}

	query := buildQuery(0x1234, "www.google.cn", 1)
	resp := exchange(t, srv.Addr(), query, 2*time.Second)

	select {
	case name := <-up.names:
		if name != "www.google.com" {
			t.Errorf("upstream queried for %q, want www.google.com", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upstream never received the query")
	}

	if binary.BigEndian.Uint16(resp[0:2]) != 0x1234 {
		t.Errorf("transaction id = %#x, want 0x1234", resp[0:2])
	}
	if resp[2]&0x80 == 0 || resp[3]&0x0f != 0 {
		t.Errorf("flags = %#x %#x, want QR=1 RCODE=0", resp[2], resp[3])
	}
	if an := binary.BigEndian.Uint16(resp[6:8]); an != 1 {
		t.Fatalf("ANCOUNT = %d, want 1", an)
	}
	// The question and the answer owner must both read as the original name.
	qname, off, ok := nameAt(resp, 12)
	if !ok || qname != "www.google.cn" {
		t.Fatalf("question name = %q (ok=%v), want www.google.cn", qname, ok)
	}
	owner, off2, ok := nameAt(resp, off+4)
	if !ok || owner != "www.google.cn" {
		t.Fatalf("answer owner = %q (ok=%v), want www.google.cn", owner, ok)
	}
	if binary.BigEndian.Uint16(resp[off2:off2+2]) != 1 {
		t.Errorf("answer type = %d, want A", binary.BigEndian.Uint16(resp[off2:off2+2]))
	}
	rdlen := int(binary.BigEndian.Uint16(resp[off2+8 : off2+10]))
	if rdlen != 4 || string(resp[off2+10:off2+14]) != string([]byte{142, 250, 72, 14}) {
		t.Errorf("A rdata wrong: rdlen=%d", rdlen)
	}
}

func TestGoogleCnServerPassthrough(t *testing.T) {
	up := startFakeUpstream(t, func(name string, q []byte) []byte {
		return upstreamAnswer(q, 0, map[uint16][]byte{1: {93, 184, 216, 34}})
	})
	srv, err := Start("udp://" + up.addr())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Stop() }()

	query := buildQuery(0x4321, "example.com", 1)
	resp := exchange(t, srv.Addr(), query, 2*time.Second)
	select {
	case name := <-up.names:
		if name != "example.com" {
			t.Errorf("upstream queried for %q", name)
		}
	default:
		t.Fatal("upstream never received the query")
	}
	// A non-target answer is forwarded byte-for-byte.
	if string(resp) != string(upstreamAnswer(query, 0, map[uint16][]byte{1: {93, 184, 216, 34}})) {
		t.Error("non-target response was altered")
	}
}

func TestGoogleCnServerSERVFAILWhenUpstreamDead(t *testing.T) {
	// A closed loopback port: nothing listens there.
	dead, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	deadAddr := dead.LocalAddr().String()
	_ = dead.Close()

	srv, err := Start(deadAddr)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Stop() }()

	start := time.Now()
	resp := exchange(t, srv.Addr(), buildQuery(7, "www.google.cn", 1), 6*time.Second)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("SERVFAIL took %v, want it fast", elapsed)
	}
	if resp[2]&0x80 == 0 || resp[3]&0x0f != 2 {
		t.Errorf("flags = %#x %#x, want QR=1 RCODE=SERVFAIL", resp[2], resp[3])
	}
	if binary.BigEndian.Uint16(resp[4:6]) != 1 || binary.BigEndian.Uint16(resp[6:8]) != 0 {
		t.Error("SERVFAIL must echo the question and carry no answers")
	}
	if name, _, ok := nameAt(resp, 12); !ok || name != "www.google.cn" {
		t.Errorf("SERVFAIL question name = %q", name)
	}
}

func TestGoogleCnServerStartStop(t *testing.T) {
	for _, bad := range []string{"", "tcp://127.0.0.1", "https://dns.google/dns-query", "not-an-ip"} {
		if _, err := Start(bad); err == nil {
			t.Errorf("Start(%q) must fail", bad)
		}
	}
	srv, err := Start("127.0.0.1")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	addr := srv.Addr()
	if addr == "127.0.0.1:53" {
		t.Errorf("must bind an ephemeral port, got %q", addr)
	}
	if err := srv.Stop(); err != nil {
		t.Errorf("Stop: %v", err)
	}
	if err := srv.Stop(); err != nil {
		t.Errorf("second Stop must be a no-op, got %v", err)
	}
	var nilServer *GoogleCnServer
	if err := nilServer.Stop(); err != nil {
		t.Errorf("nil Stop = %v", err)
	}
	if nilServer.Addr() != "" {
		t.Errorf("nil Addr = %q", nilServer.Addr())
	}
	// The port must be released.
	if l, err := net.ListenPacket("udp", addr); err != nil {
		t.Errorf("port %q still in use after Stop: %v", addr, err)
	} else {
		_ = l.Close()
	}
}

func TestGoogleCnServerConcurrentQueries(t *testing.T) {
	up := startFakeUpstream(t, func(name string, q []byte) []byte {
		return upstreamAnswer(q, 0, map[uint16][]byte{1: {1, 2, 3, 4}})
	})
	srv, err := Start(up.addr())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Stop() }()

	// Concurrent clients (also exercises Stop while queries are in flight).
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			conn, err := net.DialTimeout("udp", srv.Addr(), 2*time.Second)
			if err != nil {
				errs <- err
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			id := uint16(0x1000 + i)
			if _, err := conn.Write(buildQuery(id, "www.google.cn", 1)); err != nil {
				errs <- err
				return
			}
			buf := make([]byte, 4096)
			for {
				n, err := conn.Read(buf)
				if err != nil {
					errs <- err
					return
				}
				if n < 12 {
					errs <- fmt.Errorf("short datagram (%d bytes)", n)
					return
				}
				// A datagram belongs to this client only if it carries its id.
				// (UDP sockets are unconnected, so stray replies are skipped.)
				if binary.BigEndian.Uint16(buf[0:2]) == id {
					if binary.BigEndian.Uint16(buf[6:8]) != 1 {
						errs <- fmt.Errorf("ANCOUNT = %d, want 1", binary.BigEndian.Uint16(buf[6:8]))
					}
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent query: %v", err)
	}
}
