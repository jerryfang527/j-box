package configgen

import (
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"jbox/internal/collector"
	"jbox/internal/engine"
)

// Routing actions reported by EvaluateRoute.
const (
	ActionProxy  = "proxy"
	ActionDirect = "direct"
	ActionBlock  = "block"
)

// RouteEvalResult is the outcome of simulating the client's routing table
// against one destination.
type RouteEvalResult struct {
	// Target is the normalised destination (domain or IP, lower case).
	Target string `json:"target"`
	// Action is "proxy", "direct" or "block"; empty when the target could
	// not be parsed.
	Action string `json:"action"`
	// MatchedRule names the rule that decided the outcome.
	MatchedRule string `json:"matchedRule"`
	// Detail explains the decision and flags anything that could not be
	// evaluated offline as an inference.
	Detail string `json:"detail"`
}

// EvaluateRoute simulates the rule table BuildClientConfig would generate for
// bundle/opts and reports how target (a domain or an IP, optionally with a
// scheme, path or port) is routed. Rules are evaluated in generation order:
//
//  1. client custom rules (opts.CustomRules), then rules synced from the
//     router (Profile.Routing.Custom)
//  2. private / loopback addresses -> direct
//  3. Google CN suffixes -> proxy (when GoogleCnRewrite is on)
//  4. AllTraffic -> proxy
//  5. policy rules carrying domains / CIDRs, in profile order
//  6. the profile's default outbound
//
// The per-app split is not evaluated because a bare target carries no
// process name; in "include" mode the remainder is reported instead (only
// AppsList uses the proxy, everything else goes direct). geosite / geoip
// rule-sets need the kernel's data files, so a target that reaches them is
// reported against the default outbound and flagged as an inference.
func EvaluateRoute(bundle *collector.ClientSyncBundle, opts BuildOptions, target string) RouteEvalResult {
	res := RouteEvalResult{Target: strings.TrimSpace(target)}
	host, isIP, ok := normalizeRouteTarget(target)
	if !ok {
		res.MatchedRule = "invalid-target"
		res.Detail = "无法识别的目标，请输入域名或 IP（可带 http:// 前缀、路径或端口）"
		return res
	}
	res.Target = host

	prof := engine.DefaultProfile()
	if bundle != nil {
		prof = bundle.Profile
	}
	include := opts.appsInclude()
	mainOut := "proxy"
	if opts.Kernel == KernelMihomo {
		mainOut = "PROXY"
	}

	// 1. Custom rules: local first, then those synced from the router.
	for i, r := range opts.CustomRules {
		if !customRuleMatches(r.Type, r.Value, host, isIP) {
			continue
		}
		action := customRuleOutboundSingBox(r.Action)
		if action == "" || (include && action == ActionProxy) {
			continue // unsupported action, or dropped by include mode
		}
		return res.finish(action, "自定义规则 "+r.Type+"="+r.Value,
			"命中第 "+strconv.Itoa(i+1)+" 条自定义规则，出站 "+action+"（sing-box: "+action+", mihomo: "+customRuleOutboundMihomo(r.Action)+"）")
	}
	for _, cm := range engine.ExtractCustomRuleMaps(prof.Routing.Custom) {
		if en, has := cm["enabled"].(bool); has && !en {
			continue
		}
		action, value, ok := customMapMatches(cm, host, isIP)
		if !ok || (include && action == ActionProxy) {
			continue
		}
		return res.finish(action, "路由器自定义规则 "+value, "命中路由器同步的自定义规则（"+value+"），出站 "+action)
	}

	// 2. Private / loopback destinations bypass the proxy.
	if bypassLAN(prof, opts) {
		if isIP && isPrivateIP(host) {
			return res.finish(ActionDirect, "ip_is_private", host+" 是局域网/回环地址，按局域网直连规则出站 direct（mihomo: IP-CIDR 私有网段 DIRECT）")
		}
		if !isIP && host == "localhost" {
			return res.finish(ActionDirect, "ip_is_private", "localhost 解析为回环地址，按局域网直连规则出站 direct")
		}
	}

	// 3. The Google CN rewrite routes its suffixes through the proxy ahead
	//    of the CN rules.
	if opts.GoogleCnRewrite && !include && !isIP {
		for _, s := range GoogleCnSuffixes {
			if matchDomainSuffix(host, s) {
				detail := "Google CN 重写规则把 " + s + " 指向" + mainOut + "，优先于「国内」规则"
				if addr := strings.TrimSpace(opts.GoogleCnDNSAddr); addr != "" {
					detail += "；该域名由本地改写 DNS " + addr + " 解析"
				}
				return res.finish(ActionProxy, "domain_suffix "+s+" (Google CN 重写)", detail)
			}
		}
	}

	// 4. Global proxy mode.
	if opts.AllTraffic && !include {
		return res.finish(ActionProxy, "route.final", "全局代理模式：除局域网和自定义直连规则外全部走"+mainOut)
	}

	// 5. Policy rules with offline-evaluable matchers.
	for _, pol := range prof.Routing.Policies {
		pm, ok := pol.(map[string]any)
		if !ok {
			continue
		}
		name, _ := pm["name"].(string)
		if name == "" {
			continue
		}
		if en, has := pm["enabled"].(bool); has && !en {
			continue
		}
		value, ok := policyMatches(pm, host, isIP)
		if !ok {
			continue
		}
		action := policyAction(pm, name, bundle)
		if include && action == ActionProxy {
			continue
		}
		return res.finish(action, "策略组 "+name+" "+value, "命中策略组「"+name+"」的 "+value+"，出站 "+action)
	}

	// 6. Default outbound.
	if include {
		return res.finish(ActionDirect, "route.final", "分应用「仅代理」模式：目标不属于 AppsList 内进程时一律直连（仅 AppsList 内进程走"+mainOut+"）")
	}
	action := ActionProxy
	if strings.EqualFold(prof.Rules.Final, "direct") || prof.Rules.Final == "直连" {
		action = ActionDirect
	}
	out := mainOut
	if action == ActionDirect {
		out = "direct"
	}
	return res.finish(action, "默认出站", "未命中可离线判断的规则，按默认出站 "+out+"（geosite/geoip 规则集由内核在线匹配，此结果为推断）")
}

