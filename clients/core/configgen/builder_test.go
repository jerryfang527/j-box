package configgen

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"jbox/internal/collector"
	"jbox/internal/engine"
	"jbox/internal/storage"
)

func testBundle() *collector.ClientSyncBundle {
	return &collector.ClientSyncBundle{
		SchemaVersion: 1,
		RouterID:      "r1",
		RouterName:    "router-1",
		Profile:       engine.DefaultProfile(),
		Nodes: []storage.Node{
			{ID: "n1", Name: "node-1", Tag: "node-1", Protocol: "ss", Server: "1.2.3.4", Port: 8388,
				Extra: map[string]any{"cipher": "aes-128-gcm", "password": "pw"}},
			{ID: "n2", Name: "node-2", Tag: "node-2", Protocol: "trojan", Server: "5.6.7.8", Port: 443,
				Extra: map[string]any{"password": "pw2", "tls": true, "servername": "example.com"}},
		},
		Groups: []storage.Group{},
	}
}

func TestBuildClientConfigSingBoxSysProxy(t *testing.T) {
	name, out, err := BuildClientConfig(testBundle(), BuildOptions{
		Kernel:           KernelSingBox,
		ProxyMode:        ModeSysProxy,
		MixedPort:        7891,
		ControllerAddr:   "127.0.0.1:19090",
		ControllerSecret: "sekret",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "sing-box.json" {
		t.Fatalf("filename = %q, want sing-box.json", name)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	inbounds, _ := cfg["inbounds"].([]any)
	hasMixed, hasTun := false, false
	for _, raw := range inbounds {
		ib, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch ib["type"] {
		case "mixed":
			if p, ok := ib["listen_port"].(float64); ok && int(p) == 7891 {
				hasMixed = true
			}
		case "tun":
			hasTun = true
		}
	}
	if !hasMixed {
		t.Errorf("expected mixed inbound on port 7891")
	}
	if hasTun {
		t.Errorf("expected no tun inbound in sysproxy mode")
	}
	exp, _ := cfg["experimental"].(map[string]any)
	api, _ := exp["clash_api"].(map[string]any)
	if api == nil || api["external_controller"] != "127.0.0.1:19090" {
		t.Errorf("expected clash_api external_controller 127.0.0.1:19090, got %#v", exp)
	}
	if api["secret"] != "sekret" {
		t.Errorf("expected clash_api secret sekret, got %#v", api["secret"])
	}
}

func TestBuildClientConfigSingBoxTUN(t *testing.T) {
	b := testBundle()
	b.Profile.TunStack = "" // force default stack
	name, out, err := BuildClientConfig(b, BuildOptions{
		Kernel:    KernelSingBox,
		ProxyMode: ModeTUN,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "sing-box.json" {
		t.Fatalf("filename = %q, want sing-box.json", name)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	inbounds, _ := cfg["inbounds"].([]any)
	var tun map[string]any
	for _, raw := range inbounds {
		ib, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if ib["type"] == "tun" {
			tun = ib
		}
		// The engine also emits ai-probe-in-* mixed inbounds on fixed
		// ports; only the primary "mixed-in" inbound carries the client port.
		if ib["type"] == "mixed" && ib["tag"] == "mixed-in" {
			if p, ok := ib["listen_port"].(float64); ok && int(p) != DefaultMixedPort {
				t.Errorf("expected default mixed port %d, got %v", DefaultMixedPort, p)
			}
		}
	}
	if tun == nil {
		t.Fatalf("expected tun inbound in tun mode")
	}
	if tun["stack"] != DefaultTunStack {
		t.Errorf("expected tun stack %q, got %#v", DefaultTunStack, tun["stack"])
	}
}

func TestBuildClientConfigMihomoSysProxy(t *testing.T) {
	name, out, err := BuildClientConfig(testBundle(), BuildOptions{
		Kernel:           KernelMihomo,
		ProxyMode:        ModeSysProxy,
		MixedPort:        7895,
		ControllerAddr:   "127.0.0.1:19095",
		ControllerSecret: "mh-secret",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "mihomo.yaml" {
		t.Fatalf("filename = %q, want mihomo.yaml", name)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("invalid YAML: %v", err)
	}
	if p, ok := cfg["mixed-port"].(int); !ok || p != 7895 {
		t.Errorf("mixed-port = %#v, want 7895", cfg["mixed-port"])
	}
	if cfg["external-controller"] != "127.0.0.1:19095" {
		t.Errorf("external-controller = %#v", cfg["external-controller"])
	}
	if cfg["secret"] != "mh-secret" {
		t.Errorf("secret = %#v", cfg["secret"])
	}
	tun, _ := cfg["tun"].(map[string]any)
	if tun == nil {
		t.Fatalf("expected tun section")
	}
	if en, _ := tun["enable"].(bool); en {
		t.Errorf("expected tun disabled in sysproxy mode")
	}
}

func TestBuildClientConfigMihomoTUN(t *testing.T) {
	b := testBundle()
	b.Profile.TunStack = ""
	name, out, err := BuildClientConfig(b, BuildOptions{
		Kernel:    KernelMihomo,
		ProxyMode: ModeTUN,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "mihomo.yaml" {
		t.Fatalf("filename = %q, want mihomo.yaml", name)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("invalid YAML: %v", err)
	}
	tun, _ := cfg["tun"].(map[string]any)
	if tun == nil {
		t.Fatalf("expected tun section")
	}
	if en, _ := tun["enable"].(bool); !en {
		t.Errorf("expected tun enabled in tun mode")
	}
	if tun["stack"] != DefaultTunStack {
		t.Errorf("tun stack = %#v, want %q", tun["stack"], DefaultTunStack)
	}
	if p, ok := cfg["mixed-port"].(int); !ok || p != DefaultMixedPort {
		t.Errorf("mixed-port = %#v, want %d", cfg["mixed-port"], DefaultMixedPort)
	}
}

func TestBuildClientConfigErrors(t *testing.T) {
	if _, _, err := BuildClientConfig(nil, BuildOptions{Kernel: KernelSingBox}); err == nil {
		t.Errorf("expected error for nil bundle")
	}
	_, _, err := BuildClientConfig(testBundle(), BuildOptions{Kernel: "v2ray"})
	if err == nil {
		t.Fatalf("expected error for unsupported kernel")
	}
	if !strings.Contains(err.Error(), "v2ray") {
		t.Errorf("error should name the kernel, got %v", err)
	}
}

func TestBuildSingBoxFailoverLaneFilters(t *testing.T) {
	b := testBundle()
	b.Nodes = []storage.Node{
		{ID: "n1", SubID: "sub-fn", Name: "飞鸟云 | 美国-01", Tag: "飞鸟云 | 美国-01", Protocol: "ss", Server: "1.1.1.1", Port: 443, Extra: map[string]any{"cipher": "aes-256-gcm", "password": "p"}},
		{ID: "n2", SubID: "sub-fn", Name: "飞鸟云 | 台湾-家宽-01", Tag: "飞鸟云 | 台湾-家宽-01", Protocol: "ss", Server: "1.1.1.2", Port: 443, Extra: map[string]any{"cipher": "aes-256-gcm", "password": "p"}},
		{ID: "n3", SubID: "sub-other", Name: "其他 | 美国-01", Tag: "其他 | 美国-01", Protocol: "ss", Server: "1.1.1.3", Port: 443, Extra: map[string]any{"cipher": "aes-256-gcm", "password": "p"}},
	}
	b.Groups = []storage.Group{
		{
			ID:      "g-fn-us",
			Name:    "飞鸟云美国",
			Type:    "failover",
			Enabled: true,
			Raw: map[string]any{
				"id":   "g-fn-us",
				"name": "飞鸟云美国",
				"type": "failover",
				"lanes": []any{
					map[string]any{
						"id":              "lane-1",
						"type":            "urltest",
						"mode":            "dynamic",
						"subscriptionIds": []any{"sub-fn"},
						"excludeKeywords": []any{"台湾"},
					},
				},
			},
		},
	}

	_, out, err := BuildClientConfig(b, BuildOptions{Kernel: KernelSingBox, ProxyMode: ModeSysProxy})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal sing-box json: %v", err)
	}
	obs, _ := cfg["outbounds"].([]any)
	found := false
	for _, raw := range obs {
		m, _ := raw.(map[string]any)
		if m["tag"] == "飞鸟云美国" {
			found = true
			members, _ := m["outbounds"].([]any)
			if len(members) != 1 || members[0] != "飞鸟云 | 美国-01" {
				t.Fatalf("飞鸟云美国 outbounds = %v, want [飞鸟云 | 美国-01]", members)
			}
		}
	}
	if !found {
		t.Fatalf("missing outbound group 飞鸟云美国")
	}
}
