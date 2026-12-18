package configgen

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"jbox/clients/core/store"
)

type sbRule map[string]any

func decodeSingBoxRules(t *testing.T, content string) (map[string]any, []map[string]any, string) {
	t.Helper()
	var cfg map[string]any
	if err := json.Unmarshal([]byte(content), &cfg); err != nil {
		t.Fatalf("sing-box config is not valid JSON: %v", err)
	}
	route, ok := cfg["route"].(map[string]any)
	if !ok {
		t.Fatal("config has no route section")
	}
	raw, _ := route["rules"].([]any)
	rules := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			t.Fatalf("route rule is not an object: %v", r)
		}
		rules = append(rules, m)
	}
	final, _ := route["final"].(string)
	return cfg, rules, final
}

func decodeMihomoRules(t *testing.T, content string) (map[string]any, []string) {
	t.Helper()
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(content), &cfg); err != nil {
		t.Fatalf("mihomo config is not valid YAML: %v", err)
	}
	raw, _ := cfg["rules"].([]any)
	rules := make([]string, 0, len(raw))
	for _, r := range raw {
		s, ok := r.(string)
		if !ok {
			t.Fatalf("mihomo rule is not a string: %v", r)
		}
		rules = append(rules, s)
	}
	return cfg, rules
}

// ruleDomainSuffixes returns a rule's domain_suffix matcher regardless of
// whether it was just built in memory ([]string) or JSON round-tripped ([]any).
func ruleDomainSuffixes(r map[string]any) []string {
	switch v := r["domain_suffix"].(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func ruleHasProcess(r map[string]any) bool {
	_, ok := r["process_name"]
	return ok
}

func findProcessRule(rules []map[string]any) (int, map[string]any) {
	for i, r := range rules {
		if ruleHasProcess(r) {
			return i, r
		}
	}
	return -1, nil
}

func indexOfRule(rules []map[string]any, key string) int {
	for i, r := range rules {
		if _, ok := r[key]; ok {
			return i
		}
	}
	return -1
}

func buildForTest(t *testing.T, opts BuildOptions) string {
	t.Helper()
	b := testBundle()
	_, content, err := BuildClientConfig(b, opts)
	if err != nil {
		t.Fatalf("BuildClientConfig(%s): %v", opts.Kernel, err)
	}
	return content
}

func TestAppsModeIncludeSingBox(t *testing.T) {
	custom := []store.CustomRule{
		{ID: "c1", Type: "domain_suffix", Value: "blocked.test", Action: "block"},
		{ID: "c2", Type: "domain_suffix", Value: "pinned.test", Action: "proxy"},
		{ID: "c3", Type: "ip_cidr", Value: "10.9.0.0/16", Action: "direct"},
	}
	_, rules, final := decodeSingBoxRules(t, buildForTest(t, BuildOptions{
		Kernel: KernelSingBox, AppsMode: store.AppsModeInclude,
		AppsList:    []string{" chrome.exe ", "chrome.exe", "firefox.exe", "bad,name"},
		CustomRules: custom,
	}))

	if final != "direct" {
		t.Fatalf("route.final = %q, want direct", final)
	}
	idx, proc := findProcessRule(rules)
	if idx < 0 {
		t.Fatal("process_name rule missing")
	}
	names, _ := proc["process_name"].([]any)
	if len(names) != 2 || names[0] != "chrome.exe" || names[1] != "firefox.exe" {
		t.Errorf("process_name = %v (want trimmed, de-duplicated, comma-free)", names)
	}
	if proc["outbound"] != "proxy" {
		t.Errorf("process rule outbound = %v", proc["outbound"])
	}

	// Protocol actions stay first; LAN bypass stays ahead of the process rule.
	if rules[0]["action"] == nil {
		t.Errorf("sniff action rule must stay first: %v", rules[0])
	}
	if priv := indexOfRule(rules, "ip_is_private"); priv < 0 || priv > idx {
		t.Errorf("ip_is_private index = %d, process rule index = %d", priv, idx)
	}

	// Only direct / block rules remain besides the process rule.
	for i, r := range rules {
		if ruleHasProcess(r) || r["action"] != nil {
			continue
		}
		if out, _ := r["outbound"].(string); out != "direct" && out != "block" {
			t.Errorf("rule %d still routes to %q: %v", i, out, r)
		}
	}
	// Custom block rule kept, custom proxy rule dropped by include mode.
	if i := indexOfRule(rules, "domain_suffix"); i < 0 {
		t.Fatal("custom domain rules missing")
	}
	found := map[string]bool{}
	for _, r := range rules {
		out, _ := r["outbound"].(string)
		for _, d := range ruleDomainSuffixes(r) {
			found[d+"="+out] = true
		}
	}
	if !found["blocked.test=block"] || found["pinned.test=proxy"] {
		t.Errorf("custom rules = %v", found)
	}
}

func TestAppsModeExcludeSingBox(t *testing.T) {
	_, rules, final := decodeSingBoxRules(t, buildForTest(t, BuildOptions{
		Kernel: KernelSingBox, AppsMode: store.AppsModeExclude, AppsList: []string{"steam.exe"},
	}))
	idx, proc := findProcessRule(rules)
	if idx < 0 {
		t.Fatal("process_name rule missing")
	}
	if proc["outbound"] != "direct" {
		t.Errorf("exclude rule outbound = %v", proc["outbound"])
	}
	// It must sit right behind the leading action rules, ahead of every
	// custom / CN rule.
	if idx != 2 || rules[0]["action"] == nil || rules[1]["action"] == nil || rules[idx+1]["action"] != nil {
		t.Errorf("exclude rule index = %d, rules = %v", idx, rules)
	}
	if final == "" || final == "direct" {
		t.Errorf("exclude mode must keep the default outbound, final = %q", final)
	}
	if i := indexOfRule(rules, "rule_set"); i < 0 {
		t.Error("CN-split rule-sets must be preserved in exclude mode")
	}
}

func TestAppsModeIncludeMihomo(t *testing.T) {
	cfg, rules := decodeMihomoRules(t, buildForTest(t, BuildOptions{
		Kernel: KernelMihomo, AppsMode: store.AppsModeInclude, AppsList: []string{"chrome.exe", "slack.exe"},
		CustomRules: []store.CustomRule{
			{ID: "c1", Type: "domain_suffix", Value: "blocked.test", Action: "block"},
			{ID: "c2", Type: "domain_suffix", Value: "pinned.test", Action: "proxy"},
		},
	}))
	_ = cfg

	var process, private, custom int
	for i, l := range rules {
		switch {
		case strings.HasPrefix(l, "PROCESS-NAME,"):
			if process == 0 {
				process = i + 1
			}
			if !strings.HasSuffix(l, ",PROXY") {
				t.Errorf("process rule %q must target PROXY", l)
			}
		case strings.HasPrefix(l, "IP-CIDR,192.168.0.0/16,"):
			private = i
		case strings.HasPrefix(l, "DOMAIN-SUFFIX,blocked.test,REJECT"):
			custom = i
		}
	}
	if process == 0 || private < 0 || private+1 >= process {
		t.Fatalf("LAN bypass must precede PROCESS-NAME: rules=%v", rules)
	}
	if rules[len(rules)-1] != "MATCH,DIRECT" {
		t.Errorf("fallback = %q, want MATCH,DIRECT", rules[len(rules)-1])
	}
	if custom == 0 {
		t.Error("custom REJECT rule must be kept")
	}
	for _, l := range rules {
		if strings.Contains(l, "pinned.test") || l == "MATCH,PROXY" || strings.Contains(l, ",PROXY") && !strings.HasPrefix(l, "PROCESS-NAME,") {
			t.Errorf("rule %q must not reach the proxy in include mode", l)
		}
	}
}

func TestAppsModeExcludeMihomo(t *testing.T) {
	_, rules := decodeMihomoRules(t, buildForTest(t, BuildOptions{
		Kernel: KernelMihomo, AppsMode: store.AppsModeExclude, AppsList: []string{"steam.exe", "epicgames.exe"},
	}))
	if len(rules) < 2 || rules[0] != "PROCESS-NAME,steam.exe,DIRECT" || rules[1] != "PROCESS-NAME,epicgames.exe,DIRECT" {
		t.Fatalf("PROCESS-NAME rules must be fronted: %v", rules[:min(2, len(rules))])
	}
	if !strings.HasPrefix(rules[len(rules)-1], "MATCH,") || strings.HasSuffix(rules[len(rules)-1], "DIRECT") {
		t.Errorf("fallback must keep the default outbound: %q", rules[len(rules)-1])
	}
}

func TestAppsModeAllIsNoOp(t *testing.T) {
	for _, kernel := range []string{KernelSingBox, KernelMihomo} {
		base := buildForTest(t, BuildOptions{Kernel: kernel})
		same := buildForTest(t, BuildOptions{Kernel: kernel, AppsMode: store.AppsModeAll, AppsList: []string{"chrome.exe"}})
		empty := buildForTest(t, BuildOptions{Kernel: kernel, AppsMode: store.AppsModeInclude})
		if base != same || base != empty {
			t.Errorf("%s: apps mode without an effective list must not change the config", kernel)
		}
	}
}

func TestGoogleCnRewrite(t *testing.T) {
	opts := BuildOptions{Kernel: KernelSingBox, GoogleCnRewrite: true, GoogleCnDNSAddr: "127.0.0.1:54321",
		CustomRules: []store.CustomRule{{ID: "c1", Type: "domain_suffix", Value: "example.com", Action: "direct"}}}
	cfg, rules, _ := decodeSingBoxRules(t, buildForTest(t, opts))

	// Route rule: after the custom rule, ahead of the CN rule-sets.
	customIdx, googleIdx := -1, -1
	for i, r := range rules {
		ds := ruleDomainSuffixes(r)
		if len(ds) == 3 && ds[0] == "google.cn" {
			googleIdx = i
		}
		if len(ds) == 1 && ds[0] == "example.com" {
			customIdx = i
		}
	}
	if googleIdx < 0 || customIdx < 0 || googleIdx < customIdx {
		t.Fatalf("google rule must follow the custom rule: google=%d custom=%d", googleIdx, customIdx)
	}
	if rs := indexOfRule(rules, "rule_set"); rs < googleIdx {
		t.Errorf("google rule must precede the CN rule-sets: %d vs %d", rs, googleIdx)
	}
	if out, _ := rules[googleIdx]["outbound"].(string); out != "proxy" {
		t.Errorf("google rule outbound = %q", out)
	}

	// DNS: a loopback rewrite server and a first-position rule for the
	// three suffixes.
	dns, _ := cfg["dns"].(map[string]any)
	servers, _ := dns["servers"].([]any)
	var rewrite map[string]any
	for _, raw := range servers {
		if s, ok := raw.(map[string]any); ok && s["tag"] == "google-cn-rewrite" {
			rewrite = s
		}
	}
	if rewrite == nil || rewrite["type"] != "udp" || rewrite["server"] != "127.0.0.1" || rewrite["server_port"] != float64(54321) {
		t.Fatalf("rewrite DNS server = %v", rewrite)
	}
	dnsRules, _ := dns["rules"].([]any)
	if len(dnsRules) == 0 {
		t.Fatal("dns rules missing")
	}
	first, _ := dnsRules[0].(map[string]any)
	if first["server"] != "google-cn-rewrite" {
		t.Errorf("first DNS rule = %v", first)
	}
	sfx, _ := first["domain_suffix"].([]any)
	if len(sfx) != 3 {
		t.Errorf("DNS rule suffixes = %v", sfx)
	}

	// Without an address only the route rule is guaranteed.
	cfg, rules, _ = decodeSingBoxRules(t, buildForTest(t, BuildOptions{Kernel: KernelSingBox, GoogleCnRewrite: true}))
	if indexOfRule(rules, "domain_suffix") < 0 {
		t.Error("route rule missing when GoogleCnDNSAddr is empty")
	}
	if d, _ := cfg["dns"].(map[string]any); d["servers"] != nil {
		for _, raw := range d["servers"].([]any) {
			if s, ok := raw.(map[string]any); ok && s["tag"] == "google-cn-rewrite" {
				t.Error("no DNS server must be added without an address")
			}
		}
	}

	// Mihomo: DOMAIN-SUFFIX lines after the custom rule, plus nameserver-policy.
	mcfg, mrules := decodeMihomoRules(t, buildForTest(t, BuildOptions{
		Kernel: KernelMihomo, GoogleCnRewrite: true, GoogleCnDNSAddr: "127.0.0.1:54321",
		CustomRules: []store.CustomRule{{ID: "c1", Type: "domain_suffix", Value: "example.com", Action: "direct"}},
	}))
	customIdx = -1
	for i, l := range mrules {
		if l == "DOMAIN-SUFFIX,example.com,DIRECT" {
			customIdx = i
		}
	}
	want := []string{"DOMAIN-SUFFIX,google.cn,PROXY", "DOMAIN-SUFFIX,googleapis.cn,PROXY", "DOMAIN-SUFFIX,g.cn,PROXY"}
	if customIdx < 0 || len(mrules) < customIdx+4 {
		t.Fatalf("google lines missing: %v", mrules)
	}
	if strings.Join(mrules[customIdx+1:customIdx+4], "|") != strings.Join(want, "|") {
		t.Errorf("google lines = %v", mrules[customIdx+1:customIdx+4])
	}
	policy, _ := mcfg["dns"].(map[string]any)["nameserver-policy"].(map[string]any)
	if policy["+.google.cn"] != "udp://127.0.0.1:54321" || len(policy) != 3 {
		t.Errorf("nameserver-policy = %v", policy)
	}

	// Switched off: nothing is injected.
	_, rules, _ = decodeSingBoxRules(t, buildForTest(t, BuildOptions{Kernel: KernelSingBox}))
	for _, r := range rules {
		if ds := ruleDomainSuffixes(r); len(ds) > 0 && ds[0] == "google.cn" {
			t.Error("google rule must not be injected when the feature is off")
		}
	}
}

func TestGoogleCnRewriteSkippedInIncludeMode(t *testing.T) {
	_, rules, _ := decodeSingBoxRules(t, buildForTest(t, BuildOptions{
		Kernel: KernelSingBox, GoogleCnRewrite: true, GoogleCnDNSAddr: "127.0.0.1:54321",
		AppsMode: store.AppsModeInclude, AppsList: []string{"chrome.exe"},
	}))
	for _, r := range rules {
		if ruleHasProcess(r) || r["action"] != nil {
			continue
		}
		if out, _ := r["outbound"].(string); out == "proxy" {
			t.Errorf("include mode must not leak a proxy rule: %v", r)
		}
	}
	_, mrules := decodeMihomoRules(t, buildForTest(t, BuildOptions{
		Kernel: KernelMihomo, GoogleCnRewrite: true,
		AppsMode: store.AppsModeInclude, AppsList: []string{"chrome.exe"},
	}))
	for _, l := range mrules {
		if strings.HasPrefix(l, "DOMAIN-SUFFIX,google") {
			t.Errorf("include mode must not inject %q", l)
		}
	}
}

func TestAppsModeWithAllTraffic(t *testing.T) {
	// Include mode wins over global proxy: unlisted traffic stays direct.
	_, rules, final := decodeSingBoxRules(t, buildForTest(t, BuildOptions{
		Kernel: KernelSingBox, AllTraffic: true,
		AppsMode: store.AppsModeInclude, AppsList: []string{"chrome.exe"},
	}))
	if final != "direct" {
		t.Errorf("final = %q", final)
	}
	if idx, _ := findProcessRule(rules); idx < 0 {
		t.Error("process rule missing")
	}
	// Exclude mode keeps global proxy for everything else.
	_, rules, final = decodeSingBoxRules(t, buildForTest(t, BuildOptions{
		Kernel: KernelSingBox, AllTraffic: true,
		AppsMode: store.AppsModeExclude, AppsList: []string{"steam.exe"},
	}))
	if final == "direct" {
		t.Errorf("final = %q, want the proxy", final)
	}
	if idx, proc := findProcessRule(rules); idx < 0 || proc["outbound"] != "direct" {
		t.Errorf("exclude rule missing: %v", rules)
	}
	_, mrules := decodeMihomoRules(t, buildForTest(t, BuildOptions{
		Kernel: KernelMihomo, AllTraffic: true,
		AppsMode: store.AppsModeExclude, AppsList: []string{"steam.exe"},
	}))
	if mrules[len(mrules)-1] != "MATCH,PROXY" || !strings.HasPrefix(mrules[0], "PROCESS-NAME,steam.exe,DIRECT") {
		t.Errorf("mihomo exclude + all-traffic rules = %v", mrules)
	}
}

func TestAppsModeStandaloneBundle(t *testing.T) {
	// A bundle without groups (airport import) carries only the built-in
	// proxy / auto selectors; the process rule must target the main group.
	simple := testBundle()
	simple.Groups = nil
	simple.Selections = nil
	for _, kernel := range []string{KernelSingBox, KernelMihomo} {
		_, content, err := BuildClientConfig(simple, BuildOptions{Kernel: kernel, AppsMode: store.AppsModeInclude, AppsList: []string{"chrome.exe"}})
		if err != nil {
			t.Fatalf("%s: %v", kernel, err)
		}
		if !strings.Contains(content, "chrome.exe") {
			t.Errorf("%s: process rule missing", kernel)
		}
	}
}

func TestAppsProcessNames(t *testing.T) {
	got := appsProcessNames([]string{" a.exe ", "", "a.exe", "x,y.exe", "b.app"})
	if strings.Join(got, "|") != "a.exe|b.app" {
		t.Errorf("appsProcessNames = %v", got)
	}
	if AppsModeSummary(BuildOptions{AppsMode: store.AppsModeInclude, AppsList: []string{"a"}}) != "include(1 apps)" ||
		AppsModeSummary(BuildOptions{AppsMode: store.AppsModeExclude, AppsList: []string{"a", "b"}}) != "exclude(2 apps)" ||
		AppsModeSummary(BuildOptions{}) != "off" {
		t.Error("AppsModeSummary mismatch")
	}
}