func (r RouteEvalResult) finish(action, rule, detail string) RouteEvalResult {
	r.Action = action
	r.MatchedRule = rule
	r.Detail = detail
	return r
}

// normalizeRouteTarget reduces a user-typed destination to a bare lower-case
// host and reports whether it is an IP literal.
func normalizeRouteTarget(raw string) (host string, isIP bool, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, false
	}
	switch {
	case strings.Contains(s, "://"):
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" {
			return "", false, false
		}
		s = u.Hostname()
	case strings.HasPrefix(s, "["):
		end := strings.Index(s, "]")
		if end < 0 {
			return "", false, false
		}
		s = s[1:end]
	case strings.Contains(s, ":"):
		// Bare IPv6 literal (no scheme, no brackets).
	default:
		if i := strings.IndexAny(s, "/?#"); i >= 0 {
			s = s[:i]
		}
		if i := strings.LastIndex(s, ":"); i >= 0 {
			if _, err := strconv.Atoi(s[i+1:]); err == nil {
				s = s[:i]
			}
		}
	}
	s = strings.Trim(strings.ToLower(s), ".")
	if s == "" || strings.ContainsAny(s, " 	") {
		return "", false, false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return s, true, true
	}
	if strings.Contains(s, ":") {
		return "", false, false
	}
	return s, false, true
}

// customRuleMatches applies one store.CustomRule to the target. ip_cidr
// rules never match a domain because that would require resolving it.
func customRuleMatches(kind, value, host string, isIP bool) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "domain_suffix":
		return !isIP && matchDomainSuffix(host, value)
	case "domain":
		return !isIP && host == strings.Trim(strings.ToLower(strings.TrimSpace(value)), ".")
	case "domain_keyword":
		return !isIP && strings.Contains(host, strings.ToLower(strings.TrimSpace(value)))
	case "ip_cidr":
		return isIP && cidrContains(value, host)
	}
	return false
}

// domainMatcherKind maps a profile field name onto a matcher kind.
func domainMatcherKind(key string) (string, bool) {
	switch key {
	case "domain":
		return "domain", true
	case "domain_suffix", "domainSuffix":
		return "domain_suffix", true
	case "domain_keyword", "domainKeyword":
		return "domain_keyword", true
	}
	return "", false
}

