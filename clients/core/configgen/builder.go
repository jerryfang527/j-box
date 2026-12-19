// Package configgen renders a paired client's bundle into a runnable
// sing-box or mihomo configuration file.
package configgen

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"jbox/clients/core/store"
	"jbox/internal/collector"
	"jbox/internal/engine"
	"jbox/internal/storage"
)

// Kernel identifiers.
const (
	KernelSingBox = "sing-box"
	KernelMihomo  = "mihomo"
)

// Proxy modes.
const (
	ModeSysProxy = "sysproxy"
	ModeTUN      = "tun"
)

// Defaults applied when the caller leaves fields unset.
const (
	DefaultMixedPort      = 7890
	DefaultControllerAddr = "127.0.0.1:19090"
	// DefaultTunStack unifies Sing-Box and Mihomo on the "mixed" stack
	// (system for gVisor-capable platforms, falling back to gVisor elsewhere).
	DefaultTunStack = "mixed"
)

// Nameserver sets patched into every generated mihomo client config:
// DefaultNameservers bootstraps DoH hostnames, ProxyServerNameservers
// resolves proxy server domains (airport endpoints). Exposed so the
// controller can report the effective values to the UI.
var (
	DefaultNameservers     = []string{"223.5.5.5", "119.29.29.29"}
	ProxyServerNameservers = []string{"system", "223.5.5.5", "119.29.29.29"}
)

// BuildOptions overrides bundle-derived settings when generating a config.
type BuildOptions struct {
	Kernel           string
	ProxyMode        string
	MixedPort        int
	ControllerAddr   string
	ControllerSecret string
	DirectDNSMode    string
	// Optional per-client DNS overrides (empty/nil = keep the bundle value).
	DirectDNS  string
	ProxyDNS   string
	FakeIP     *bool
	RulesetDir string
	// AllowLAN, when true, binds client inbounds to 0.0.0.0 / sets
	// allow-lan: true. Default (false) binds to 127.0.0.1 only so a client on
	// public Wi-Fi never becomes an open proxy.
	AllowLAN bool
	// LocalDNS is the physical NIC's DNS list injected by the daemon. When
	// non-empty (after loopback/TUN filtering) it is preferred as the
	// direct/local DNS upstream; otherwise the existing defaults are kept.
	LocalDNS []string
	// IPv6 enables IPv6 routing: Mihomo emits ipv6:true and Sing-Box's TUN
	// inbound gains an IPv6 address; when false the TUN is IPv4-only.
	IPv6 bool
	// AllTraffic enables global proxy mode: CN-split rules are dropped and the
	// final route points at the main proxy group (private ranges and custom
	// direct rules still bypass).
	AllTraffic bool
	// DirectBypass forces private/LAN/CN traffic to route direct regardless of
	// the router profile's own bypass flags.
	DirectBypass bool
	// CustomRules are injected ahead of the CN-split rules (highest priority).
	CustomRules []store.CustomRule
	// AppsMode / AppsList enable the per-app split on both kernels:
	// "include" routes only the listed process names through the main proxy
	// group (everything else goes direct), "exclude" forces the listed
	// process names direct. "all" or an empty list disables the split.
	AppsMode string
	AppsList []string
	// GoogleCnRewrite routes google.cn / googleapis.cn / g.cn through the
	// main proxy group ahead of the CN rules. When GoogleCnDNSAddr is also
	// set (e.g. the Addr of a dnsrewrite.GoogleCnServer) those names are
	// additionally resolved through that local rewrite server.
	GoogleCnRewrite bool
	GoogleCnDNSAddr string
	// ChainProxies defines the sequential proxy hops applied on top of the
	// rendered config: for each enabled entry traffic landing on the
	// LandingTag node is first passed through the FrontTag node/outbound.
	// Entries whose front/landing tags are not present in the generated
	// outbounds, or that would form a cycle, are skipped.
	ChainProxies []store.ChainProxy
}

// appsInclude reports whether the per-app split is active in "include" mode.
func (o BuildOptions) appsInclude() bool {
	return o.AppsMode == store.AppsModeInclude && len(appsProcessNames(o.AppsList)) > 0
}

// hasClientSplit reports whether any Wave A post-processing option is set.
func (o BuildOptions) hasClientSplit() bool {
	return o.GoogleCnRewrite ||
		((o.AppsMode == store.AppsModeInclude || o.AppsMode == store.AppsModeExclude) && len(o.AppsList) > 0)
}

