package netguard

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func newTestGuard(t *testing.T) *Guard {
	t.Helper()
	g := NewGuard()
	return g
}

func TestValidateURLAcceptsPublicURLs(t *testing.T) {
	g := newTestGuard(t)
	for _, raw := range []string{
		"https://93.184.216.34/sub",
		"http://93.184.216.34:8080/sub?token=x",
		"https://[2606:4700:4700::1111]/sub",
	} {
		if err := g.ValidateURL(raw); err != nil {
			t.Fatalf("ValidateURL(%q) = %v, want nil", raw, err)
		}
	}
}

func TestValidateURLRejectsLoopbackAndPrivate(t *testing.T) {
	g := newTestGuard(t)
	cases := []string{
		"http://127.0.0.1:9090/proxies",
		"https://127.1.2.3/x",
		"https://[::1]/x",
		"http://10.0.0.5/x",
		"http://172.16.1.1/x",
		"https://192.168.1.254:7777/",
		"https://169.254.10.10/x",
		"https://0.0.0.0/x",
		"https://[fc00::1]/x",
		"https://[fe80::1]/x",
		"https://[::ffff:10.0.0.1]/x",
	}
	for _, raw := range cases {
		err := g.ValidateURL(raw)
		if err == nil {
			t.Fatalf("ValidateURL(%q) = nil, want error", raw)
		}
		if !errors.Is(err, ErrInvalidURL) {
			t.Fatalf("ValidateURL(%q) err = %v, want ErrInvalidURL wrap", raw, err)
		}
	}
}

func TestValidateURLRejectsUserinfo(t *testing.T) {
	g := newTestGuard(t)
	if err := g.ValidateURL("https://user:pass@93.184.216.34/sub"); err == nil {
		t.Fatal("userinfo URL accepted, want error")
	}
}

func TestValidateURLRejectsOverlongURL(t *testing.T) {
	g := newTestGuard(t)
	long := "https://93.184.216.34/" + string(make([]byte, 4096))
	if err := g.ValidateURL(long); err == nil {
		t.Fatal("4096+ byte URL accepted, want error")
	}
	if err := g.ValidateURL(""); err == nil {
		t.Fatal("empty URL accepted, want error")
	}
}

func TestValidateURLRejectsBadSchemeAndPort(t *testing.T) {
	g := newTestGuard(t)
	cases := []string{
		"ftp://93.184.216.34/sub",
		"file:///etc/passwd",
		"gopher://93.184.216.34/",
		"https://93.184.216.34:70000/x",
		"https://93.184.216.34:notaport/x",
	}
	for _, raw := range cases {
		if err := g.ValidateURL(raw); err == nil {
			t.Fatalf("ValidateURL(%q) = nil, want error", raw)
		}
	}
}

func TestValidateURLBlocksPanelPort(t *testing.T) {
	g := newTestGuard(t)
	g.SetPanelPort(7777)
	if err := g.ValidateURL("https://93.184.216.34:7777/"); err == nil {
		t.Fatal("URL on panel port accepted, want error")
	}
	if err := g.ValidateURL("https://93.184.216.34:7778/"); err != nil {
		t.Fatalf("URL on other port rejected: %v", err)
	}
	g.SetPanelPort(0) // clears
	if err := g.ValidateURL("https://93.184.216.34:7777/"); err != nil {
		t.Fatalf("cleared panel port should not block: %v", err)
	}
}

func TestValidateURLBlocksHostResolvingToPrivateIP(t *testing.T) {
	g := newTestGuard(t)
	// Simulate DNS rebinding: public-looking hostname resolving to a private IP.
	g.mu.Lock()
	g.lookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("192.168.0.10")}, nil
	}
	g.mu.Unlock()
	if err := g.ValidateURL("https://evil.example.com/sub"); err == nil {
		t.Fatal("hostname resolving to private IP accepted, want error")
	}
	// Resolve failure fails closed.
	g.mu.Lock()
	g.lookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
		return nil, errors.New("nx")
	}
	g.mu.Unlock()
	if err := g.ValidateURL("https://nx.example.com/sub"); err == nil {
		t.Fatal("unresolvable hostname accepted, want error")
	}
}

func TestValidateURLAllowsPrivateWhenEnabledForTest(t *testing.T) {
	g := newTestGuard(t)
	g.AllowPrivateForTest()
	if err := g.ValidateURL("http://127.0.0.1:9090/proxies"); err != nil {
		t.Fatalf("loopback rejected with AllowPrivateForTest: %v", err)
	}
}

