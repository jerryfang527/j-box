package configgen

import (
	"encoding/json"
	"testing"

	"gopkg.in/yaml.v3"

	"jbox/clients/core/store"
	"jbox/internal/collector"
	"jbox/internal/engine"
	"jbox/internal/storage"
)

func testChain(front, landing string, enabled bool) store.ChainProxy {
	return store.ChainProxy{ID: f(front) + f(landing), Name: front + "->" + landing, FrontTag: front, LandingTag: landing, Enabled: enabled}
}

func f(s string) string { return s }

func TestValidateChainProxies(t *testing.T) {
	enabled := func(c ...store.ChainProxy) []store.ChainProxy { return c }
	if err := ValidateChainProxies(nil); err != nil {
		t.Fatalf("nil chains should validate: %v", err)
	}
	if err := ValidateChainProxies(enabled(testChain("", "b", true))); err == nil {
		t.Error("expected error for empty FrontTag")
	}
	if err := ValidateChainProxies(enabled(testChain("a", "", true))); err == nil {
		t.Error("expected error for empty LandingTag")
	}
	if err := ValidateChainProxies(enabled(testChain("a", "a", true))); err == nil {
		t.Error("expected error for self-loop FrontTag==LandingTag")
	}
	// Disabled entries must be ignored.
	if err := ValidateChainProxies(enabled(testChain("a", "a", false))); err != nil {
		t.Fatalf("disabled self-loop should be ignored: %v", err)
	}
	// Two-node cycle A→B→A.
	if err := ValidateChainProxies(enabled(testChain("a", "b", true), testChain("b", "a", true))); err == nil {
		t.Error("expected error for two-node cycle")
	}
	// A chain with a cycle plus a harmless parallel entry must still fail.
	if err := ValidateChainProxies(enabled(testChain("a", "b", true), testChain("b", "c", true), testChain("c", "a", true))); err == nil {
		t.Error("expected error for three-node cycle")
	}
	// Valid acyclic chain.
	if err := ValidateChainProxies(enabled(testChain("a", "b", true), testChain("b", "c", true))); err != nil {
		t.Fatalf("valid chain rejected: %v", err)
	}
}

func TestApplySingBoxChainDetour(t *testing.T) {
	// Landing outbound "land" should get detour "front".
	cfg := singBoxCfg(t, []map[string]any{
		{"type": "vless", "tag": "front"},
		{"type": "vless", "tag": "land"},
		{"type": "selector", "tag": "proxy"},
	})
	applySingBoxChainProxies(cfg, []store.ChainProxy{testChain("front", "land", true)})
	obs := cfg["outbounds"].([]any)
	land := obs[1].(map[string]any)
	if land["detour"] != "front" {
		t.Fatalf("expected land outbound detour=front, got %v", land["detour"])
	}
	if _, ok := obs[0].(map[string]any)["detour"]; ok {
		t.Error("front outbound must not receive a detour")
	}
}

func TestApplySingBoxSkipsBuiltinsAndMissing(t *testing.T) {
	// Landing on a `direct` outbound must be skipped; missing tags skipped.
	cfg := singBoxCfg(t, []map[string]any{
		{"type": "vless", "tag": "node1"},
		{"type": "direct", "tag": "direct"},
		{"type": "urltest", "tag": "auto"},
		{"type": "vless", "tag": "real-land"},
	})
	// 1) landing=direct (built-in, skipped)
	applySingBoxChainProxies(cfg, []store.ChainProxy{testChain("node1", "direct", true)})
	// 2) landing=auto (urltest, skipped)
	applySingBoxChainProxies(cfg, []store.ChainProxy{testChain("node1", "auto", true)})
	// 3) unknown front tag (skipped)
	applySingBoxChainProxies(cfg, []store.ChainProxy{testChain("no-such", "real-land", true)})
	// 4) unknown landing tag (skipped)
	applySingBoxChainProxies(cfg, []store.ChainProxy{testChain("node1", "no-such", true)})

	for _, ob := range cfg["outbounds"].([]any) {
		if m, ok := ob.(map[string]any); ok {
			if _, has := m["detour"]; has {
				t.Fatalf("no detour expected, got %v", m)
			}
		}
	}
	// A valid hop still applies when mixed with skipped ones.
	applySingBoxChainProxies(cfg, []store.ChainProxy{testChain("node1", "real-land", true)})
	land := cfg["outbounds"].([]any)[3].(map[string]any)
	if land["detour"] != "node1" {
		t.Fatalf("expected real-land detour=node1, got %v", land["detour"])
	}
}

func TestApplySingBoxChainCycleSkipped(t *testing.T) {
	cfg := singBoxCfg(t, []map[string]any{
		{"type": "vless", "tag": "a"},
		{"type": "vless", "tag": "b"},
	})
	applySingBoxChainProxies(cfg, []store.ChainProxy{testChain("a", "b", true), testChain("b", "a", true)})
	for _, ob := range cfg["outbounds"].([]any) {
		if m, ok := ob.(map[string]any); ok {
			if _, has := m["detour"]; has {
				t.Fatalf("cycle must not apply any detour, got %v", m)
			}
		}
	}
}