// SkippedNode records a node dropped during sanitization so callers can report
// exactly which bundled nodes failed validation (and why) without aborting the
// whole config build.
type SkippedNode struct {
	Tag    string `json:"tag"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// BuildResult carries the rendered config body plus any nodes skipped during
// sanitization. Data is intentionally excluded from JSON serialization.
type BuildResult struct {
	Data         []byte        `json:"-"`
	SkippedNodes []SkippedNode `json:"skippedNodes,omitempty"`
}

// BuildClientConfig renders bundle with opts and returns the suggested file
// name and the config body. It delegates to BuildClientConfigWithReport and
// keeps the original signature for backward compatibility.
func BuildClientConfig(bundle *collector.ClientSyncBundle, opts BuildOptions) (filename string, content string, err error) {
	res, err := BuildClientConfigWithReport(bundle, opts)
	if err != nil {
		return "", "", err
	}
	return clientConfigFilename(opts.Kernel), string(res.Data), nil
}

// clientConfigFilename returns the conventional file name for a kernel.
func clientConfigFilename(kernel string) string {
	switch kernel {
	case KernelMihomo:
		return "mihomo.yaml"
	default:
		return "sing-box.json"
	}
}

// supportedNodeProtocols is the whitelist of proxy protocols the client config
// generator understands. Anything else is treated as unsupported and skipped.
var supportedNodeProtocols = map[string]bool{
	"ss": true, "ssr": true, "vmess": true, "vless": true,
	"trojan": true, "hysteria": true, "hysteria2": true, "hy2": true,
	"tuic": true, "anytls": true, "socks": true, "socks5": true,
	"http": true, "https": true, "wireguard": true,
}

// isPortlessProtocol reports whether a protocol carries no numeric TCP/UDP
// port (wireguard and any peer-based protocol), so a zero port is not a
// validation error for it.
func isPortlessProtocol(protocol string) bool {
	p := strings.ToLower(strings.TrimSpace(protocol))
	return p == "wireguard" || strings.Contains(p, "peer")
}

// SanitizeBundleNodes validates every node in the bundle, skipping (rather than
// failing on) bad nodes: empty name/tag, unsupported protocol, empty server,
// invalid port, or duplicate tags. Group member/outbound references and
// selections pointing at skipped nodes are pruned so the kernel never sees an
// "outbound not found". The returned bundle is a shallow copy of the original
// with fresh Nodes/Groups/Selections slices — the caller's bundle is never
// mutated.
func SanitizeBundleNodes(bundle *collector.ClientSyncBundle) (*collector.ClientSyncBundle, []SkippedNode) {
	if bundle == nil {
		return nil, nil
	}
	out := *bundle
	out.Nodes = make([]storage.Node, 0, len(bundle.Nodes))
	skipped := make([]SkippedNode, 0)
	validTags := make(map[string]bool, len(bundle.Nodes))
	skippedTags := make(map[string]bool)

	for _, n := range bundle.Nodes {
		tag := strings.TrimSpace(n.Tag)
		reason, detail := nodeSkipReason(n, tag, validTags)
		if reason == "" {
			validTags[tag] = true
			out.Nodes = append(out.Nodes, n)
			continue
		}
		skipped = append(skipped, SkippedNode{Tag: tag, Reason: reason, Detail: detail})
		if tag != "" && !validTags[tag] {
			skippedTags[tag] = true
		}
	}

	out.Groups = dropSkippedGroupRefs(bundle.Groups, skippedTags)
	out.Selections = dropSkippedSelectionRefs(bundle.Selections, skippedTags)
	return &out, skipped
}

// nodeSkipReason returns a human-readable skip reason (and optional detail)
// for a node that fails validation, or empty strings when the node is valid.
func nodeSkipReason(n storage.Node, tag string, valid map[string]bool) (string, string) {
	name := strings.TrimSpace(n.Name)
	if tag == "" || name == "" {
		return "节点名为空", fmt.Sprintf("name=%q tag=%q", name, tag)
	}
	proto := strings.ToLower(strings.TrimSpace(n.Protocol))
	if proto == "" || !supportedNodeProtocols[proto] {
		return "不支持的协议", strings.TrimSpace(n.Protocol)
	}
	if strings.TrimSpace(n.Server) == "" {
		return "服务器地址为空", ""
	}
	if !isPortlessProtocol(proto) && (n.Port <= 0 || n.Port > 65535) {
		return "端口非法", fmt.Sprintf("port=%d", n.Port)
	}
	if valid[tag] {
		return "重复 tag", tag
	}
	return "", ""
}

// dropSkippedGroupRefs removes group members/outbounds that reference a skipped
// node tag. Group-name references and reserved pseudo-tags (DIRECT/REJECT/...) are
// left untouched.
func dropSkippedGroupRefs(groups []storage.Group, skipped map[string]bool) []storage.Group {
	if len(groups) == 0 || len(skipped) == 0 {
		return groups
	}
	out := make([]storage.Group, len(groups))
	for i, g := range groups {
		out[i] = g
		out[i].Members = dropSkippedTags(g.Members, skipped)
		out[i].Outbounds = dropSkippedTags(g.Outbounds, skipped)
	}
	return out
}

func dropSkippedTags(tags []string, skipped map[string]bool) []string {
	if len(tags) == 0 {
		return tags
	}
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if skipped[t] {
			continue
		}
		out = append(out, t)
	}
	return out
}

// dropSkippedSelectionRefs prunes selections whose value points at a skipped
// node tag, returning a fresh map (or the original when nothing changed).
func dropSkippedSelectionRefs(sel map[string]string, skipped map[string]bool) map[string]string {
	if len(sel) == 0 || len(skipped) == 0 {
		return sel
	}
	out := make(map[string]string, len(sel))
	for k, v := range sel {
		if skipped[v] {
			continue
		}
		out[k] = v
	}
	return out
}

// BuildClientConfigWithReport renders bundle (sanitizing bad nodes first) with
// opts and returns the config body plus the list of skipped nodes. It returns a
// descriptive error only when every node in the bundle was invalid.
func BuildClientConfigWithReport(bundle *collector.ClientSyncBundle, opts BuildOptions) (*BuildResult, error) {
	if bundle == nil {
		return nil, errors.New("configgen: nil bundle")
	}

	sane, skipped := SanitizeBundleNodes(bundle)
	if sane == nil {
		return nil, errors.New("configgen: nil bundle")
	}
	if len(bundle.Nodes) > 0 && len(sane.Nodes) == 0 {
		return nil, fmt.Errorf("configgen: 所有节点均无效（已跳过 %d 个节点）", len(skipped))
	}

	prof := sane.Profile
	if len(sane.Selections) > 0 {
		mergedSel := map[string]string{}
		for k, v := range prof.Selections {
			mergedSel[k] = v
		}
		for k, v := range sane.Selections {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				mergedSel[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		prof.Selections = mergedSel
	}
	prof.Kernel = opts.Kernel
	if opts.MixedPort > 0 {
		prof.MixedPort = opts.MixedPort
	} else if prof.MixedPort <= 0 {
		prof.MixedPort = DefaultMixedPort
	}
	if opts.ControllerAddr != "" {
		prof.ControllerAddr = opts.ControllerAddr
	} else if prof.ControllerAddr == "" {
		prof.ControllerAddr = DefaultControllerAddr
	}
	prof.ControllerSec = opts.ControllerSecret
	prof.TunEnable = opts.ProxyMode == ModeTUN
	if prof.TunEnable && prof.TunStack == "" {
		prof.TunStack = DefaultTunStack
	}
	if opts.DirectDNS != "" {
		prof.DirectDNS = strings.TrimSpace(opts.DirectDNS)
	} else if opts.DirectDNSMode == engine.DNSModeSystem {
		prof.DirectDNS = engine.DNSModeSystem
	}
	if opts.ProxyDNS != "" {
		prof.ProxyDNS = strings.TrimSpace(opts.ProxyDNS)
	}
	if opts.FakeIP != nil {
		prof.DNS.FakeIP = *opts.FakeIP
	}
	// v0.1.518 feature toggles.
	prof.IPv6 = opts.IPv6
	if opts.DirectBypass {
		prof.Rules.BypassLAN = true
		prof.Rules.BypassCN = true
		prof.Routing.Rules.BypassLAN = true
		prof.Routing.Rules.BypassCN = true
	}
	// Effective fake-ip flag (bundle value overridden by opts.FakeIP).
	fakeIP := prof.DNS.FakeIP
	// Filter the daemon-injected local DNS list down to safe upstreams.
	localDNS := filterLocalDNS(opts.LocalDNS)

	switch opts.Kernel {
	case KernelSingBox:
		out, err := engine.BuildSingBoxJSON(prof, sane.Nodes, sane.Groups)
		if err != nil {
			return nil, fmt.Errorf("configgen: build sing-box: %w", err)
		}
		out = patchSingBoxClientConfig(out, opts.RulesetDir, opts.AllowLAN, fakeIP, localDNS)
		out = applySingBoxClientOptions(out, opts)
		return &BuildResult{Data: []byte(out), SkippedNodes: skipped}, nil
	case KernelMihomo:
		out, err := engine.BuildMihomoYAML(prof, sane.Nodes, sane.Groups)
		if err != nil {
			return nil, fmt.Errorf("configgen: build mihomo: %w", err)
		}
		out = patchMihomoClientConfig(out, opts.RulesetDir, opts.AllowLAN, localDNS)
		out = applyMihomoClientOptions(out, opts)
		return &BuildResult{Data: []byte(out), SkippedNodes: skipped}, nil
	default:
		return nil, fmt.Errorf("configgen: unsupported kernel %q", opts.Kernel)
	}
}

// Prefixes of the router-only AI probe scaffolding that must never leak
// into a client bundle: 16 dedicated inbounds plus 16 hidden selectors.
const (
	aiProbeInboundPrefix  = "ai-probe-in-"
	aiProbeMihomoPrefix   = "ai-probe-"
	aiProbeOutboundPrefix = "__AI_PROBE_"
)

// patchSingBoxClientConfig switches bundled rule-sets to local offline .srs files
// (eliminating startup CDN hangs), rewrites remaining remote URLs away from
// testingcf.jsdelivr.net, enables cache_file persistence, strips the
// router-only AI probe inbounds/outbounds/rules, tightens client listening to
// loopback (unless allowLAN), injects the local DNS upstreams when provided,
// and emits a fakeip DNS server + rule when fakeIP is enabled.
func patchSingBoxClientConfig(raw, rulesetDir string, allowLAN, fakeIP bool, localDNS []string) string {
	raw = strings.ReplaceAll(raw, "https://testingcf.jsdelivr.net/", "https://fastly.jsdelivr.net/")
	var cfg map[string]any
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return raw
	}
	stripSingBoxAIProbe(cfg)
	exp, _ := cfg["experimental"].(map[string]any)
	if exp == nil {
		exp = map[string]any{}
		cfg["experimental"] = exp
	}
	if _, ok := exp["cache_file"]; !ok {
		exp["cache_file"] = map[string]any{"enabled": true, "path": "sing-box-cache.db"}
	}
	// Client-mode hardening: default to loopback-only listening.
	if !allowLAN {
		tightenSingBoxListen(cfg)
	}
	// Prefer the daemon-injected local DNS as the direct/local upstream.
	if len(localDNS) > 0 {
		applySingBoxLocalDNS(cfg, localDNS)
	}
	// Align Sing-Box with Mihomo's fake-ip support when the profile enables it.
	if fakeIP {
		applySingBoxFakeIP(cfg)
	}
	if rulesetDir != "" {
		if route, ok := cfg["route"].(map[string]any); ok {
			if rsList, ok := route["rule_set"].([]any); ok {
				for i, item := range rsList {
					rs, ok := item.(map[string]any)
					if !ok {
						continue
					}
					tag, _ := rs["tag"].(string)
					if tag == "" {
						continue
					}
					localPath := filepath.Join(rulesetDir, tag+".srs")
					if fi, err := os.Stat(localPath); err == nil && !fi.IsDir() {
						rsList[i] = map[string]any{
							"type":   "local",
							"tag":    tag,
							"format": "binary",
							"path":   filepath.ToSlash(localPath),
						}
					}
				}
			}
		}
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return raw
	}
	return string(b)
}

// isAIProbeName reports whether a tag/name belongs to the router-only AI
// probe scaffolding. Mihomo names its listeners "ai-probe-<n>" while
// sing-box uses "ai-probe-in-<n>"; the broader prefix covers both.
func isAIProbeName(s string) bool {
	return strings.HasPrefix(s, aiProbeInboundPrefix) || strings.HasPrefix(s, aiProbeMihomoPrefix)
}

// isAIProbeOutboundName reports whether a tag/name is a hidden AI probe
// selector ("__AI_PROBE_<n>__").
func isAIProbeOutboundName(s string) bool {
	return strings.HasPrefix(s, aiProbeOutboundPrefix)
}

// stripSingBoxAIProbe removes the 16 ai-probe inbounds, their hidden
// __AI_PROBE_ outbounds and every routing rule bound to them.
func stripSingBoxAIProbe(cfg map[string]any) {
	if list, ok := cfg["inbounds"].([]any); ok {
		kept := make([]any, 0, len(list))
		for _, raw := range list {
			ib, ok := raw.(map[string]any)
			if ok {
				tag, _ := ib["tag"].(string)
				if isAIProbeName(tag) {
					continue
				}
			}
			kept = append(kept, raw)
		}
		cfg["inbounds"] = kept
	}
	if list, ok := cfg["outbounds"].([]any); ok {
		kept := make([]any, 0, len(list))
		for _, raw := range list {
			ob, ok := raw.(map[string]any)
			if ok {
				tag, _ := ob["tag"].(string)
				if isAIProbeOutboundName(tag) {
					continue
				}
			}
			kept = append(kept, raw)
		}
		cfg["outbounds"] = kept
	}
	route, ok := cfg["route"].(map[string]any)
	if !ok {
		return
	}
	rules, ok := route["rules"].([]any)
	if !ok {
		return
	}
	kept := make([]any, 0, len(rules))
	for _, raw := range rules {
		rule, ok := raw.(map[string]any)
		if ok && ruleReferencesAIProbe(rule) {
			continue
		}
		kept = append(kept, raw)
	}
	route["rules"] = kept
}

// ruleReferencesAIProbe reports whether a sing-box route rule binds to any
// ai-probe inbound. The "inbound" field may be a string or a list of strings.
func ruleReferencesAIProbe(rule map[string]any) bool {
	switch v := rule["inbound"].(type) {
	case string:
		return isAIProbeName(v)
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && isAIProbeName(s) {
				return true
			}
		}
	case []string:
		for _, s := range v {
			if isAIProbeName(s) {
				return true
			}
		}
	}
	return false
}

// stripMihomoAIProbe removes the 16 ai-probe listeners, their hidden
// __AI_PROBE_ proxy-groups and every rule line referencing them.
func stripMihomoAIProbe(cfg map[string]any) {
	if list, ok := cfg["listeners"].([]any); ok {
		kept := make([]any, 0, len(list))
		for _, raw := range list {
			l, ok := raw.(map[string]any)
			if ok {
				name, _ := l["name"].(string)
				if isAIProbeName(name) {
					continue
				}
			}
			kept = append(kept, raw)
		}
		cfg["listeners"] = kept
	}
	if list, ok := cfg["proxy-groups"].([]any); ok {
		kept := make([]any, 0, len(list))
		for _, raw := range list {
			g, ok := raw.(map[string]any)
			if ok {
				name, _ := g["name"].(string)
				if isAIProbeOutboundName(name) {
					continue
				}
			}
			kept = append(kept, raw)
		}
		cfg["proxy-groups"] = kept
	}
	if list, ok := cfg["rules"].([]any); ok {
		kept := make([]any, 0, len(list))
		for _, raw := range list {
			line, ok := raw.(string)
			if ok && (strings.Contains(line, aiProbeOutboundPrefix) || strings.Contains(line, aiProbeInboundPrefix)) {
				continue
			}
			kept = append(kept, raw)
		}
		cfg["rules"] = kept
	}
}

// patchMihomoClientConfig switches bundled rule-providers to local offline .mrs
// files so Mihomo starts instantly without waiting on external CDNs. It also
// strips the router-only AI probe listeners/groups/rules (even when no ruleset
// directory is supplied), tightens client listening to loopback (unless
// allowLAN), and injects the local DNS upstreams when provided.
func patchMihomoClientConfig(raw, rulesetDir string, allowLAN bool, localDNS []string) string {
	raw = strings.ReplaceAll(raw, "https://testingcf.jsdelivr.net/", "https://fastly.jsdelivr.net/")
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		return raw
	}
	stripMihomoAIProbe(cfg)
	// Client-mode hardening: bind to loopback only unless the caller opted in.
	cfg["allow-lan"] = allowLAN
	// Ensure Mihomo resolves proxy server hostnames (e.g. airport domains like
	// *.459292.xyz) and DoH bootstraps through direct/system DNS instead of
	// blocked overseas DoH servers.
	if dnsCfg, ok := cfg["dns"].(map[string]any); ok {
		dnsCfg["default-nameserver"] = []string{"223.5.5.5", "119.29.29.29"}
		dnsCfg["proxy-server-nameserver"] = []string{"223.5.5.5", "119.29.29.29"}
		if len(localDNS) > 0 {
			dnsCfg["nameserver"] = localDNS
			if _, has := dnsCfg["direct-nameserver"]; has {
				dnsCfg["direct-nameserver"] = localDNS
			}
		}
	}
	if rulesetDir == "" {
		b, err := yaml.Marshal(cfg)
		if err != nil {
			return raw
		}
		return string(b)
	}
	rps, ok := cfg["rule-providers"].(map[string]any)
	if !ok {
		b, err := yaml.Marshal(cfg)
		if err != nil {
			return raw
		}
		return string(b)
	}
	changed := false
	for tag, item := range rps {
		rp, ok := item.(map[string]any)
		if !ok {
			continue
		}
		localPath := filepath.Join(rulesetDir, tag+".mrs")
		if fi, err := os.Stat(localPath); err == nil && !fi.IsDir() {
			rp["type"] = "file"
			rp["path"] = filepath.ToSlash(localPath)
			delete(rp, "url")
			delete(rp, "interval")
			changed = true
		}
	}
	if !changed {
		b, err := yaml.Marshal(cfg)
		if err != nil {
			return raw
		}
		return string(b)
	}
	b, err := yaml.Marshal(cfg)
	if err != nil {
		return raw
	}
	return string(b)
}

// --- client config hardening helpers ---

// filterLocalDNS returns a deduplicated list of the given DNS addresses that
// are safe to use as direct/local upstreams. Loopback (127.x, ::1), link-local,
// CGNAT, and TUN/fake-ip ranges are dropped so the client never points its own
// DNS back at itself (or at a TUN adapter that is not yet up).
func filterLocalDNS(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, a := range raw {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if !safeLocalDNS(a) {
			continue
		}
		if _, dup := seen[a]; dup {
			continue
		}
		seen[a] = struct{}{}
		out = append(out, a)
	}
	return out
}

// safeLocalDNS reports whether a bare IP or IP:port is a usable local DNS
// upstream (not loopback, link-local, CGNAT or a TUN/fake-ip address).
func safeLocalDNS(addr string) bool {
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	// Drop TUN/fake-ip ranges: 198.18.0.0/15 (sing-box & mihomo fake-ip) and
	// the sing-box TUN subnet 172.19.0.0/30, plus CGNAT 100.64.0.0/10.
	for _, cidr := range tunLoopbackCIDRs {
		if cidr.Contains(ip) {
			return false
		}
	}
	return true
}

// tunLoopbackCIDRs are the address ranges a client's own TUN adapter or
// fake-ip pool may occupy; a DNS upstream in these ranges would loop.
var tunLoopbackCIDRs = func() []*net.IPNet {
	cidrs := []string{
		"198.18.0.0/15", // fake-ip (sing-box + mihomo)
		"100.64.0.0/10", // CGNAT, commonly used for TUN
		"172.19.0.0/30", // sing-box tun0 address
	}
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		if _, n, err := net.ParseCIDR(c); err == nil {
			out = append(out, n)
		}
	}
	return out
}()

// tightenSingBoxListen binds the primary mixed inbound to loopback so a client
// on public Wi-Fi is not an open proxy. The ai-probe inbounds are already
// loopback-bound and stripped separately.
func tightenSingBoxListen(cfg map[string]any) {
	list, ok := cfg["inbounds"].([]any)
	if !ok {
		return
	}
	for _, raw := range list {
		ib, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if ib["tag"] == "mixed-in" {
			ib["listen"] = "127.0.0.1"
		}
	}
}

// applySingBoxLocalDNS replaces the "direct-dns" DNS server (the resolver used
// for CN / direct-host lookups and as route.default_domain_resolver) with the
// first filtered local DNS upstream, and appends the remaining upstreams as
// additional plain-udp servers.
func applySingBoxLocalDNS(cfg map[string]any, localDNS []string) {
	dns, ok := cfg["dns"].(map[string]any)
	if !ok {
		return
	}
	servers, ok := dns["servers"].([]any)
	if !ok {
		return
	}
	for i, raw := range servers {
		srv, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if srv["tag"] == "direct-dns" {
			host, port := splitDNSHostPort(localDNS[0])
			srv["type"] = "udp"
			srv["server"] = host
			if port > 0 {
				srv["server_port"] = port
			} else {
				delete(srv, "server_port")
			}
			// Clear any stale path/detour from a previous https/tls server.
			delete(srv, "path")
			delete(srv, "detour")
			servers[i] = srv
			break
		}
	}
	for i := 1; i < len(localDNS); i++ {
		host, port := splitDNSHostPort(localDNS[i])
		extra := map[string]any{
			"type":   "udp",
			"tag":    fmt.Sprintf("local-dns-%d", i+1),
			"server": host,
		}
		if port > 0 {
			extra["server_port"] = port
		}
		servers = append(servers, extra)
	}
	dns["servers"] = servers
}

// splitDNSHostPort splits a DNS upstream address into its host and optional
// numeric port. A bare IP returns port 0.
func splitDNSHostPort(addr string) (string, int) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return strings.Trim(addr, "[]"), 0
	}
	p, _ := strconv.Atoi(portStr)
	return strings.Trim(host, "[]"), p
}

// applySingBoxFakeIP emits a fakeip DNS server and a catch-all A/AAAA rule so
// proxy-bound domains resolve through fake-ip (matching Mihomo's enhanced-mode
// fake-ip behaviour). Direct/CN lookups still match the earlier direct-dns
// rules first.
func applySingBoxFakeIP(cfg map[string]any) {
	dns, ok := cfg["dns"].(map[string]any)
	if !ok {
		dns = map[string]any{}
		cfg["dns"] = dns
	}
	servers, _ := dns["servers"].([]any)
	if servers == nil {
		servers = []any{}
	}
	// Avoid emitting a duplicate fakeip server on repeated patches.
	hasFakeIP := false
	for _, raw := range servers {
		if srv, ok := raw.(map[string]any); ok && srv["tag"] == "fakeip" {
			hasFakeIP = true
			break
		}
	}
	if !hasFakeIP {
		servers = append(servers, map[string]any{
			"type":        "fakeip",
			"tag":         "fakeip",
			"inet4_range": "198.18.0.0/15",
			"inet6_range": "fc00::/18",
		})
		dns["servers"] = servers
	}
	rules, _ := dns["rules"].([]any)
	if rules == nil {
		rules = []any{}
	}
	hasRule := false
	for _, raw := range rules {
		if r, ok := raw.(map[string]any); ok && r["server"] == "fakeip" {
			hasRule = true
			break
		}
	}
	if !hasRule {
		rules = append(rules, map[string]any{
			"query_type": []string{"A", "AAAA"},
			"server":     "fakeip",
		})
		dns["rules"] = rules
	}
}

// --- v0.1.518 feature toggles (CustomRules / AllTraffic / IPv6) ---

// applySingBoxClientOptions post-processes a rendered sing-box JSON config with
// the v0.1.518 client feature toggles. It is a no-op when none are set.
func applySingBoxClientOptions(raw string, opts BuildOptions) string {
	if !opts.AllTraffic && !opts.IPv6 && len(opts.CustomRules) == 0 && !opts.hasClientSplit() && len(opts.ChainProxies) == 0 {
		return raw
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return raw
	}
	applySingBoxCustomRules(cfg, opts.CustomRules, singBoxGoogleCnRouteRule(opts)...)
	if opts.AllTraffic {
		applySingBoxAllTraffic(cfg)
	}
	applySingBoxGoogleCnDNS(cfg, opts)
	applySingBoxAppsMode(cfg, opts)
	applySingBoxIPv6(cfg, opts.IPv6)
	applySingBoxChainProxies(cfg, opts.ChainProxies)
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return raw
	}
	return string(b)
}

// applyMihomoClientOptions post-processes a rendered mihomo YAML config with the
// v0.1.518 client feature toggles. IPv6 is handled via profile.IPv6 (the engine
// emits ipv6:true/false), so only CustomRules and AllTraffic need post-patching.
// The Google CN route lines ride along with the custom rules (which stay in
// front of them); the per-app split runs last because it decides the fallback.
func applyMihomoClientOptions(raw string, opts BuildOptions) string {
	if !opts.AllTraffic && len(opts.CustomRules) == 0 && !opts.hasClientSplit() && len(opts.ChainProxies) == 0 {
		return raw
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		return raw
	}
	applyMihomoCustomRules(cfg, opts.CustomRules, mihomoGoogleCnRouteLines(opts)...)
	if opts.AllTraffic {
		applyMihomoAllTraffic(cfg)
	}
	applyMihomoGoogleCnDNS(cfg, opts)
	applyMihomoAppsMode(cfg, opts)
	applyMihomoChainProxies(cfg, opts.ChainProxies)
	b, err := yaml.Marshal(cfg)
	if err != nil {
		return raw
	}
	return string(b)
}

// customRuleOutboundSingBox maps a CustomRule action to the sing-box outbound
// tag ("proxy" = main proxy group, "direct" = direct, "block" = block).
func customRuleOutboundSingBox(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "proxy":
		return "proxy"
	case "direct":
		return "direct"
	case "block":
		return "block"
	default:
		return ""
	}
}

// customRuleOutboundMihomo maps a CustomRule action to the mihomo rule target
// ("PROXY" = main proxy group, "DIRECT" = direct, "REJECT" = reject).
func customRuleOutboundMihomo(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "proxy":
		return "PROXY"
	case "direct":
		return "DIRECT"
	case "block":
		return "REJECT"
	default:
		return ""
	}
}

// applySingBoxCustomRules prepends user custom rules ahead of the CN-split rules.
// The leading sniff / hijack-dns action rules are preserved at the very front so
// domain matching keeps working. Any extra rules are inserted directly after
// the custom rules (used for the opt-in Google CN route rule).
func applySingBoxCustomRules(cfg map[string]any, rules []store.CustomRule, extra ...map[string]any) {
	if len(rules) == 0 && len(extra) == 0 {
		return
	}
	var custom []map[string]any
	for _, r := range rules {
		out := customRuleOutboundSingBox(r.Action)
		if out == "" {
			continue
		}
		rule := map[string]any{"outbound": out}
		switch r.Type {
		case "domain_suffix":
			rule["domain_suffix"] = []string{r.Value}
		case "domain":
			rule["domain"] = []string{r.Value}
		case "domain_keyword":
			rule["domain_keyword"] = []string{r.Value}
		case "ip_cidr":
			rule["ip_cidr"] = []string{r.Value}
		default:
			continue
		}
		custom = append(custom, rule)
	}
	if len(custom) == 0 && len(extra) == 0 {
		return
	}
	route, ok := cfg["route"].(map[string]any)
	if !ok {
		route = map[string]any{}
		cfg["route"] = route
	}
	existing, _ := route["rules"].([]any)
	head, tail := splitSingBoxActionHead(existing)
	merged := make([]any, 0, len(head)+len(custom)+len(extra)+len(tail))
	merged = append(merged, head...)
	for _, c := range custom {
		merged = append(merged, c)
	}
	for _, e := range extra {
		merged = append(merged, e)
	}
	merged = append(merged, tail...)
	route["rules"] = merged
}

// applySingBoxAllTraffic drops the CN-split rules and routes everything else
// through the main proxy group, while preserving private-range bypass and the
// already-injected custom direct rules.
func applySingBoxAllTraffic(cfg map[string]any) {
	route, ok := cfg["route"].(map[string]any)
	if !ok {
		return
	}
	route["final"] = "proxy"
	rules, _ := route["rules"].([]any)
	kept := make([]any, 0, len(rules))
	for _, raw := range rules {
		m, ok := raw.(map[string]any)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		if isSingBoxCNBypassRule(m) {
			continue
		}
		kept = append(kept, raw)
	}
	ensureSingBoxPrivateRule(&kept)
	route["rules"] = kept
}

// isSingBoxCNBypassRule reports whether a sing-box route rule routes CN /
// domestic traffic direct and should be dropped in global proxy mode.
func isSingBoxCNBypassRule(m map[string]any) bool {
	out, _ := m["outbound"].(string)
	if out == "国内" {
		return true
	}
	if out != "direct" {
		return false
	}
	rs, ok := m["rule_set"].([]any)
	if !ok {
		return false
	}
	for _, raw := range rs {
		s, _ := raw.(string)
		if strings.HasPrefix(s, "geosite-cn") || strings.HasPrefix(s, "geoip-cn") || strings.HasPrefix(s, "geoip-private") {
			return true
		}
	}
	return false
}

// ensureSingBoxPrivateRule guarantees an ip_is_private -> direct rule exists.
func ensureSingBoxPrivateRule(rules *[]any) {
	for _, raw := range *rules {
		if m, ok := raw.(map[string]any); ok {
			if b, _ := m["ip_is_private"].(bool); b {
				return
			}
		}
	}
	*rules = append([]any{map[string]any{"ip_is_private": true, "outbound": "direct"}}, *rules...)
}

// applySingBoxIPv6 adds/removes the TUN IPv6 address according to the IPv6 flag.
func applySingBoxIPv6(cfg map[string]any, ipv6 bool) {
	inbounds, ok := cfg["inbounds"].([]any)
	if !ok {
		return
	}
	for _, raw := range inbounds {
		ib, ok := raw.(map[string]any)
		if !ok || ib["type"] != "tun" {
			continue
		}
		addrs, _ := ib["address"].([]any)
		filtered := make([]any, 0, len(addrs)+1)
		hasV6 := false
		for _, a := range addrs {
			s, _ := a.(string)
			if s == "" {
				continue
			}
			if strings.Contains(s, ":") {
				hasV6 = true
				if ipv6 {
					filtered = append(filtered, a)
				}
				continue
			}
			filtered = append(filtered, a)
		}
		if ipv6 && !hasV6 {
			filtered = append(filtered, "fdfe:dcba:9876::1/126")
		}
		ib["address"] = filtered
	}
}

// applyMihomoCustomRules prepends user custom rules ahead of the CN-split rules.
// Any extra lines are inserted directly after them (Google CN route lines).
func applyMihomoCustomRules(cfg map[string]any, rules []store.CustomRule, extra ...string) {
	if len(rules) == 0 && len(extra) == 0 {
		return
	}
	var custom []any
	for _, r := range rules {
		target := customRuleOutboundMihomo(r.Action)
		if target == "" {
			continue
		}
		var line string
		switch r.Type {
		case "domain_suffix":
			line = "DOMAIN-SUFFIX," + r.Value + "," + target
		case "domain":
			line = "DOMAIN," + r.Value + "," + target
		case "domain_keyword":
			line = "DOMAIN-KEYWORD," + r.Value + "," + target
		case "ip_cidr":
			line = "IP-CIDR," + r.Value + "," + target + ",no-resolve"
		default:
			continue
		}
		custom = append(custom, line)
	}
	if len(custom) == 0 && len(extra) == 0 {
		return
	}
	custom = append(custom, toAnySlice(extra)...)
	existing, _ := cfg["rules"].([]any)
	merged := make([]any, 0, len(custom)+len(existing))
	merged = append(merged, custom...)
	merged = append(merged, existing...)
	cfg["rules"] = merged
}

// applyMihomoAllTraffic drops CN-split rules and routes everything else through
// the main proxy group while preserving private-range and custom direct rules.
func applyMihomoAllTraffic(cfg map[string]any) {
	rules, _ := cfg["rules"].([]any)
	kept := make([]any, 0, len(rules)+1)
	for _, raw := range rules {
		line, ok := raw.(string)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		if strings.HasPrefix(line, "MATCH,") || isMihomoCNBypassRule(line) {
			continue
		}
		kept = append(kept, raw)
	}
	ensureMihomoPrivateRules(&kept)
	kept = append(kept, "MATCH,PROXY")
	cfg["rules"] = kept
}

// isMihomoCNBypassRule reports whether a mihomo rule line routes CN / domestic
// traffic direct and should be dropped in global proxy mode.
func isMihomoCNBypassRule(line string) bool {
	if !strings.HasPrefix(line, "RULE-SET,") {
		return false
	}
	parts := strings.Split(line, ",")
	if len(parts) < 3 {
		return false
	}
	rs := parts[1]
	if strings.HasPrefix(rs, "geosite-cn") || strings.HasPrefix(rs, "geoip-cn") || strings.HasPrefix(rs, "geoip-private") {
		return true
	}
	return parts[2] == "国内"
}

// ensureMihomoPrivateRules guarantees the RFC1918 direct rules exist.
func ensureMihomoPrivateRules(rules *[]any) {
	for _, raw := range *rules {
		if line, ok := raw.(string); ok && strings.HasPrefix(line, "IP-CIDR,127.0.0.0/8,") {
			return
		}
	}
	*rules = append([]any{
		"IP-CIDR,127.0.0.0/8,DIRECT,no-resolve",
		"IP-CIDR,10.0.0.0/8,DIRECT,no-resolve",
		"IP-CIDR,172.16.0.0/12,DIRECT,no-resolve",
		"IP-CIDR,192.168.0.0/16,DIRECT,no-resolve",
	}, *rules...)
}
