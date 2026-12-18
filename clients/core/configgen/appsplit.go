package configgen

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"jbox/clients/core/store"
)

// --- per-app split (AppsMode / AppsList) and Google CN rewrite ---
//
// Both features are post-processing layers over the engine output, so they
// apply identically to bundles from a router and to standalone bundles.
//
// Resulting rule order (identical on both kernels):
//   1. protocol actions (sniff / hijack-dns)          [sing-box only]
//   2a. process_name -> direct                        [exclude mode]
//   2b. private / LAN ranges            -> direct
//   3. process_name / PROCESS-NAME     -> proxy      [include mode]
//   4. client custom rules
//   5. Google CN suffixes              -> main proxy group (opt-in)
//   6. router custom rules + CN-split / policy rules  (dropped in include mode)
//   7. fallback: default outbound, or direct in include mode
//
// In include mode the process rule sits below the LAN bypass so a listed
// application can still reach printers, NAS boxes and router UIs on the
// local network. In exclude mode it sits above everything else so no custom
// or policy rule can pull an excluded application back through the proxy.

// splitSingBoxActionHead separates the leading protocol-action rules (sniff,
// hijack-dns) from the routing rules that follow.
func splitSingBoxActionHead(rules []any) (head, tail []any) {
	headDone := false
	for _, raw := range rules {
		m, ok := raw.(map[string]any)
		if !headDone && ok && m["action"] != nil {
			head = append(head, raw)
			continue
		}
		headDone = true
		tail = append(tail, raw)
	}
	return head, tail
}

