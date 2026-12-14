package syncclient_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"jbox/clients/core/configgen"
	"jbox/clients/core/syncclient"
)

func TestParseOfflineBundle_JBoxBackup(t *testing.T) {
	// Mirrors the exact JSON shape emitted by GET /api/jbox/backup on the panel:
	// - format: "jbox-backup"
	// - partial profile containing controllerSecret
	// - raw groups where "enabled" may be omitted (default true)
	backupJSON := `{
		"format": "jbox-backup",
		"version": 1,
		"exportedAt": "2026-12-14T11:40:00Z",
		"profile": {
			"kernel": "mihomo",
			"controllerSecret": "router-top-secret",
			"directDns": "223.5.5.5",
			"proxyDns": "https://dns.google/dns-query"
		},
		"storage": {
			"__internal_timezone": "Asia/Shanghai"
		},
		"subscriptions": [
			{"id": "sub-1", "name": "Airport", "url": "https://example.com/sub"}
		],
		"nodes": [
			{
				"id": "n-hk",
				"subId": "sub-1",
				"name": "HK-01",
				"tag": "HK-01",
				"protocol": "ss",
				"server": "hk.example.com",
				"port": 443,
				"extra": {
					"cipher": "aes-256-gcm",
					"password": "secret"
				}
			}
		],
		"groups": [
			{
				"id": "g-proxy",
				"name": "Proxy",
				"type": "selector",
				"members": ["HK-01"]
			},
			{
				"id": "g-direct",
				"name": "DIRECT",
				"type": "direct"
			}
		]
	}`

	bundle, err := syncclient.ParseOfflineBundle([]byte(backupJSON))
	if err != nil {
		t.Fatalf("ParseOfflineBundle: %v", err)
	}
	if bundle.SchemaVersion != 1 {
		t.Errorf("SchemaVersion = %d, want 1", bundle.SchemaVersion)
	}
	if bundle.ExportedAt != "2026-12-14T11:40:00Z" {
		t.Errorf("ExportedAt = %q", bundle.ExportedAt)
	}
	if bundle.Profile.ControllerSec != "" {
		t.Errorf("ControllerSec must be stripped, got %q", bundle.Profile.ControllerSec)
	}
	if bundle.Profile.DirectDNS != "223.5.5.5" {
		t.Errorf("DirectDNS = %q, want 223.5.5.5", bundle.Profile.DirectDNS)
	}
	if len(bundle.Profile.Routing.Policies) == 0 {
		t.Error("expected default routing policies to be preserved when omitted")
	}
	if len(bundle.Nodes) != 1 || bundle.Nodes[0].Name != "HK-01" {
		t.Fatalf("Nodes = %+v", bundle.Nodes)
	}
	if len(bundle.Groups) != 2 {
		t.Fatalf("Groups len = %d, want 2", len(bundle.Groups))
	}
	if !bundle.Groups[0].Enabled {
		t.Error("group with omitted enabled field should default to Enabled=true")
	}
	if bundle.Groups[1].Kind != "direct" {
		t.Errorf("direct group Kind = %q, want direct", bundle.Groups[1].Kind)
	}

	// Verify the converted bundle actually renders runnable configs for both kernels.
	for _, kernel := range []string{configgen.KernelSingBox, configgen.KernelMihomo} {
		name, content, err := configgen.BuildClientConfig(bundle, configgen.BuildOptions{
			Kernel:    kernel,
			ProxyMode: configgen.ModeSysProxy,
		})
		if err != nil {
			t.Fatalf("BuildClientConfig(%s): %v", kernel, err)
		}
		if name == "" || !strings.Contains(content, "HK-01") {
			t.Errorf("BuildClientConfig(%s) missing node HK-01 (file=%q)", kernel, name)
		}
	}
}

func TestParseOfflineBundle_DirectBundle(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{
		"schemaVersion": 1,
		"exportedAt":    "2026-12-14T12:00:00Z",
		"routerId":      "r-247",
		"routerName":    "Home-247",
		"profile":       map[string]any{"controllerSecret": "leak"},
		"nodes": []map[string]any{
			{"id": "n1", "name": "US-01", "protocol": "ss", "server": "1.2.3.4", "port": 8388},
		},
		"groups": []map[string]any{},
	})

	bundle, err := syncclient.ParseOfflineBundle(raw)
	if err != nil {
		t.Fatalf("ParseOfflineBundle: %v", err)
	}
	if bundle.RouterName != "Home-247" || bundle.RouterID != "r-247" {
		t.Errorf("router = %q/%q", bundle.RouterID, bundle.RouterName)
	}
	if bundle.Profile.ControllerSec != "" {
		t.Errorf("ControllerSec = %q, want empty", bundle.Profile.ControllerSec)
	}
}

func TestParseOfflineBundle_Errors(t *testing.T) {
	if _, err := syncclient.ParseOfflineBundle([]byte(`{}`)); err == nil {
		t.Fatal("expected error for unknown JSON object")
	}
	if _, err := syncclient.ParseOfflineBundle([]byte(`not-json`)); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
	noNodes := `{"format":"jbox-backup","version":1,"profile":{},"nodes":[],"groups":[]}`
	if _, err := syncclient.ParseOfflineBundle([]byte(noNodes)); !errors.Is(err, syncclient.ErrNoNodesInBackup) {
		t.Fatalf("expected ErrNoNodesInBackup, got %v", err)
	}
}