func TestApplyMihomoChainDialerProxy(t *testing.T) {
	cfg := mihomoCfg(t)
	applyMihomoChainProxies(cfg, []store.ChainProxy{testChain("front", "land", true)})
	proxies := cfg["proxies"].([]any)
	land := proxies[1].(map[string]any)
	if land["dialer-proxy"] != "front" {
		t.Fatalf("expected land dialer-proxy=front, got %v", land["dialer-proxy"])
	}
	// proxy-groups must never receive dialer-proxy.
	groups := cfg["proxy-groups"].([]any)
	for _, g := range groups {
		if m := g.(map[string]any); m["dialer-proxy"] != nil {
			t.Fatalf("proxy-group must not get dialer-proxy: %v", m)
		}
	}
}

func TestApplyMihomoChainMissingAndCycle(t *testing.T) {
	cfg := mihomoCfg(t)
	// Missing tags skipped.
	applyMihomoChainProxies(cfg, []store.ChainProxy{testChain("gone", "land", true), testChain("front", "gone", true)})
	for _, p := range cfg["proxies"].([]any) {
		if m := p.(map[string]any); m["dialer-proxy"] != nil {
			t.Fatalf("unexpected dialer-proxy: %v", m)
		}
	}
	// Cycle skipped entirely.
	cfg2 := mihomoCfg(t)
	applyMihomoChainProxies(cfg2, []store.ChainProxy{testChain("front", "land", true), testChain("land", "front", true)})
	for _, p := range cfg2["proxies"].([]any) {
		if m := p.(map[string]any); m["dialer-proxy"] != nil {
			t.Fatalf("cycle must not apply dialer-proxy: %v", m)
		}
	}
}

// --- e2e through BuildClientConfigWithReport ---

func chainTestBundle() *collector.ClientSyncBundle {
	return &collector.ClientSyncBundle{
		SchemaVersion: 1,
		Profile:       engine.DefaultProfile(),
		Subscriptions: []storage.Subscription{},
		Nodes: []storage.Node{
			{ID: "n1", Name: "front", Tag: "front", Protocol: "vless", Server: "1.1.1.1", Port: 443},
			{ID: "n2", Name: "land", Tag: "land", Protocol: "vless", Server: "2.2.2.2", Port: 443},
		},
		Groups: []storage.Group{},
	}
}

func TestE2ESingBoxDetourThroughBuild(t *testing.T) {
	res, err := BuildClientConfigWithReport(chainTestBundle(), BuildOptions{
		Kernel:       KernelSingBox,
		ProxyMode:    ModeTUN,
		IPv6:         false,
		ChainProxies: []store.ChainProxy{testChain("front", "land", true)},
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var cfg struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(res.Data, &cfg); err != nil {
		t.Fatalf("parse sing-box output: %v", err)
	}
	var land *map[string]any
	for i := range cfg.Outbounds {
		if cfg.Outbounds[i]["tag"] == "land" {
			land = &cfg.Outbounds[i]
		}
	}
	if land == nil {
		t.Fatal("land outbound not found")
	}
	if (*land)["detour"] != "front" {
		t.Fatalf("expected e2e sing-box land.detour=front, got %v", (*land)["detour"])
	}
}

func TestE2EMihomoDialerProxyThroughBuild(t *testing.T) {
	res, err := BuildClientConfigWithReport(chainTestBundle(), BuildOptions{
		Kernel:       KernelMihomo,
		ProxyMode:    ModeTUN,
		ChainProxies: []store.ChainProxy{testChain("front", "land", true)},
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal(res.Data, &cfg); err != nil {
		t.Fatalf("parse mihomo output: %v", err)
	}
	proxies := cfg["proxies"].([]any)
	landFound := false
	for _, raw := range proxies {
		p := raw.(map[string]any)
		if p["name"] == "land" {
			landFound = true
			if p["dialer-proxy"] != "front" {
				t.Fatalf("expected e2e mihomo land.dialer-proxy=front, got %v", p["dialer-proxy"])
			}
		}
	}
	if !landFound {
		t.Fatal("land proxy not found in mihomo output")
	}
}

// --- hand-built config helpers ---

func singBoxCfg(t *testing.T, outbounds []map[string]any) map[string]any {
	t.Helper()
	anyObs := make([]any, 0, len(outbounds))
	for _, ob := range outbounds {
		anyObs = append(anyObs, ob)
	}
	return map[string]any{"outbounds": anyObs}
}

func mihomoCfg(t *testing.T) map[string]any {
	t.Helper()
	return map[string]any{
		"proxies": []any{
			map[string]any{"name": "front", "type": "vless"},
			map[string]any{"name": "land", "type": "vless"},
		},
		"proxy-groups": []any{
			map[string]any{"name": "PROXY", "type": "select"},
		},
	}
}
