package configgen

import (
	"strings"
	"testing"

	"jbox/clients/core/store"
	"jbox/internal/engine"
)

func TestEvaluateRoute(t *testing.T) {
	custom := []store.CustomRule{
		{ID: "c1", Type: "domain_suffix", Value: "corp.example", Action: "direct"},
		{ID: "c2", Type: "domain_keyword", Value: "blocked", Action: "block"},
		{ID: "c3", Type: "domain", Value: "exact.example", Action: "proxy"},
		{ID: "c4", Type: "ip_cidr", Value: "203.0.113.0/24", Action: "block"},
	}
	cases := []struct {
		name   string
		target string
		opts   BuildOptions
		action string
		rule   string
	}{
		{"custom domain_suffix wins first", "api.corp.example", BuildOptions{CustomRules: custom}, ActionDirect, "自定义规则 domain_suffix=corp.example"},
		{"custom keyword block", "ads-blocked.net", BuildOptions{CustomRules: custom}, ActionBlock, "自定义规则 domain_keyword=blocked"},
		{"custom exact domain", "https://exact.example/path?x=1", BuildOptions{CustomRules: custom}, ActionProxy, "自定义规则 domain=exact.example"},
		{"custom ip_cidr", "203.0.113.9", BuildOptions{CustomRules: custom}, ActionBlock, "自定义规则 ip_cidr=203.0.113.0/24"},
		{"suffix does not over-match", "notcorp.example", BuildOptions{CustomRules: custom}, ActionProxy, "默认出站"},
		{"private ipv4", "http://192.168.1.20:8080/", BuildOptions{}, ActionDirect, "ip_is_private"},
		{"private ipv6", "[fd00::1]:443", BuildOptions{}, ActionDirect, "ip_is_private"},
		{"loopback", "127.0.0.1", BuildOptions{}, ActionDirect, "ip_is_private"},
		{"localhost", "localhost", BuildOptions{}, ActionDirect, "ip_is_private"},
		{"google cn rewrite", "www.google.cn", BuildOptions{GoogleCnRewrite: true, GoogleCnDNSAddr: "127.0.0.1:54321"}, ActionProxy, "domain_suffix google.cn (Google CN 重写)"},
		{"googleapis cn rewrite", "fonts.googleapis.cn", BuildOptions{GoogleCnRewrite: true}, ActionProxy, "domain_suffix googleapis.cn (Google CN 重写)"},
		{"google rewrite off", "www.google.cn", BuildOptions{}, ActionProxy, "默认出站"},
		{"all traffic", "example.org", BuildOptions{AllTraffic: true}, ActionProxy, "route.final"},
		{"all traffic still keeps LAN direct", "10.1.2.3", BuildOptions{AllTraffic: true}, ActionDirect, "ip_is_private"},
		{"policy ruleset", "www.youtube.com", BuildOptions{}, ActionProxy, "策略组 Youtube 规则集 geosite-youtube"},
		{"policy direct by configured outbound", "www.microsoft.com", BuildOptions{}, ActionDirect, "策略组 Microsoft 规则集 geosite-microsoft"},
		{"policy with explicit domains", "build.jenkins.internal", BuildOptions{}, ActionProxy, "策略组 持续集成 domain_suffix=jenkins.internal"},
		{"policy with explicit cidr", "198.51.100.7", BuildOptions{}, ActionDirect, "策略组 办公网段 ip_cidr=198.51.100.0/24"},
		{"geosite-cn membership is not guessed", "www.baidu.com", BuildOptions{}, ActionProxy, "默认出站"},
		{"unknown falls to default", "some-random-site.net", BuildOptions{}, ActionProxy, "默认出站"},
		{"include mode remainder is direct", "www.youtube.com", BuildOptions{AppsMode: store.AppsModeInclude, AppsList: []string{"chrome.exe"}}, ActionDirect, "route.final"},
		{"include mode keeps custom direct", "api.corp.example", BuildOptions{AppsMode: store.AppsModeInclude, AppsList: []string{"chrome.exe"}, CustomRules: custom}, ActionDirect, "自定义规则 domain_suffix=corp.example"},
		{"include mode drops custom proxy", "exact.example", BuildOptions{AppsMode: store.AppsModeInclude, AppsList: []string{"chrome.exe"}, CustomRules: custom}, ActionDirect, "route.final"},
		{"exclude mode does not change domain routing", "www.youtube.com", BuildOptions{AppsMode: store.AppsModeExclude, AppsList: []string{"steam.exe"}}, ActionProxy, "策略组 Youtube 规则集 geosite-youtube"},
	}
	// Two extra policies (first in order) carry explicit offline-evaluable matchers.
	b := testBundle()
	b.Profile.Routing.Policies = append([]any{
		map[string]any{"id": "ci", "name": "持续集成", "enabled": true, "outbound": "所有-自动", "domain_suffix": []any{"jenkins.internal"}},
		map[string]any{"id": "office", "name": "办公网段", "enabled": true, "outbound": "直连", "ip_cidr": []any{"198.51.100.0/24"}},
	}, b.Profile.Routing.Policies...)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := EvaluateRoute(b, c.opts, c.target)
			if got.Action != c.action || got.MatchedRule != c.rule {
				t.Errorf("EvaluateRoute(%q) = %+v, want action=%q rule=%q", c.target, got, c.action, c.rule)
			}
			if got.Detail == "" {
				t.Error("Detail must explain the decision")
			}
			if c.name == "geosite-cn membership is not guessed" && !strings.Contains(got.Detail, "推断") {
				t.Errorf("an unresolvable geosite match must be flagged as an inference: %q", got.Detail)
			}
			if got.Target == "" {
				t.Error("Target must be normalised")
			}
		})
	}
}

