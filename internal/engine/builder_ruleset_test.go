package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"jbox/internal/storage"
)

func parseSingBox(t *testing.T, p Profile, nodes []storage.Node, groups []storage.Group) map[string]any {
	t.Helper()
	js, err := BuildSingBoxJSON(p, nodes, groups)
	if err != nil {
		t.Fatalf("BuildSingBoxJSON: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(js), &cfg); err != nil {
		t.Fatalf("invalid sing-box JSON: %v", err)
	}
	return cfg
}

func findRuleSet(t *testing.T, cfg map[string]any, tag string) map[string]any {
	t.Helper()
	route := cfg["route"].(map[string]any)
	rss, ok := route["rule_set"].([]any)
	if !ok {
		t.Fatalf("route.rule_set missing or wrong type: %#v", route["rule_set"])
	}
	for _, r := range rss {
		rm := r.(map[string]any)
		if rm["tag"] == tag {
			return rm
		}
	}
	return nil
}

func TestBuildSingBoxJSONRulesetLocalWhenCached(t *testing.T) {
	dir := t.TempDir()
	// Seed a non-empty cached binary rule-set for geosite-cn.
	if err := os.WriteFile(filepath.Join(dir, "geosite-cn.srs"), []byte("binary-ruleset-bytes"), 0o644); err != nil {
		t.Fatalf("seed srs: %v", err)
	}

	p := DefaultProfile()
	p.Rules.BypassCN = true
	p.Routing.Rules.BypassCN = true
	p.RulesetCacheDir = dir

	cfg := parseSingBox(t, p, nil, nil)
	rs := findRuleSet(t, cfg, "geosite-cn")
	if rs == nil {
		t.Fatalf("expected geosite-cn rule_set")
	}
	if rs["type"] != "local" {
		t.Fatalf("expected local rule_set when cache exists, got %#v", rs)
	}
	if rs["format"] != "binary" {
		t.Fatalf("expected format=binary, got %#v", rs["format"])
	}
	wantPath := filepath.Join(dir, "geosite-cn.srs")
	if rs["path"] != wantPath {
		t.Fatalf("path = %#v, want %q", rs["path"], wantPath)
	}
	if _, hasURL := rs["url"]; hasURL {
		t.Fatalf("local rule_set must not carry url: %#v", rs)
	}

	// geoip-cn has no cached file → must fall back to remote.
	rsIP := findRuleSet(t, cfg, "geoip-cn")
	if rsIP == nil {
		t.Fatalf("expected geoip-cn rule_set")
	}
	if rsIP["type"] != "remote" {
		t.Fatalf("expected remote fallback for uncached rule-set, got %#v", rsIP)
	}
	if u, _ := rsIP["url"].(string); u == "" {
		t.Fatalf("remote rule_set missing url: %#v", rsIP)
	}
}

func TestBuildSingBoxJSONRulesetRemoteWhenCacheEmpty(t *testing.T) {
	dir := t.TempDir()
	// Zero-byte file must NOT count as a valid cache entry.
	if err := os.WriteFile(filepath.Join(dir, "geosite-cn.srs"), nil, 0o644); err != nil {
		t.Fatalf("seed empty srs: %v", err)
	}

	p := DefaultProfile()
	p.Rules.BypassCN = true
	p.Routing.Rules.BypassCN = true
	p.RulesetCacheDir = dir

	cfg := parseSingBox(t, p, nil, nil)
	rs := findRuleSet(t, cfg, "geosite-cn")
	if rs == nil {
		t.Fatalf("expected geosite-cn rule_set")
	}
	if rs["type"] != "remote" {
		t.Fatalf("empty cached file must fall back to remote, got %#v", rs)
	}
	if rs["download_detour"] != "direct" {
		t.Fatalf("remote rule_set must download via direct, got %#v", rs)
	}
}

func TestBuildSingBoxJSONRulesetMissingCacheDirFallsBackRemote(t *testing.T) {
	p := DefaultProfile()
	p.Rules.BypassCN = true
	p.Routing.Rules.BypassCN = true
	p.RulesetCacheDir = filepath.Join(t.TempDir(), "does-not-exist")

	cfg := parseSingBox(t, p, nil, nil)
	rs := findRuleSet(t, cfg, "geosite-cn")
	if rs == nil || rs["type"] != "remote" {
		t.Fatalf("expected remote fallback when cache dir missing, got %#v", rs)
	}
}

func TestCollectDirectHosts(t *testing.T) {
	nodes := []storage.Node{
		{Tag: "a", Server: "Node1.Example.COM"},
		{Tag: "b", Server: "node1.example.com"}, // duplicate after lowercase
		{Tag: "c", Server: "203.0.113.5"},      // IPv4 → skipped
		{Tag: "d", Server: "2001:db8::1"},      // IPv6 → skipped
		{Tag: "e", Server: "[2001:db8::2]"},    // bracketed IPv6 → skipped
		{Tag: "f", Server: "  beta.example.net "},
		{Tag: "g", Server: ""},
	}
	got := CollectDirectHosts(nodes)
	want := []string{"beta.example.net", "node1.example.com"}
	if len(got) != len(want) {
		t.Fatalf("CollectDirectHosts = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("CollectDirectHosts = %v, want %v", got, want)
		}
	}
}

func TestBuildSingBoxJSONInjectsDirectDNSForNodeHosts(t *testing.T) {
	p := DefaultProfile()
	nodes := []storage.Node{
		{Tag: "n1", Protocol: "vless", Server: "edge.example.com", Port: 443, Extra: map[string]any{"uuid": "u", "tls": true}},
		{Tag: "n2", Protocol: "vless", Server: "198.51.100.7", Port: 443, Extra: map[string]any{"uuid": "u", "tls": true}},
	}
	cfg := parseSingBox(t, p, nodes, nil)
	dns := cfg["dns"].(map[string]any)
	rules, ok := dns["rules"].([]any)
	if !ok || len(rules) < 2 {
		t.Fatalf("expected dns rules with direct host rule, got %#v", dns["rules"])
	}
	first := rules[0].(map[string]any)
	if first["server"] != "direct-dns" {
		t.Fatalf("first dns rule server = %#v, want direct-dns", first["server"])
	}
	domains, ok := first["domain"].([]any)
	if !ok || len(domains) != 1 || domains[0] != "edge.example.com" {
		t.Fatalf("first dns rule domains = %#v, want [edge.example.com]", first["domain"])
	}
	// IP node server must not be injected.
	for _, d := range domains {
		if d == "198.51.100.7" {
			t.Fatalf("IP server should not be injected into direct-dns rule")
		}
	}
}
