// Package netguard provides SSRF protection for outbound HTTP requests
// issued by the panel (subscription fetch, URL preview, etc.).
//
// It mirrors Open-Box panelserver/internal/netguard: URL validation
// (scheme/userinfo/length) plus IP-level blocking of loopback, link-local,
// RFC1918 private, IPv6 ULA, unspecified and local-interface addresses,
// with a SafeDialContext that re-checks every resolved IP right before
// dialing to prevent DNS rebinding bypasses.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MaxURLLength is the maximum accepted URL length in bytes.
const MaxURLLength = 4096

// ErrInvalidURL is returned (wrapped) for every rejected URL.
var ErrInvalidURL = errors.New("invalid URL")

var (
	blockedV4Ranges = []*net.IPNet{
		mustCIDR("127.0.0.0/8"),    // loopback
		mustCIDR("169.254.0.0/16"), // link-local
		mustCIDR("10.0.0.0/8"),     // RFC1918
		mustCIDR("172.16.0.0/12"),  // RFC1918
		mustCIDR("192.168.0.0/16"), // RFC1918
		mustCIDR("0.0.0.0/8"),      // "this network" / 0.0.0.0
	}
	blockedV6Ranges = []*net.IPNet{
		mustCIDR("::1/128"),   // loopback
		mustCIDR("fe80::/10"), // link-local
		mustCIDR("fc00::/7"),  // unique local addresses (ULA)
		mustCIDR("::/128"),    // unspecified (::)
	}
)

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic("netguard: bad CIDR " + s)
	}
	return n
}

// Guard validates URLs and dials only addresses that pass the checks.
type Guard struct {
	mu           sync.RWMutex
	panelPort    int
	allowPrivate bool
	// allowLAN lets an operator explicitly opt into LAN targets (all private
	// ranges), e.g. when self-hosted subscription relays live on the LAN.
	allowLAN bool
	// allowedHosts is an explicit allowlist of LAN hostnames/IPs that bypass
	// the private-address block; everything else stays strictly blocked.
	allowedHosts map[string]struct{}
	lookupIP     func(ctx context.Context, host string) ([]net.IP, error)

	localOnce sync.Once
	localIPs  map[string]struct{}
}

// NewGuard creates a Guard with default DNS resolution.
func NewGuard() *Guard {
	return &Guard{lookupIP: defaultLookupIP}
}

// AllowPrivateForTest disables private/loopback blocking so unit tests can
// use loopback httptest servers. Never enable in production.
func (g *Guard) AllowPrivateForTest() {
	g.mu.Lock()
	g.allowPrivate = true
	g.mu.Unlock()
}

// SetPanelPort records the panel's own listening port; URLs targeting it are
// rejected as defense-in-depth against self-referencing SSRF. Passing 0
// clears the recorded port.
func (g *Guard) SetPanelPort(port int) {
	if port < 0 || port > 65535 {
		return
	}
	g.mu.Lock()
	g.panelPort = port
	g.mu.Unlock()
}

func (g *Guard) allowsPrivate() bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.allowPrivate || g.allowLAN
}

// SetAllowLAN enables or disables allowing every private/loopback LAN target.
// Default is false: strict blocking stays in effect unless an operator opts in.
func (g *Guard) SetAllowLAN(allow bool) {
	g.mu.Lock()
	g.allowLAN = allow
	g.mu.Unlock()
}

// SetAllowPrivateHosts replaces the explicit allowlist of LAN hosts (hostnames
// or IP literals, optionally with a port or scheme) that may resolve to and
// dial private addresses. All other private targets remain blocked. Passing an
// empty slice clears the allowlist.
func (g *Guard) SetAllowPrivateHosts(hosts []string) {
	next := make(map[string]struct{}, len(hosts))
	for _, h := range hosts {
		if norm := normalizeAllowedHost(h); norm != "" {
			next[norm] = struct{}{}
		}
	}
	g.mu.Lock()
	g.allowedHosts = next
	g.mu.Unlock()
}

// normalizeAllowedHost lowercases and strips scheme/path/port/brackets so
// "http://172.16.17.246:5000/sub" and "172.16.17.246" match the same entry.
func normalizeAllowedHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			s = u.Hostname()
		}
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.Trim(s, "[]")
	s = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), "."))
	return s
}

// hostAllowed reports whether host (hostname or IP literal) is on the explicit
// LAN allowlist. A "*.suffix" entry matches any subdomain of suffix.
func (g *Guard) hostAllowed(host string) bool {
	h := normalizeAllowedHost(host)
	if h == "" {
		return false
	}
	g.mu.RLock()
	if len(g.allowedHosts) == 0 {
		g.mu.RUnlock()
		return false
	}
	_, exact := g.allowedHosts[h]
	matched := exact
	if !matched {
		for entry := range g.allowedHosts {
			if strings.HasPrefix(entry, "*.") && strings.HasSuffix(h, entry[1:]) {
				matched = true
				break
			}
		}
	}
	g.mu.RUnlock()
	return matched
}

func (g *Guard) effectivePanelPort() int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.panelPort
}

