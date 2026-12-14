package jboxmobile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMobileCoreOfflineImportAndDualKernelBuild(t *testing.T) {
	dataDir := t.TempDir()
	rulesetDir := t.TempDir()
	workDir := t.TempDir()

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
				"name": "HK-01",
				"protocol": "vless",
				"server": "hk.example.com",
				"port": 443,
				"uuid": "11111111-1111-1111-1111-111111111111",
				"tls": true,
				"sni": "hk.example.com"
			}
		],
		"groups": []
	}`

	summaryStr, err := core.ImportOfflineBackup(backupJSON, "测试备份")
	if err != nil {
		t.Fatalf("ImportOfflineBackup: %v", err)
	}
	var summary ProfileSummary
	if err := json.Unmarshal([]byte(summaryStr), &summary); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if summary.Name != "测试备份" || summary.NodeCount != 1 || !summary.IsOffline || !summary.IsActive {
		t.Fatalf("unexpected summary: %+v", summary)
	}

	// Build Sing-Box config
	sbResStr, err := core.BuildRuntimeConfig("sing-box", workDir)
	if err != nil {
		t.Fatalf("BuildRuntimeConfig(sing-box): %v", err)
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
	if !strings.Contains(string(sbData), "sing-box-cache.db") {
		t.Errorf("expected sing-box-cache.db path in generated config")
	}

	// Build Mihomo config
	mhResStr, err := core.BuildRuntimeConfig("mihomo", workDir)
	if err != nil {
		t.Fatalf("BuildRuntimeConfig(mihomo): %v", err)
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
	if !strings.Contains(string(mhData), "mixed-port") {
		t.Errorf("expected mixed-port in generated mihomo.yaml")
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