func TestSafeDialContextBlocksPrivateAddr(t *testing.T) {
	g := newTestGuard(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := g.SafeDialContext(ctx, "tcp", "127.0.0.1:1")
	if err == nil {
		t.Fatal("SafeDialContext to loopback succeeded, want error")
	}
	_, err = g.SafeDialContext(ctx, "tcp", "192.168.1.1:80")
	if err == nil {
		t.Fatal("SafeDialContext to private IP succeeded, want error")
	}
}

func TestSafeDialContextAllowsPrivateForTest(t *testing.T) {
	g := newTestGuard(t)
	g.AllowPrivateForTest()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("listen unavailable: %v", err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := g.SafeDialContext(ctx, "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("SafeDialContext with AllowPrivateForTest failed: %v", err)
	}
	_ = conn.Close()
}

func TestPackageLevelHelpers(t *testing.T) {
	if err := ValidateURL("https://93.184.216.34/sub"); err != nil {
		t.Fatalf("package ValidateURL failed: %v", err)
	}
	if err := ValidateURL("http://127.0.0.1/"); err == nil {
		t.Fatal("package ValidateURL accepted loopback")
	}
	SetDefaultPanelPort(12345)
	if err := Default().ValidateURL("https://93.184.216.34:12345/"); err == nil {
		t.Fatal("default guard panel port not enforced")
	}
	if SafeTransport() == nil {
		t.Fatal("SafeTransport returned nil")
	}
}

func TestIsLocalInterfaceIP(t *testing.T) {
	g := newTestGuard(t)
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Skipf("InterfaceAddrs unavailable: %v", err)
	}
	found := false
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip == nil {
			continue
		}
		if !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
			if !g.isLocalInterfaceIP(ip) {
				t.Fatalf("local interface IP %s not detected", ip)
			}
			found = true
		}
	}
	if !found {
		t.Log("no non-loopback interface address found; detection untested")
	}
}

func TestSetAllowPrivateHostsAllowsOnlyListed(t *testing.T) {
	g := newTestGuard(t)
	g.SetPanelPort(7777)
	// Entries are normalized (scheme/port/path stripped) and wildcard supported.
	g.SetAllowPrivateHosts([]string{
		"http://172.16.17.246:5000/sub",
		"192.168.1.50",
		"*.lan.local",
		"  ",
	})

	for _, raw := range []string{
		"https://172.16.17.246:5000/sub",
		"http://192.168.1.50:8080/x",
	} {
		if err := g.ValidateURL(raw); err != nil {
			t.Fatalf("allowlisted host %q rejected: %v", raw, err)
		}
	}

	// Every other private/loopback target stays strictly blocked.
	for _, raw := range []string{
		"http://172.16.17.247/x",
		"http://192.168.1.51/x",
		"http://10.0.0.5/x",
		"http://127.0.0.1:9000/x",
		"https://[::1]/x",
	} {
		if err := g.ValidateURL(raw); err == nil {
			t.Fatalf("non-allowlisted private target %q accepted", raw)
		}
	}

	// Panel port stays forbidden even for an allowlisted host.
	if err := g.ValidateURL("http://172.16.17.246:7777/x"); err == nil {
		t.Fatal("panel port accepted for allowlisted host")
	}

	// Hostname resolving to a private IP is allowed only when wildcard matches.
	g.mu.Lock()
	g.lookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("10.1.2.3")}, nil
	}
	g.mu.Unlock()
	if err := g.ValidateURL("https://sub.lan.local/x"); err != nil {
		t.Fatalf("wildcard allowlisted host rejected: %v", err)
	}
	if err := g.ValidateURL("https://other.example.com/x"); err == nil {
		t.Fatal("hostname resolving to private IP accepted without allowlist entry")
	}

	// Clearing the allowlist restores strict blocking.
	g.SetAllowPrivateHosts(nil)
	if err := g.ValidateURL("https://172.16.17.246:5000/sub"); err == nil {
		t.Fatal("cleared allowlist still allows private host")
	}
}

func TestSetAllowPrivateHostsDialsAllowlisted(t *testing.T) {
	g := newTestGuard(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("listen unavailable: %v", err)
	}
	defer ln.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := g.SafeDialContext(ctx, "tcp", ln.Addr().String()); err == nil {
		t.Fatal("default guard dialed loopback")
	}

	g.SetAllowPrivateHosts([]string{"127.0.0.1"})
	conn, err := g.SafeDialContext(ctx, "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("allowlisted host dial failed: %v", err)
	}
	_ = conn.Close()

	// A different loopback IP stays blocked.
	if _, err := g.SafeDialContext(ctx, "tcp", "127.0.0.2:1"); err == nil {
		t.Fatal("non-allowlisted loopback dial succeeded")
	}
}

func TestSetAllowLANAllowsAllPrivate(t *testing.T) {
	g := newTestGuard(t)
	g.SetAllowLAN(true)
	for _, raw := range []string{
		"http://10.0.0.5/x",
		"http://172.16.17.246:5000/x",
		"http://192.168.1.254:7777/",
		"http://127.0.0.1:9090/proxies",
	} {
		if err := g.ValidateURL(raw); err != nil {
			t.Fatalf("SetAllowLAN(true) rejected %q: %v", raw, err)
		}
	}
	g.SetAllowLAN(false)
	if err := g.ValidateURL("http://10.0.0.5/x"); err == nil {
		t.Fatal("SetAllowLAN(false) still allows private target")
	}
	// Default stays closed.
	fresh := newTestGuard(t)
	if err := fresh.ValidateURL("http://10.0.0.5/x"); err == nil {
		t.Fatal("default guard allows private target")
	}
}

func TestGuardAllowlistConcurrentAccess(t *testing.T) {
	g := newTestGuard(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			g.SetAllowPrivateHosts([]string{"172.16.17.246"})
			g.SetAllowLAN(i%2 == 0)
			_ = g.ValidateURL("https://172.16.17.246:5000/x")
		}
	}()
	for i := 0; i < 50; i++ {
		_ = g.ValidateURL("https://192.168.1.9/x")
		g.SetAllowPrivateHosts(nil)
	}
	<-done
}
