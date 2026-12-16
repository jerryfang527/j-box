package jboxmobile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"gopkg.in/yaml.v3"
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