// ValidateURL checks scheme, length, userinfo, port and target address.
func (g *Guard) ValidateURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || len(rawURL) > MaxURLLength {
		return fmt.Errorf("%w: empty or exceeds %d bytes", ErrInvalidURL, MaxURLLength)
	}
	u, err := url.Parse(rawURL)
	if err != nil || u == nil {
		return fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	if u.User != nil {
		return fmt.Errorf("%w: userinfo not allowed", ErrInvalidURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: http or https required", ErrInvalidURL)
	}
	if u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("%w: missing host", ErrInvalidURL)
	}
	if ps := u.Port(); ps != "" {
		p, cerr := strconv.Atoi(ps)
		if cerr != nil || p < 1 || p > 65535 {
			return fmt.Errorf("%w: bad port", ErrInvalidURL)
		}
	}
	if g.allowsPrivate() {
		return nil
	}
	port := effectivePort(u)
	if g.hostAllowed(u.Hostname()) {
		// Explicitly allowlisted LAN host: private resolution is expected, but
		// the panel's own port stays forbidden as defense-in-depth.
		if p := g.effectivePanelPort(); p > 0 && port == p {
			return fmt.Errorf("%w: panel port %d not allowed", ErrInvalidURL, port)
		}
		return nil
	}
	ips, rerr := g.resolveHost(context.Background(), u.Hostname())
	if rerr != nil {
		return fmt.Errorf("%w: resolve %q: %v", ErrInvalidURL, u.Hostname(), rerr)
	}
	for _, ip := range ips {
		if g.ipBlocked(ip) {
			return fmt.Errorf("%w: host %q resolves to blocked address %s", ErrInvalidURL, u.Hostname(), ip)
		}
	}
	if p := g.effectivePanelPort(); p > 0 && port == p {
		return fmt.Errorf("%w: panel port %d not allowed", ErrInvalidURL, port)
	}
	return nil
}

// SafeDialContext resolves addr, validates every resolved IP and dials only
// a verified address, closing the DNS rebinding window between validation
// and connection.
func (g *Guard) SafeDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		host, port = addr, ""
	}
	if g.allowsPrivate() || g.hostAllowed(host) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	ips, rerr := g.resolveHost(ctx, host)
	if rerr != nil {
		return nil, fmt.Errorf("netguard: resolve %q: %w", host, rerr)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("netguard: no addresses for %q", host)
	}
	var lastErr error
	for _, ip := range ips {
		if g.ipBlocked(ip) {
			lastErr = fmt.Errorf("netguard: blocked address %s for host %q", ip, host)
			continue
		}
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	return nil, lastErr
}

func effectivePort(u *url.URL) int {
	if ps := u.Port(); ps != "" {
		p, err := strconv.Atoi(ps)
		if err == nil {
			return p
		}
		return -1
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return 443
	case "http":
		return 80
	}
	return -1
}

func defaultLookupIP(ctx context.Context, host string) ([]net.IP, error) {
	lctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(lctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		ips = append(ips, a.IP)
	}
	return ips, nil
}

func (g *Guard) resolveHost(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	g.mu.RLock()
	lookup := g.lookupIP
	g.mu.RUnlock()
	if lookup == nil {
		lookup = defaultLookupIP
	}
	return lookup(ctx, host)
}

// ipBlocked reports whether ip is a loopback, link-local, private (RFC1918),
// ULA, unspecified, multicast or local-interface address.
func (g *Guard) ipBlocked(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	if g.isLocalInterfaceIP(ip) {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		for _, n := range blockedV4Ranges {
			if n.Contains(v4) {
				return true
			}
		}
		return false
	}
	for _, n := range blockedV6Ranges {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// isLocalInterfaceIP reports whether ip belongs to one of the machine's own
// network interfaces (block-own-IP SSRF guard).
func (g *Guard) isLocalInterfaceIP(ip net.IP) bool {
	g.localOnce.Do(func() {
		g.mu.Lock()
		g.localIPs = discoverLocalInterfaceIPs()
		g.mu.Unlock()
	})
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.localIPs == nil {
		return false
	}
	_, ok := g.localIPs[ip.String()]
	return ok
}

// discoverLocalInterfaceIPs collects every unicast IP bound to local
// network interfaces (mirrors Open-Box netguard.discoverLocalInterfaceIPs).
func discoverLocalInterfaceIPs() map[string]struct{} {
	out := map[string]struct{}{}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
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
		if v4 := ip.To4(); v4 != nil {
			ip = v4
		} else {
			ip = ip.To16()
		}
		if ip != nil {
			out[ip.String()] = struct{}{}
		}
	}
	return out
}

// defaultGuard backs the package-level helpers.
var defaultGuard = NewGuard()

// Default returns the process-wide Guard.
func Default() *Guard { return defaultGuard }

// SetDefaultPanelPort sets the panel port on the default Guard.
func SetDefaultPanelPort(port int) { defaultGuard.SetPanelPort(port) }

// ValidateURL validates rawURL against the default Guard.
func ValidateURL(rawURL string) error { return defaultGuard.ValidateURL(rawURL) }

// SafeDialContext dials addr through the default Guard, see Guard.SafeDialContext.
func SafeDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return defaultGuard.SafeDialContext(ctx, network, addr)
}

// SafeTransport returns an http.Transport whose dialer routes through the
// default Guard, for use with http.Client in SSRF-exposed code paths.
func SafeTransport() *http.Transport {
	return &http.Transport{
		DialContext:     SafeDialContext,
		MaxIdleConns:    100,
		IdleConnTimeout: 90 * time.Second,
	}
}
