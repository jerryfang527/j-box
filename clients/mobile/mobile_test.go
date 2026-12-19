package jboxmobile

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"gopkg.in/yaml.v3"

	"jbox/clients/core/syncclient"
	"jbox/internal/collector"
)

func TestMobileCoreOfflineImportAndDualKernelBuild(t *testing.T) {
	dataDir := t.TempDir()
	rulesetDir := t.TempDir()
	workDir := filepath.Join(dataDir, "runtime")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Seed stale kernel selector caches to verify ImportOfflineBackup clears them.
	staleSB := filepath.Join(workDir, "sing-box-cache.db")
	staleMH := filepath.Join(workDir, "cache.db")
	_ = os.WriteFile(staleSB, []byte("stale"), 0o600)
	_ = os.WriteFile(staleMH, []byte("stale"), 0o600)

	// Create a dummy offline ruleset to verify local ruleset rewriting.
	if err := os.WriteFile(filepath.Join(rulesetDir, "geosite-cn.srs"), []byte("srs"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rulesetDir, "geosite-cn.mrs"), []byte("mrs"), 0o644); err != nil {
		t.Fatal(err)
	}

	core, err := NewCore(dataDir, rulesetDir)
	if err != nil {
		t.Fatalf("NewCore: %v", err)
	}

	backupJSON := `{
		"format": "jbox-backup",
		"version": 1,
		"routerName": "HomeRouter",
		"nodes": [
			{
				"id": "n1",
				"tag": "HK-01",
				"name": "HK-01",
				"protocol": "vless",
				"server": "hk.example.com",
				"port": 443,
				"uuid": "11111111-1111-1111-1111-111111111111",
				"tls": true,
				"sni": "hk.example.com"
			},
			{
				"id": "n2",
				"tag": "US-01",
				"name": "US-01",
				"protocol": "vless",
				"server": "us.example.com",
				"port": 443,
				"uuid": "22222222-2222-2222-2222-222222222222",
				"tls": true,
				"sni": "us.example.com"
			}
		],
		"groups": [
			{"id": "g1", "name": "香港组", "type": "select", "enabled": true, "nodes": ["HK-01", "US-01"]},
			{"id": "g2", "name": "美国组", "type": "select", "enabled": true, "nodes": ["HK-01", "US-01"]}
		],
		"selections": {
			"Youtube": "美国组",
			"AI": "香港组",
			"美国组": "US-01"
		},
		"profile": {
			"routing": {
				"policies": [
					{"name": "Youtube", "enabled": true, "outbound": "所有-自动", "rulesets": ["geosite-youtube"]},
					{"name": "AI", "enabled": true, "outbound": "所有-自动", "rulesets": ["geosite-openai"]}
				]
			}
		}
	}`

	summaryStr, err := core.ImportOfflineBackup(backupJSON, "测试备份")
	if err != nil {
		t.Fatalf("ImportOfflineBackup: %v", err)
	}
	if _, err := os.Stat(staleSB); !os.IsNotExist(err) {
		t.Errorf("expected stale sing-box-cache.db to be cleared on import")
	}
	if _, err := os.Stat(staleMH); !os.IsNotExist(err) {
		t.Errorf("expected stale cache.db to be cleared on import")
	}
	var summary ProfileSummary
	if err := json.Unmarshal([]byte(summaryStr), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if summary.Name != "测试备份" || summary.NodeCount != 2 || summary.GroupCount != 2 || !summary.IsOffline || !summary.IsActive {
		t.Fatalf("unexpected summary: %+v", summary)
	}

	// Build Sing-Box config with Android options
	optsJSON := `{"blockQuic":true,"googleCnRewrite":true,"customRules":[{"type":"domainSuffix","value":"custom.test","action":"direct"}]}`
	sbResStr, err := core.BuildRuntimeConfigWithOptions("sing-box", workDir, optsJSON)
	if err != nil {
		t.Fatalf("BuildRuntimeConfigWithOptions(sing-box): %v", err)
	}
	var sbRes RuntimeConfigResult
	if err := json.Unmarshal([]byte(sbResStr), &sbRes); err != nil {
		t.Fatal(err)
	}
	if sbRes.Kernel != "sing-box" || !strings.HasSuffix(sbRes.ConfigPath, "sing-box.json") {
		t.Fatalf("unexpected sing-box result: %+v", sbRes)
	}
	sbData, err := os.ReadFile(sbRes.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"sing-box-cache.db", `"quic"`, "googleapis.cn", "custom.test", "geosite-youtube", "geosite-openai"} {
		if !strings.Contains(string(sbData), want) {
			t.Errorf("expected %q in generated sing-box.json", want)
		}
	}

	// Verify Sing-Box rule order (sniff + hijack-dns FIRST) and policy selector defaults.
	var sbCfg map[string]any
	if err := json.Unmarshal(sbData, &sbCfg); err != nil {
		t.Fatalf("parse sing-box.json: %v", err)
	}
	sbRoute := sbCfg["route"].(map[string]any)
	if autoDetect, _ := sbRoute["auto_detect_interface"].(bool); autoDetect {
		t.Errorf("expected route.auto_detect_interface=false on Android, got true")
	}
	sbRules := sbRoute["rules"].([]any)
	if len(sbRules) < 3 {
		t.Fatalf("expected >= 3 sing-box route rules, got %d", len(sbRules))
	}
	if act, _ := sbRules[0].(map[string]any)["action"].(string); act != "sniff" {
		t.Errorf("expected rule[0] action=sniff, got %v", sbRules[0])
	}
	if act, _ := sbRules[1].(map[string]any)["action"].(string); act != "hijack-dns" {
		t.Errorf("expected rule[1] action=hijack-dns, got %v", sbRules[1])
	}
	sbOuts := sbCfg["outbounds"].([]any)
	wantPolicyDefaults := map[string]string{"Youtube": "美国组", "AI": "香港组", "美国组": "US-01"}
	for polName, wantDef := range wantPolicyDefaults {
		found := false
		for _, item := range sbOuts {
			ob, _ := item.(map[string]any)
			if ob["tag"] == polName {
				found = true
				if def, _ := ob["default"].(string); def != wantDef {
					t.Errorf("sing-box policy %q default=%q, want %q", polName, def, wantDef)
				}
				obs, _ := ob["outbounds"].([]any)
				if len(obs) == 0 || obs[0] != wantDef {
					t.Errorf("sing-box policy %q outbounds[0]=%v, want %q", polName, obs, wantDef)
				}
			}
		}
		if !found {
			t.Errorf("sing-box policy selector %q not found", polName)
		}
	}

	// Build Mihomo config with Android options
	mhResStr, err := core.BuildRuntimeConfigWithOptions("mihomo", workDir, optsJSON)
	if err != nil {
		t.Fatalf("BuildRuntimeConfigWithOptions(mihomo): %v", err)
	}
	var mhRes RuntimeConfigResult
	if err := json.Unmarshal([]byte(mhResStr), &mhRes); err != nil {
		t.Fatal(err)
	}
	if mhRes.Kernel != "mihomo" || !strings.HasSuffix(mhRes.ConfigPath, "mihomo.yaml") {
		t.Fatalf("unexpected mihomo result: %+v", mhRes)
	}
	mhData, err := os.ReadFile(mhRes.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"mixed-port", "DST-PORT,443", "googleapis.cn", "DOMAIN-SUFFIX,custom.test,DIRECT", "RULE-SET,geosite-youtube,Youtube", "RULE-SET,geosite-openai,AI"} {
		if !strings.Contains(string(mhData), want) {
			t.Errorf("expected %q in generated mihomo.yaml", want)
		}
	}
	var mhCfg map[string]any
	if err := yaml.Unmarshal(mhData, &mhCfg); err != nil {
		t.Fatalf("parse mihomo.yaml: %v", err)
	}
	if fpm, _ := mhCfg["find-process-mode"].(string); fpm != "off" {
		t.Errorf("expected mihomo find-process-mode=off on Android, got %q", fpm)
	}
	if mhTun, ok := mhCfg["tun"].(map[string]any); ok {
		if adi, _ := mhTun["auto-detect-interface"].(bool); adi {
			t.Errorf("expected mihomo tun.auto-detect-interface=false on Android, got true")
		}
		if ar, _ := mhTun["auto-route"].(bool); ar {
			t.Errorf("expected mihomo tun.auto-route=false on Android, got true")
		}
	}
	mhGroups := mhCfg["proxy-groups"].([]any)
	for polName, wantDef := range wantPolicyDefaults {
		found := false
		for _, item := range mhGroups {
			gm, _ := item.(map[string]any)
			if gm["name"] == polName {
				found = true
				proxies, _ := gm["proxies"].([]any)
				if len(proxies) == 0 || proxies[0] != wantDef {
					t.Errorf("mihomo policy %q proxies[0]=%v, want %q", polName, proxies, wantDef)
				}
			}
		}
		if !found {
			t.Errorf("mihomo policy group %q not found", polName)
		}
	}

	// Update prefs
	updatedPrefs, err := core.UpdatePrefsJSON(`{"kernel":"mihomo","pauseWifiSsids":["Home-5G"]}`)
	if err != nil {
		t.Fatalf("UpdatePrefsJSON: %v", err)
	}
	if !strings.Contains(updatedPrefs, `"mihomo"`) || !strings.Contains(updatedPrefs, `"Home-5G"`) {
		t.Fatalf("unexpected updated prefs: %s", updatedPrefs)
	}
}

func TestBuildRuntimeConfigReportsSkippedNodes(t *testing.T) {
	dataDir := t.TempDir()
	rulesetDir := t.TempDir()
	workDir := filepath.Join(dataDir, "runtime")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	core, err := NewCore(dataDir, rulesetDir)
	if err != nil {
		t.Fatalf("NewCore: %v", err)
	}

	backupJSON := `{
		"format": "jbox-backup",
		"version": 1,
		"routerName": "HomeRouter",
		"nodes": [
			{"id":"n1","tag":"HK-01","name":"HK-01","protocol":"vless","server":"hk.example.com","port":443,"uuid":"11111111-1111-1111-1111-111111111111","tls":true,"sni":"hk.example.com"},
			{"id":"n2","tag":"BAD","name":"","protocol":"vless","server":"","port":443,"uuid":"22222222-2222-2222-2222-222222222222","tls":true,"sni":""}
		],
		"groups": [
			{"id":"g1","name":"香港组","type":"select","enabled":true,"nodes":["HK-01","BAD"]}
		],
		"selections": {"香港组":"HK-01"},
		"profile": {"routing":{"policies":[]}}
	}`
	if _, err := core.ImportOfflineBackup(backupJSON, "测试"); err != nil {
		t.Fatalf("import: %v", err)
	}

	resStr, err := core.BuildRuntimeConfigWithOptions("sing-box", workDir, "")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var res RuntimeConfigResult
	if err := json.Unmarshal([]byte(resStr), &res); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if len(res.SkippedNodes) != 1 {
		t.Fatalf("expected 1 skipped node, got %d (%+v)", len(res.SkippedNodes), res.SkippedNodes)
	}
	if res.SkippedNodes[0].Tag != "BAD" || res.SkippedNodes[0].Reason == "" {
		t.Fatalf("unexpected skipped node: %+v", res.SkippedNodes[0])
	}
	// The good node must still be present in the generated config.
	data, err := os.ReadFile(res.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hk.example.com") || strings.Contains(string(data), "BAD") {
		t.Fatalf("generated config does not reflect sanitized nodes")
	}
}

// TestStandaloneSubscriptionImportAndLocalRefresh covers the Wave B mobile
// facade: airport subscription URL import, pasted-node import, the
// subscription list / toggle surface, and client-side local refresh.
func TestStandaloneSubscriptionImportAndLocalRefresh(t *testing.T) {
	const subV1 = "vless://11111111-1111-1111-1111-111111111111@hk.example.com:443?encryption=none&security=tls&sni=hk.example.com#HK-01\n" +
		"vless://22222222-2222-2222-2222-222222222222@us.example.com:443?encryption=none&security=tls&sni=us.example.com#US-01"
	const subV2 = subV1 + "\nvless://33333333-3333-3333-3333-333333333333@jp.example.com:443?encryption=none&security=tls&sni=jp.example.com#JP-01"

	// First fetch serves subV1, later fetches serve subV2 (nodes added upstream).
	var calls int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Subscription-Userinfo", "upload=1024; download=2048; total=104857600; expire=1798761600")
		if atomic.AddInt64(&calls, 1) >= 2 {
			_, _ = w.Write([]byte(subV2))
			return
		}
		_, _ = w.Write([]byte(subV1))
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	core, err := NewCore(dataDir, "")
	if err != nil {
		t.Fatalf("NewCore: %v", err)
	}

	// 1) Import the subscription URL: standalone profile created + activated.
	summaryStr, err := core.ImportSubscriptionURL("机场测试", srv.URL, "")
	if err != nil {
		t.Fatalf("ImportSubscriptionURL: %v", err)
	}
	var summary ProfileSummary
	if err := json.Unmarshal([]byte(summaryStr), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Name != "机场测试" || summary.NodeCount != 2 || !summary.IsOffline || !summary.IsActive {
		t.Fatalf("unexpected import summary: %+v", summary)
	}

	// 2) Subscription list carries quota + live node count.
	subsStr, err := core.ListSubscriptionsJSON(summary.ID)
	if err != nil {
		t.Fatalf("ListSubscriptionsJSON: %v", err)
	}
	var subs []SubSummary
	if err := json.Unmarshal([]byte(subsStr), &subs); err != nil {
		t.Fatal(err)
	}
	if len(subs) != 1 {
		t.Fatalf("expected 1 subscription, got %d (%s)", len(subs), subsStr)
	}
	s0 := subs[0]
	if s0.Name != "机场测试" || s0.URL != srv.URL || !s0.Enabled || s0.NodeCount != 2 {
		t.Fatalf("unexpected subscription row: %+v", s0)
	}
	if s0.Upload != 1024 || s0.Download != 2048 || s0.Total != 104857600 || s0.Expire != 1798761600 {
		t.Fatalf("quota not carried from userinfo header: %+v", s0)
	}

	// 3) Toggle off: refreshes must skip it; toggle back on.
	if err := core.ToggleSubscription(summary.ID, s0.ID, false); err != nil {
		t.Fatalf("ToggleSubscription(off): %v", err)
	}
	offStr, err := core.ListSubscriptionsJSON(summary.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(offStr), &subs); err != nil {
		t.Fatal(err)
	}
	if subs[0].Enabled {
		t.Fatalf("expected subscription disabled after toggle: %s", offStr)
	}
	if _, err := core.RefreshLocalSubscriptions(summary.ID, "", ""); err == nil {
		t.Fatalf("expected no-refreshable-subscriptions error while disabled, got nil")
	}
	if err := core.ToggleSubscription(summary.ID, s0.ID, true); err != nil {
		t.Fatalf("ToggleSubscription(on): %v", err)
	}
	if err := core.ToggleSubscription(summary.ID, "missing", true); err == nil {
		t.Fatalf("expected error for unknown subscription id")
	}

	// 4) Local refresh pulls subV2: 3 nodes, report persisted into the bundle.
	reportStr, err := core.RefreshLocalSubscriptions(summary.ID, "", "")
	if err != nil {
		t.Fatalf("RefreshLocalSubscriptions: %v", err)
	}
	var report syncclient.LocalRefreshReport
	if err := json.Unmarshal([]byte(reportStr), &report); err != nil {
		t.Fatal(err)
	}
	if report.UpdatedSubs != 1 || report.FailedSubs != 0 || report.RefreshedNodes != 3 || report.TotalNodes != 3 {
		t.Fatalf("unexpected refresh report: %+v (%s)", report, reportStr)
	}
	newStr, err := core.ListSubscriptionsJSON(summary.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(newStr), &subs); err != nil {
		t.Fatal(err)
	}
	if subs[0].NodeCount != 3 {
		t.Fatalf("expected 3 nodes after refresh, got %d (%s)", subs[0].NodeCount, newStr)
	}

	// 5) Unknown sub id is a hard error.
	if _, err := core.RefreshLocalSubscriptions(summary.ID, "nope", ""); !errors.Is(err, syncclient.ErrSubscriptionNotFound) {
		t.Fatalf("expected ErrSubscriptionNotFound, got %v", err)
	}

	// 6) Pasted raw nodes: no URL, no quota, not refreshable.
	rawStr, err := core.ImportRawNodes("手动节点", subV2)
	if err != nil {
		t.Fatalf("ImportRawNodes: %v", err)
	}
	var rawSummary ProfileSummary
	if err := json.Unmarshal([]byte(rawStr), &rawSummary); err != nil {
		t.Fatal(err)
	}
	if rawSummary.Name != "手动节点" || rawSummary.NodeCount != 3 || !rawSummary.IsOffline || !rawSummary.IsActive {
		t.Fatalf("unexpected raw summary: %+v", rawSummary)
	}
	rawSubsStr, err := core.ListSubscriptionsJSON(rawSummary.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(rawSubsStr), &subs); err != nil {
		t.Fatal(err)
	}
	if len(subs) != 1 || subs[0].URL != "" || subs[0].NodeCount != 3 || subs[0].Upload != 0 {
		t.Fatalf("unexpected raw subscription row: %s", rawSubsStr)
	}
	if _, err := core.RefreshLocalSubscriptions(rawSummary.ID, "", ""); !errors.Is(err, syncclient.ErrNoRefreshableSubscriptions) {
		t.Fatalf("expected ErrNoRefreshableSubscriptions for URL-less import, got %v", err)
	}

	// 7) Input validation.
	if _, err := core.ImportSubscriptionURL("坏地址", "ftp://example.com/sub", ""); err == nil {
		t.Fatal("expected error for non-http scheme")
	}
	if _, err := core.ImportRawNodes("空内容", "   \n "); err == nil {
		t.Fatal("expected error for empty raw content")
	}
	if _, err := core.ListSubscriptionsJSON("missing-profile"); err == nil {
		t.Fatal("expected error for unknown profile id")
	}
	if _, err := core.RefreshLocalSubscriptions("missing-profile", "", ""); err == nil {
		t.Fatal("expected error for unknown profile id")
	}
}

// newChainTestCore returns a core whose active profile has two nodes (HK-01, US-01)
// and an unlock snapshot for HK-01 only.
func newChainTestCore(t *testing.T) *Core {
	t.Helper()
	dataDir := t.TempDir()
	core, err := NewCore(dataDir, "")
	if err != nil {
		t.Fatalf("NewCore: %v", err)
	}
	backupJSON := `{
		"format": "jbox-backup", "version": 1, "routerName": "HomeRouter",
		"nodes": [
			{"id":"n1","tag":"HK-01","name":"HK-01","protocol":"vless","server":"hk.example.com","port":443,"uuid":"11111111-1111-1111-1111-111111111111","tls":true,"sni":"hk.example.com"},
			{"id":"n2","tag":"US-01","name":"US-01","protocol":"vless","server":"us.example.com","port":443,"uuid":"22222222-2222-2222-2222-222222222222","tls":true,"sni":"us.example.com"}
		],
		"groups": [{"id":"g1","name":"香港组","type":"select","enabled":true,"nodes":["HK-01","US-01"]}],
		"selections": {"香港组":"HK-01"},
		"unlockSnapshots": {
			"HK-01": [{"platform":"netflix","status":"unlocked","region":"US","checkedAt":"2026-12-19T00:00:00Z"}]
		},
		"profile": {"routing":{"policies":[]}}
	}`
	if _, err := core.ImportOfflineBackup(backupJSON, "链式测试"); err != nil {
		t.Fatalf("import: %v", err)
	}
	return core
}

func TestGetUnlockSnapshotsJSON(t *testing.T) {
	core := newChainTestCore(t)
	prefs, err := core.GetPrefsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Active string `json:"activeProfileId"`
	}
	if err := json.Unmarshal([]byte(prefs), &p); err != nil {
		t.Fatal(err)
	}
	activeID := p.Active
	if activeID == "" {
		t.Fatal("expected an active profile after import")
	}

	for name, pid := range map[string]string{"explicit": activeID, "active": ""} {
		raw, err := core.GetUnlockSnapshotsJSON(pid)
		if err != nil {
			t.Fatalf("%s: GetUnlockSnapshotsJSON: %v", name, err)
		}
		var m map[string][]collector.NodeUnlockBadge
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("%s: parse %s: %v", name, raw, err)
		}
		if len(m) != 1 || len(m["HK-01"]) != 1 {
			t.Fatalf("%s: unexpected snapshots: %s", name, raw)
		}
		if b := m["HK-01"][0]; b.Platform != "netflix" || b.Status != "unlocked" || b.Region != "US" {
			t.Fatalf("%s: unexpected badge: %+v", name, b)
		}
	}

	if _, err := core.GetUnlockSnapshotsJSON("missing-profile"); err == nil {
		t.Fatal("expected error for unknown profile id")
	}

	// A profile without snapshots answers "{}".
	bare, err := NewCore(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bare.ImportRawNodes("裸节点", "vless://11111111-1111-1111-1111-111111111111@hk.example.com:443?security=tls#HK-01"); err != nil {
		t.Fatal(err)
	}
	raw, err := bare.GetUnlockSnapshotsJSON("")
	if err != nil {
		t.Fatalf("bare profile: %v", err)
	}
	if raw != "{}" {
		t.Fatalf("expected {} for a profile without snapshots, got %s", raw)
	}
}

// assertNoDetour fails when any outbound of the generated sing-box config has a detour.
func assertNoDetour(t *testing.T, configPath, label string) {
	t.Helper()
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	for _, ob := range cfg.Outbounds {
		if _, has := ob["detour"]; has {
			t.Errorf("%s: outbound %v must not carry a detour", label, ob["tag"])
		}
	}
}

func TestBuildRuntimeConfigChainProxies(t *testing.T) {
	core := newChainTestCore(t)
	workDir := filepath.Join(t.TempDir(), "runtime")
	chainOpts := `{"chainProxies":[{"id":"c1","name":"HK前US后","frontTag":"HK-01","landingTag":"US-01","enabled":true}]}`
	chainOptsDisabled := `{"chainProxies":[{"id":"c1","name":"关","frontTag":"HK-01","landingTag":"US-01","enabled":false}]}`

	// Sing-Box: the landing outbound gets detour = front tag.
	resStr, err := core.BuildRuntimeConfigWithOptions("sing-box", workDir, chainOpts)
	if err != nil {
		t.Fatalf("build sing-box: %v", err)
	}
	var res RuntimeConfigResult
	if err := json.Unmarshal([]byte(resStr), &res); err != nil {
		t.Fatal(err)
	}
	sbData, err := os.ReadFile(res.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	var sbCfg struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(sbData, &sbCfg); err != nil {
		t.Fatal(err)
	}
	assertOutbound := func(tag string) map[string]any {
		for _, ob := range sbCfg.Outbounds {
			if ob["tag"] == tag {
				return ob
			}
		}
		t.Fatalf("sing-box outbound %q missing", tag)
		return nil
	}
	if d, _ := assertOutbound("US-01")["detour"].(string); d != "HK-01" {
		t.Errorf("sing-box US-01 detour=%v, want HK-01", assertOutbound("US-01")["detour"])
	}
	if _, has := assertOutbound("HK-01")["detour"]; has {
		t.Errorf("sing-box front HK-01 must not carry a detour")
	}

	// Mihomo: the landing proxy gets dialer-proxy = front name.
	resStr, err = core.BuildRuntimeConfigWithOptions("mihomo", workDir, chainOpts)
	if err != nil {
		t.Fatalf("build mihomo: %v", err)
	}
	if err := json.Unmarshal([]byte(resStr), &res); err != nil {
		t.Fatal(err)
	}
	mhData, err := os.ReadFile(res.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	var mhCfg struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(mhData, &mhCfg); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range mhCfg.Proxies {
		if p["name"] == "US-01" {
			found = true
			if d, _ := p["dialer-proxy"].(string); d != "HK-01" {
				t.Errorf("mihomo US-01 dialer-proxy=%v, want HK-01", p["dialer-proxy"])
			}
		}
		if p["name"] == "HK-01" {
			if _, has := p["dialer-proxy"]; has {
				t.Errorf("mihomo front HK-01 must not carry dialer-proxy")
			}
		}
	}
	if !found {
		t.Fatalf("mihomo proxy US-01 missing")
	}

	// Disabled chain: nothing is chained (old, chain-less behaviour).
	resStr, err = core.BuildRuntimeConfigWithOptions("sing-box", workDir, chainOptsDisabled)
	if err != nil {
		t.Fatalf("build disabled chain: %v", err)
	}
	if err := json.Unmarshal([]byte(resStr), &res); err != nil {
		t.Fatal(err)
	}
	// DNS servers may carry their own detour in the base config; only outbounds matter.
	assertNoDetour(t, res.ConfigPath, "disabled chain")

	// Invalid chains are rejected instead of silently dropped.
	for name, bad := range map[string]string{
		"cycle":     `{"chainProxies":[{"id":"a","frontTag":"HK-01","landingTag":"US-01","enabled":true},{"id":"b","frontTag":"US-01","landingTag":"HK-01","enabled":true}]}`,
		"self":      `{"chainProxies":[{"id":"a","frontTag":"HK-01","landingTag":"HK-01","enabled":true}]}`,
		"emptyTags": `{"chainProxies":[{"id":"a","frontTag":"","landingTag":"US-01","enabled":true}]}`,
	} {
		if _, err := core.BuildRuntimeConfigWithOptions("sing-box", workDir, bad); err == nil {
			t.Errorf("%s: expected an error for an invalid chain", name)
		}
	}

	// Legacy option payloads (no chainProxies key) stay accepted and chain-free.
	resStr, err = core.BuildRuntimeConfigWithOptions("sing-box", workDir, `{"blockQuic":true,"customRules":[]}`)
	if err != nil {
		t.Fatalf("legacy options: %v", err)
	}
	if err := json.Unmarshal([]byte(resStr), &res); err != nil {
		t.Fatal(err)
	}
	sbData, _ = os.ReadFile(res.ConfigPath)
	if !strings.Contains(string(sbData), `"quic"`) {
		t.Errorf("legacy options changed behaviour")
	}
	assertNoDetour(t, res.ConfigPath, "legacy options")
}