// stringFieldOf reads a string or []string/[]any field from a profile map.
func stringFieldOf(m map[string]any, key string) []string {
	switch v := m[key].(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			return []string{v}
		}
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// customMapMatches evaluates one router-synced custom rule map and returns
// the action plus a human-readable matcher description.
func customMapMatches(cm map[string]any, host string, isIP bool) (action, value string, ok bool) {
	raw := strings.TrimSpace(strOfMap(cm, "outbound"))
	if raw == "" {
		raw = "proxy"
	}
	action = normalizeAction(raw)
	for _, key := range []string{"domain_suffix", "domainSuffix", "domain", "domain_keyword", "domainKeyword"} {
		kind, isDomain := domainMatcherKind(key)
		if !isDomain || isIP {
			continue
		}
		for _, v := range stringFieldOf(cm, key) {
			if domainMatches(kind, v, host) {
				return action, kind + "=" + v, true
			}
		}
	}
	if isIP {
		for _, v := range stringFieldOf(cm, "ip_cidr") {
			if cidrContains(v, host) {
				return action, "ip_cidr=" + v, true
			}
		}
	}
	return "", "", false
}

// policyMatches evaluates the offline-evaluable matchers of a policy:
// rulesets with well-known suffixes, domain, domain_suffix, domain_keyword
// and ip_cidr.
func policyMatches(pm map[string]any, host string, isIP bool) (string, bool) {
	if !isIP {
		for _, rs := range stringFieldOf(pm, "rulesets") {
			for _, sfx := range engine.RulesetDomainSuffixes(rs) {
				if matchDomainSuffix(host, sfx) {
					return "规则集 " + rs, true
				}
			}
		}
		for _, key := range []string{"domain", "domain_suffix", "domainSuffix", "domain_keyword", "domainKeyword"} {
			kind, _ := domainMatcherKind(key)
			for _, v := range stringFieldOf(pm, key) {
				if domainMatches(kind, v, host) {
					return kind + "=" + v, true
				}
			}
		}
		return "", false
	}
	for _, key := range []string{"ip_cidr", "ipCidr"} {
		for _, v := range stringFieldOf(pm, key) {
			if cidrContains(v, host) {
				return "ip_cidr=" + v, true
			}
		}
	}
	return "", false
}

func domainMatches(kind, value, host string) bool {
	v := strings.ToLower(strings.Trim(strings.TrimSpace(value), "."))
	if v == "" {
		return false
	}
	switch kind {
	case "domain":
		return host == v
	case "domain_keyword":
		return strings.Contains(host, v)
	default:
		return matchDomainSuffix(host, v)
	}
}

// policyAction reports where a policy selector sends traffic, following the
// engine's own resolution order: the user's selection (bundle, then
// profile), the policy's configured outbound, then the main proxy group.
// "国内" defaults to direct.
func policyAction(pm map[string]any, name string, bundle *collector.ClientSyncBundle) string {
	var profileSel string
	if bundle != nil {
		if sel := strings.TrimSpace(bundle.Selections[name]); sel != "" {
			return normalizeAction(sel)
		}
		profileSel = strings.TrimSpace(bundle.Profile.Selections[name])
	}
	if profileSel != "" {
		return normalizeAction(profileSel)
	}
	if out := strings.TrimSpace(strOfMap(pm, "outbound")); out != "" && !strings.EqualFold(out, name) {
		return normalizeAction(out)
	}
	if name == "国内" {
		return ActionDirect
	}
	return ActionProxy
}

// normalizeAction maps an outbound name onto proxy / direct / block. The
// engine routes unknown group names to the main proxy group, so does this.
func normalizeAction(out string) string {
	switch strings.ToLower(strings.TrimSpace(out)) {
	case "direct", "直连":
		return ActionDirect
	case "block", "reject", "拒绝":
		return ActionBlock
	default:
		return ActionProxy
	}
}

// bypassLAN mirrors the engine: LAN bypass is on when either profile flag is
// set or the client forces it.
func bypassLAN(prof engine.Profile, opts BuildOptions) bool {
	return opts.DirectBypass || prof.Rules.BypassLAN || prof.Routing.Rules.BypassLAN
}

// isPrivateIP covers RFC1918, loopback, link-local, unique-local and
// multicast ranges (what "ip_is_private" / "GEOIP,private" match).
func isPrivateIP(host string) bool {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast()
}

// cidrContains reports whether ip falls inside the CIDR (or equals the
// address when value is a bare IP).
func cidrContains(value, ip string) bool {
	value = strings.TrimSpace(value)
	target, err := netip.ParseAddr(ip)
	if value == "" || err != nil {
		return false
	}
	prefix, err := netip.ParsePrefix(value)
	if err != nil {
		addr, err := netip.ParseAddr(value)
		return err == nil && addr == target
	}
	if prefix.Addr().Is4() != target.Is4() {
		return false
	}
	return prefix.Contains(target)
}

// matchDomainSuffix matches a domain against itself and its subdomains.
func matchDomainSuffix(host, suffix string) bool {
	suffix = strings.ToLower(strings.Trim(suffix, "."))
	return suffix != "" && (host == suffix || strings.HasSuffix(host, "."+suffix))
}

func strOfMap(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}