// appsProcessNames normalises AppsList: trimmed, de-duplicated, without
// names that cannot be expressed in a rule (empty or containing a comma,
// which is the rule separator on mihomo).
func appsProcessNames(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		v = strings.TrimSpace(v)
		if v == "" || strings.Contains(v, ",") {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

// GoogleCnSuffixes are the Google China suffixes routed through the main
// proxy group when GoogleCnRewrite is enabled.
var GoogleCnSuffixes = []string{"google.cn", "googleapis.cn", "g.cn"}

// --- Sing-Box ---

// singBoxGoogleCnRouteRule returns the route rule that sends the Google CN
// suffixes through the main proxy group, or nil when the feature is off or
// disabled by include mode.
func singBoxGoogleCnRouteRule(opts BuildOptions) []map[string]any {
	if !opts.GoogleCnRewrite || opts.appsInclude() {
		return nil
	}
	return []map[string]any{{
		"domain_suffix": toAnySlice(GoogleCnSuffixes),
		"outbound":      "proxy",
	}}
}

// applySingBoxAppsMode injects the process_name rule. In "include" mode the
// routing table is reduced to action rules, LAN bypass, custom direct/block
// rules and the process rule, and route.final becomes direct, so only the
// listed applications use the proxy. DNS rules are untouched.
func applySingBoxAppsMode(cfg map[string]any, opts BuildOptions) {
	apps := appsProcessNames(opts.AppsList)
	if len(apps) == 0 {
		return
	}
	route, ok := cfg["route"].(map[string]any)
	if !ok {
		return
	}
	existing, _ := route["rules"].([]any)
	head, tail := splitSingBoxActionHead(existing)
	names := make([]any, len(apps))
	for i, a := range apps {
		names[i] = a
	}

	switch opts.AppsMode {
	case store.AppsModeInclude:
		kept := make([]any, 0, len(tail)+2)
		for _, raw := range tail {
			m, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if out, _ := m["outbound"].(string); out != "direct" && out != "block" {
				continue
			}
			kept = append(kept, raw)
		}
		ensureSingBoxPrivateRule(&kept)
		kept = append(kept, map[string]any{"process_name": names, "outbound": "proxy"})
		merged := make([]any, 0, len(head)+len(kept))
		merged = append(merged, head...)
		merged = append(merged, kept...)
		route["rules"] = merged
		route["final"] = "direct"
	case store.AppsModeExclude:
		// The exclusion must win over every custom / policy rule, so the
		// process rule goes first, right behind the protocol actions.
		merged := make([]any, 0, len(existing)+1)
		merged = append(merged, head...)
		merged = append(merged, map[string]any{"process_name": names, "outbound": "direct"})
		merged = append(merged, tail...)
		route["rules"] = merged
	}
}

// applySingBoxGoogleCnDNS points the Google CN suffixes at the local rewrite
// server. The matching route rule is emitted through applySingBoxCustomRules
// (singBoxGoogleCnRouteRule) so custom rules keep priority over it.
func applySingBoxGoogleCnDNS(cfg map[string]any, opts BuildOptions) {
	addr := strings.TrimSpace(opts.GoogleCnDNSAddr)
	if !opts.GoogleCnRewrite || addr == "" || opts.appsInclude() {
		return
	}
	dns, ok := cfg["dns"].(map[string]any)
	if !ok {
		dns = map[string]any{}
		cfg["dns"] = dns
	}
	const tag = "google-cn-rewrite"
	servers, _ := dns["servers"].([]any)
	for _, raw := range servers {
		if srv, ok := raw.(map[string]any); ok && srv["tag"] == tag {
			return
		}
	}
	server := singBoxDNSServerFromAddr(tag, addr)
	if server == nil {
		return
	}
	dns["servers"] = append(servers, server)
	rules, _ := dns["rules"].([]any)
	// First DNS rule: it must precede the geosite-cn -> direct-dns rule and
	// the fakeip catch-all appended by applySingBoxFakeIP.
	dns["rules"] = append([]any{map[string]any{
		"domain_suffix": toAnySlice(GoogleCnSuffixes),
		"server":        tag,
	}}, rules...)
}

// singBoxDNSServerFromAddr builds a sing-box DNS server for a bare
// host[:port] (udp) or a schemed address such as udp://, tcp://, tls:// or
// https://. It returns nil for addresses it cannot express.
func singBoxDNSServerFromAddr(tag, addr string) map[string]any {
	typ, rest := "udp", strings.TrimSpace(addr)
	if i := strings.Index(rest, "://"); i >= 0 {
		typ = strings.ToLower(rest[:i])
		rest = rest[i+3:]
	}
	switch typ {
	case "udp", "tcp", "tls", "https", "quic":
	default:
		return nil
	}
	rest = strings.TrimPrefix(rest, "//")
	path := ""
	if i := strings.IndexAny(rest, "/?"); i >= 0 {
		path = rest[i:]
		rest = rest[:i]
	}
	var host string
	port := 0
	if h, p, err := net.SplitHostPort(rest); err == nil {
		host, port = strings.Trim(h, "[]"), atoiOr0(p)
	} else if ip := net.ParseIP(strings.Trim(rest, "[]")); ip != nil {
		host = strings.Trim(rest, "[]")
	} else {
		return nil
	}
	server := map[string]any{"type": typ, "tag": tag, "server": host}
	if port > 0 {
		server["server_port"] = port
	}
	if typ == "https" || typ == "tls" || typ == "quic" {
		if path == "" {
			path = "/dns-query"
		}
		server["path"] = path
	}
	return server
}

// --- Mihomo ---

// mihomoRuleTarget returns the policy part of a "TYPE,payload,TARGET[,flags]"
// rule line, or "" when the line is not a comma-separated rule.
func mihomoRuleTarget(line string) string {
	parts := strings.Split(line, ",")
	if len(parts) < 3 {
		return ""
	}
	return strings.TrimSpace(parts[2])
}

// prependMihomoRules inserts lines at the front of the rule list.
func prependMihomoRules(cfg map[string]any, lines []string) {
	existing, _ := cfg["rules"].([]any)
	merged := make([]any, 0, len(lines)+len(existing))
	for _, l := range lines {
		merged = append(merged, l)
	}
	merged = append(merged, existing...)
	cfg["rules"] = merged
}

// mihomoGoogleCnRouteLines returns the DOMAIN-SUFFIX lines that send the
// Google CN suffixes through the main proxy group, or nil when the feature
// is off or disabled by include mode.
func mihomoGoogleCnRouteLines(opts BuildOptions) []string {
	if !opts.GoogleCnRewrite || opts.appsInclude() {
		return nil
	}
	lines := make([]string, 0, len(GoogleCnSuffixes))
	for _, s := range GoogleCnSuffixes {
		lines = append(lines, "DOMAIN-SUFFIX,"+s+",PROXY")
	}
	return lines
}

// applyMihomoAppsMode injects PROCESS-NAME rules. In "include" mode the
// table is reduced to LAN bypass, PROCESS-NAME -> PROXY, custom direct/reject
// lines, and MATCH,DIRECT, so only the listed applications use the proxy.
func applyMihomoAppsMode(cfg map[string]any, opts BuildOptions) {
	apps := appsProcessNames(opts.AppsList)
	if len(apps) == 0 {
		return
	}
	existing, _ := cfg["rules"].([]any)

	switch opts.AppsMode {
	case store.AppsModeInclude:
		process := make([]string, 0, len(apps))
		for _, a := range apps {
			process = append(process, "PROCESS-NAME,"+a+",PROXY")
		}
		kept := make([]any, 0, len(existing)+len(process)+1)
		kept = append(kept, toAnySlice(process)...)
		ensureMihomoPrivateRules(&kept)
		for _, raw := range existing {
			line, ok := raw.(string)
			if !ok || strings.HasPrefix(line, "MATCH,") || strings.HasPrefix(line, "RULE-SET,") || isMihomoPrivateRule(line) {
				continue
			}
			if t := mihomoRuleTarget(line); t != "DIRECT" && t != "REJECT" {
				continue
			}
			kept = append(kept, raw)
		}
		kept = append(kept, "MATCH,DIRECT")
		cfg["rules"] = kept
	case store.AppsModeExclude:
		lines := make([]string, 0, len(apps))
		for _, a := range apps {
			lines = append(lines, "PROCESS-NAME,"+a+",DIRECT")
		}
		prependMihomoRules(cfg, lines)
	}
}

// isMihomoPrivateRule reports whether a rule line is one of the RFC1918 /
// loopback direct rules emitted by ensureMihomoPrivateRules.
func isMihomoPrivateRule(line string) bool {
	for _, cidr := range []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
		if strings.HasPrefix(line, "IP-CIDR,"+cidr+",") {
			return true
		}
	}
	return false
}

// applyMihomoGoogleCnDNS resolves the Google CN suffixes through the local
// rewrite server via nameserver-policy. The matching route lines are emitted
// through applyMihomoCustomRules (mihomoGoogleCnRouteLines).
func applyMihomoGoogleCnDNS(cfg map[string]any, opts BuildOptions) {
	addr := strings.TrimSpace(opts.GoogleCnDNSAddr)
	if !opts.GoogleCnRewrite || addr == "" || opts.appsInclude() {
		return
	}
	server := mihomoDNSFromAddr(addr)
	if server == "" {
		return
	}
	dns, ok := cfg["dns"].(map[string]any)
	if !ok {
		dns = map[string]any{}
		cfg["dns"] = dns
	}
	policy, _ := dns["nameserver-policy"].(map[string]any)
	if policy == nil {
		policy = map[string]any{}
		dns["nameserver-policy"] = policy
	}
	for _, s := range GoogleCnSuffixes {
		policy["+."+s] = server
	}
}

// mihomoDNSFromAddr normalises a DNS address for mihomo: a bare host[:port]
// becomes udp://host[:port]; schemed addresses pass through unchanged.
func mihomoDNSFromAddr(addr string) string {
	if strings.Contains(addr, "://") {
		return addr
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		if net.ParseIP(addr) == nil {
			return ""
		}
		addr = net.JoinHostPort(addr, "53")
	}
	return "udp://" + addr
}

// --- small helpers ---

func toAnySlice[V any](in []V) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}

func atoiOr0(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

// AppsModeSummary describes the effective per-app split for logs / UI.
func AppsModeSummary(opts BuildOptions) string {
	apps := appsProcessNames(opts.AppsList)
	switch {
	case len(apps) == 0:
		return "off"
	case opts.AppsMode == store.AppsModeInclude:
		return fmt.Sprintf("include(%d apps)", len(apps))
	case opts.AppsMode == store.AppsModeExclude:
		return fmt.Sprintf("exclude(%d apps)", len(apps))
	default:
		return "off"
	}
}