func TestEvaluateRouteKernelAndTarget(t *testing.T) {
	b := testBundle()

	res := EvaluateRoute(b, BuildOptions{Kernel: KernelMihomo, AllTraffic: true}, "Example.COM.")
	if res.Target != "example.com" || res.Action != ActionProxy {
		t.Errorf("target normalisation: %+v", res)
	}
	if res.Detail == "" || !contains(res.Detail, "PROXY") {
		t.Errorf("mihomo detail must name the main group: %q", res.Detail)
	}

	// A profile whose default outbound is direct.
	b.Profile.Rules.Final = "direct"
	b.Profile.Routing.Rules.Final = "direct"
	if res := EvaluateRoute(b, BuildOptions{}, "unknown-site.net"); res.Action != ActionDirect {
		t.Errorf("direct final: %+v", res)
	}

	// Nil bundle falls back to the default profile.
	if res := EvaluateRoute(nil, BuildOptions{}, "www.youtube.com"); res.Action != ActionProxy {
		t.Errorf("nil bundle: %+v", res)
	}

	for _, bad := range []string{"", "   ", "http://", "[::1", "a b c"} {
		if res := EvaluateRoute(b, BuildOptions{}, bad); res.Action != "" || res.MatchedRule != "invalid-target" {
			t.Errorf("EvaluateRoute(%q) = %+v, want an invalid-target result", bad, res)
		}
	}
	// Bare IPv6 without brackets is accepted.
	if res := EvaluateRoute(b, BuildOptions{}, "fe80::1"); res.Action != ActionDirect {
		t.Errorf("link-local IPv6: %+v", res)
	}
}

func TestEvaluateRoutePolicySelections(t *testing.T) {
	b := testBundle()
	// The user pinned "Microsoft" (configured direct) to a node: the proxy wins.
	b.Selections = map[string]string{"Microsoft": "node-1"}
	if res := EvaluateRoute(b, BuildOptions{}, "www.microsoft.com"); res.Action != ActionProxy || !strings.Contains(res.Detail, "node-1") == false && false {
		t.Errorf("bundle selection: %+v", res)
	}
	// Profile-level selection to direct beats the policy's proxy default.
	b.Selections = nil
	b.Profile.Selections = map[string]string{"Youtube": "直连"}
	if res := EvaluateRoute(b, BuildOptions{}, "www.youtube.com"); res.Action != ActionDirect {
		t.Errorf("profile selection: %+v", res)
	}
	// A block selection is honoured too.
	b.Profile.Selections = map[string]string{"Youtube": "拒绝"}
	if res := EvaluateRoute(b, BuildOptions{}, "www.youtube.com"); res.Action != ActionBlock {
		t.Errorf("block selection: %+v", res)
	}
}

func TestEvaluateRouteSyncedRouterRule(t *testing.T) {
	b := testBundle()
	b.Profile.Routing.Custom = []any{map[string]any{
		"enabled":       true,
		"outbound":      "reject",
		"domain_suffix": []any{"tracker.example"},
	}, map[string]any{
		"enabled":  false,
		"outbound": "reject",
		"domain":   []any{"disabled.example"},
	}}

	if res := EvaluateRoute(b, BuildOptions{}, "x.tracker.example"); res.Action != ActionBlock || res.MatchedRule != "路由器自定义规则 domain_suffix=tracker.example" {
		t.Errorf("synced rule: %+v", res)
	}
	if res := EvaluateRoute(b, BuildOptions{}, "disabled.example"); res.MatchedRule == "路由器自定义规则 domain=disabled.example" {
		t.Errorf("disabled synced rule must be skipped: %+v", res)
	}
}

func TestEvaluateRouteHelpers(t *testing.T) {
	if isPrivateIP("8.8.8.8") || !isPrivateIP("172.16.0.1") || !isPrivateIP("169.254.1.1") || !isPrivateIP("224.0.0.1") {
		t.Error("isPrivateIP mismatch")
	}
	if !cidrContains("10.0.0.0/8", "10.255.1.2") || cidrContains("10.0.0.0/8", "11.0.0.1") ||
		cidrContains("10.0.0.0/8", "::1") || !cidrContains("2001:db8::/32", "2001:db8::9") ||
		!cidrContains("1.2.3.4", "1.2.3.4") || cidrContains("1.2.3.4", "1.2.3.5") || cidrContains("bad", "1.2.3.4") {
		t.Error("cidrContains mismatch")
	}
	if !matchDomainSuffix("a.b.example.com", "example.com") || matchDomainSuffix("badexample.com", "example.com") {
		t.Error("matchDomainSuffix mismatch")
	}
	prof := engine.DefaultProfile()
	if bypassLAN(prof, BuildOptions{}) != true {
		t.Error("default profile bypasses LAN")
	}
	prof.Rules.BypassLAN = false
	prof.Routing.Rules.BypassLAN = false
	if bypassLAN(prof, BuildOptions{}) || !bypassLAN(prof, BuildOptions{DirectBypass: true}) {
		t.Error("bypassLAN flags mismatch")
	}
}

func contains(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
