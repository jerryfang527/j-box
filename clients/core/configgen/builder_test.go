package configgen

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"jbox/clients/core/store"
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

func TestDefaultTunStackIsMixed(t *testing.T) {
	if DefaultTunStack != "mixed" {
		t.Errorf("DefaultTunStack = %q, want mixed", DefaultTunStack)
	}
}

func TestAllowLANSingBoxDefaultLoopback(t *testing.T) {
	_, out, err := BuildClientConfig(testBundle(), BuildOptions{Kernel: KernelSingBox, ProxyMode: ModeSysProxy})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	listen := singBoxMixedListen(t, cfg)
	if listen != "127.0.0.1" {
		t.Errorf("mixed-in listen = %q, want 127.0.0.1", listen)
	}
}

func TestAllowLANSingBoxExplicit(t *testing.T) {
	_, out, err := BuildClientConfig(testBundle(), BuildOptions{
		Kernel: KernelSingBox, ProxyMode: ModeSysProxy, AllowLAN: true,
	})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if listen := singBoxMixedListen(t, cfg); listen != "0.0.0.0" {
		t.Errorf("mixed-in listen = %q, want 0.0.0.0", listen)
	}
}

func TestAllowLANMihomoDefaultFalse(t *testing.T) {
	_, out, err := BuildClientConfig(testBundle(), BuildOptions{Kernel: KernelMihomo, ProxyMode: ModeSysProxy})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if al, ok := cfg["allow-lan"].(bool); !ok || al {
		t.Errorf("allow-lan = %v, want false", cfg["allow-lan"])
	}
}

func TestAllowLANMihomoExplicit(t *testing.T) {
	_, out, err := BuildClientConfig(testBundle(), BuildOptions{
		Kernel: KernelMihomo, ProxyMode: ModeSysProxy, AllowLAN: true,
	})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if al, ok := cfg["allow-lan"].(bool); !ok || !al {
		t.Errorf("allow-lan = %v, want true", cfg["allow-lan"])
	}
}

func TestLocalDNSFilteringAndSingBoxInjection(t *testing.T) {
	_, out, err := BuildClientConfig(testBundle(), BuildOptions{
		Kernel: KernelSingBox, ProxyMode: ModeSysProxy,
		LocalDNS: []string{"127.0.0.1", "::1", "198.18.0.1", "100.64.0.1", "172.19.0.1", "10.0.0.53", "192.168.1.1", "192.168.1.1"},
	})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	dns, _ := cfg["dns"].(map[string]any)
	servers, _ := dns["servers"].([]any)
	var direct, extra2 map[string]any
	for _, raw := range servers {
		s, _ := raw.(map[string]any)
		switch s["tag"] {
		case "direct-dns":
			direct = s
		case "local-dns-2":
			extra2 = s
		}
	}
	if direct == nil || direct["server"] != "10.0.0.53" {
		t.Errorf("direct-dns = %v, want server 10.0.0.53", direct)
	}
	if extra2 == nil || extra2["server"] != "192.168.1.1" {
		t.Errorf("local-dns-2 = %v, want server 192.168.1.1", extra2)
	}
}

func TestLocalDNSMihomoInjection(t *testing.T) {
	_, out, err := BuildClientConfig(testBundle(), BuildOptions{
		Kernel: KernelMihomo, ProxyMode: ModeSysProxy,
		LocalDNS: []string{"127.0.0.1", "10.0.0.53", "8.8.8.8"},
	})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	dns, _ := cfg["dns"].(map[string]any)
	ns, _ := dns["nameserver"].([]any)
	if len(ns) != 2 || ns[0] != "10.0.0.53" || ns[1] != "8.8.8.8" {
		t.Errorf("nameserver = %v, want [10.0.0.53 8.8.8.8]", ns)
	}
}

func TestSingBoxFakeIP(t *testing.T) {
	f := true
	_, out, err := BuildClientConfig(testBundle(), BuildOptions{
		Kernel: KernelSingBox, ProxyMode: ModeSysProxy, FakeIP: &f,
	})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	dns, _ := cfg["dns"].(map[string]any)
	servers, _ := dns["servers"].([]any)
	found := false
	for _, raw := range servers {
		s, _ := raw.(map[string]any)
		if s["tag"] == "fakeip" {
			found = true
			if s["type"] != "fakeip" || s["inet4_range"] != "198.18.0.0/15" {
				t.Errorf("fakeip server = %v", s)
			}
		}
	}
	if !found {
		t.Errorf("missing fakeip DNS server")
	}
	rules, _ := dns["rules"].([]any)
	foundRule := false
	for _, raw := range rules {
		r, _ := raw.(map[string]any)
		if r["server"] == "fakeip" {
			foundRule = true
		}
	}
	if !foundRule {
		t.Errorf("missing fakeip DNS rule")
	}
}

func TestSingBoxNoFakeIPByDefault(t *testing.T) {
	_, out, err := BuildClientConfig(testBundle(), BuildOptions{Kernel: KernelSingBox, ProxyMode: ModeSysProxy})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	dns, _ := cfg["dns"].(map[string]any)
	servers, _ := dns["servers"].([]any)
	for _, raw := range servers {
		if s, _ := raw.(map[string]any); s["tag"] == "fakeip" {
			t.Errorf("unexpected fakeip server with FakeIP disabled")
		}
	}
}

// singBoxMixedListen returns the listen address of the "mixed-in" inbound.
func singBoxMixedListen(t *testing.T, cfg map[string]any) string {
	t.Helper()
	inbounds, _ := cfg["inbounds"].([]any)
	for _, raw := range inbounds {
		ib, ok := raw.(map[string]any)
		if ok && ib["tag"] == "mixed-in" {
			s, _ := ib["listen"].(string)
			return s
		}
	}
	return ""
}

func TestSanitizeBundleNodesSkipsBadNodes(t *testing.T) {
	b := testBundle()
	b.Nodes = []storage.Node{
		{ID: "ok1", Name: "ok-1", Tag: "ok-1", Protocol: "ss", Server: "1.1.1.1", Port: 8388, Extra: map[string]any{"cipher": "aes-128-gcm", "password": "pw"}},
		{ID: "empty", Name: "", Tag: "", Protocol: "ss", Server: "2.2.2.2", Port: 443},
		{ID: "badproto", Name: "badproto", Tag: "badproto", Protocol: "bogus", Server: "3.3.3.3", Port: 443},
		{ID: "noserver", Name: "noserver", Tag: "noserver", Protocol: "ss", Server: "", Port: 443},
		{ID: "badport", Name: "badport", Tag: "badport", Protocol: "trojan", Server: "5.5.5.5", Port: 0},
		{ID: "dup", Name: "dup", Tag: "ok-1", Protocol: "ss", Server: "6.6.6.6", Port: 443},
		{ID: "wg", Name: "wg", Tag: "wg", Protocol: "wireguard", Server: "7.7.7.7", Port: 0},
	}

	sane, skipped := SanitizeBundleNodes(b)
	if len(sane.Nodes) != 2 {
		t.Fatalf("valid nodes = %d, want 2 (got %#v)", len(sane.Nodes), sane.Nodes)
	}
	if sane.Nodes[0].Tag != "ok-1" || sane.Nodes[1].Tag != "wg" {
		t.Fatalf("valid nodes = %#v", sane.Nodes)
	}

	got := map[string]string{}
	for _, s := range skipped {
		got[s.Tag] = s.Reason
	}
	checks := map[string]string{
		"":         "节点名为空",
		"badproto": "不支持的协议",
		"noserver": "服务器地址为空",
		"badport":  "端口非法",
		"ok-1":     "重复 tag",
	}
	for tag, want := range checks {
		if got[tag] != want {
			t.Errorf("skip(%q) = %q, want %q", tag, got[tag], want)
		}
	}
	if len(skipped) != 5 {
		t.Errorf("skipped = %d, want 5", len(skipped))
	}
}

func TestSanitizeBundleNodesKeepsValidWhenMixed(t *testing.T) {
	b := testBundle()
	b.Nodes = append(b.Nodes,
		storage.Node{ID: "bad", Name: "bad", Tag: "bad", Protocol: "ss", Server: "9.9.9.9", Port: 99999},
	)
	sane, skipped := SanitizeBundleNodes(b)
	if len(sane.Nodes) != 2 {
		t.Fatalf("valid nodes = %d, want 2", len(sane.Nodes))
	}
	if len(skipped) != 1 || skipped[0].Tag != "bad" || skipped[0].Reason != "端口非法" {
		t.Fatalf("skipped = %#v", skipped)
	}
	// Original bundle must remain unmutated.
	if len(b.Nodes) != 3 {
		t.Fatalf("caller bundle mutated: %d nodes", len(b.Nodes))
	}
}

func TestSanitizeBundleNodesCleansGroupRefs(t *testing.T) {
	b := testBundle()
	b.Nodes = []storage.Node{
		{ID: "ok1", Name: "ok-1", Tag: "ok-1", Protocol: "ss", Server: "1.1.1.1", Port: 8388, Extra: map[string]any{"cipher": "aes-128-gcm", "password": "pw"}},
		{ID: "bad", Name: "bad", Tag: "bad", Protocol: "ss", Server: "9.9.9.9", Port: 99999},
	}
	b.Groups = []storage.Group{
		{ID: "g1", Name: "g1", Type: "selector", Enabled: true, Members: []string{"ok-1", "bad"}},
	}
	b.Selections = map[string]string{"g1": "bad"}

	sane, _ := SanitizeBundleNodes(b)
	if len(sane.Groups) != 1 {
		t.Fatalf("groups = %d", len(sane.Groups))
	}
	members := sane.Groups[0].Members
	if len(members) != 1 || members[0] != "ok-1" {
		t.Errorf("group members = %v, want [ok-1]", members)
	}
	if _, ok := sane.Selections["g1"]; ok {
		t.Errorf("selection referencing skipped node should be pruned, got %v", sane.Selections)
	}
}

func TestBuildClientConfigAllInvalidNodesErrors(t *testing.T) {
	b := testBundle()
	b.Nodes = []storage.Node{
		{ID: "a", Name: "a", Tag: "a", Protocol: "bogus", Server: "1.1.1.1", Port: 443},
		{ID: "b", Name: "b", Tag: "b", Protocol: "ss", Server: "2.2.2.2", Port: 99999},
	}
	_, err := BuildClientConfigWithReport(b, BuildOptions{Kernel: KernelSingBox})
	if err == nil {
		t.Fatalf("expected error when all nodes invalid")
	}
	if !strings.Contains(err.Error(), "所有节点均无效") {
		t.Errorf("err = %v, want '所有节点均无效'", err)
	}
	// Legacy signature must surface the same error.
	if _, _, err := BuildClientConfig(b, BuildOptions{Kernel: KernelSingBox}); err == nil {
		t.Fatalf("BuildClientConfig should also error when all nodes invalid")
	}
}

func TestBuildClientConfigCustomRulesSingBox(t *testing.T) {
	b := testBundle()
	_, out, err := BuildClientConfig(b, BuildOptions{
		Kernel:    KernelSingBox,
		ProxyMode: ModeSysProxy,
		CustomRules: []store.CustomRule{
			{ID: "r1", Type: "domain_suffix", Value: "example.com", Action: "proxy"},
			{ID: "r2", Type: "ip_cidr", Value: "1.2.3.0/24", Action: "direct"},
			{ID: "r3", Type: "domain_keyword", Value: "ads", Action: "block"},
		},
	})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	route, _ := cfg["route"].(map[string]any)
	rules, _ := route["rules"].([]any)

	find := func(pred func(map[string]any) bool) (int, map[string]any) {
		for i, raw := range rules {
			if m, ok := raw.(map[string]any); ok && pred(m) {
				return i, m
			}
		}
		return -1, nil
	}
	idxSuffix, m := find(func(m map[string]any) bool {
		ds, _ := m["domain_suffix"].([]any)
		return len(ds) == 1 && ds[0] == "example.com"
	})
	if idxSuffix < 0 {
		t.Fatalf("missing domain_suffix custom rule")
	}
	if m["outbound"] != "proxy" {
		t.Errorf("proxy action outbound = %v, want proxy", m["outbound"])
	}
	_, m2 := find(func(m map[string]any) bool {
		ds, _ := m["ip_cidr"].([]any)
		return len(ds) == 1 && ds[0] == "1.2.3.0/24"
	})
	if m2 == nil || m2["outbound"] != "direct" {
		t.Errorf("direct action outbound = %v, want direct", m2)
	}
	_, m3 := find(func(m map[string]any) bool {
		dk, _ := m["domain_keyword"].([]any)
		return len(dk) == 1 && dk[0] == "ads"
	})
	if m3 == nil || m3["outbound"] != "block" {
		t.Errorf("block action outbound = %v, want block", m3)
	}
	// Custom rule must precede the private-bypass rule (high priority).
	idxPrivate, _ := find(func(m map[string]any) bool {
		b, _ := m["ip_is_private"].(bool)
		return b
	})
	if idxPrivate < 0 {
		t.Fatalf("missing ip_is_private rule")
	}
	if idxSuffix >= idxPrivate {
		t.Errorf("custom rule index %d should precede ip_is_private index %d", idxSuffix, idxPrivate)
	}
}

func TestBuildClientConfigCustomRulesMihomo(t *testing.T) {
	b := testBundle()
	_, out, err := BuildClientConfig(b, BuildOptions{
		Kernel:    KernelMihomo,
		ProxyMode: ModeSysProxy,
		CustomRules: []store.CustomRule{
			{ID: "r1", Type: "domain_suffix", Value: "example.com", Action: "proxy"},
			{ID: "r2", Type: "ip_cidr", Value: "1.2.3.0/24", Action: "direct"},
			{ID: "r3", Type: "domain", Value: "ads.example.com", Action: "block"},
		},
	})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	rules, _ := cfg["rules"].([]any)
	var got []string
	for _, raw := range rules {
		if s, ok := raw.(string); ok {
			got = append(got, s)
		}
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{
		"DOMAIN-SUFFIX,example.com,PROXY",
		"IP-CIDR,1.2.3.0/24,DIRECT,no-resolve",
		"DOMAIN,ads.example.com,REJECT",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing mihomo custom rule %q in:\n%s", want, joined)
		}
	}
	// Custom rules are prepended ahead of the private IP-CIDR rules.
	if len(got) < 3 || got[0] != "DOMAIN-SUFFIX,example.com,PROXY" {
		t.Errorf("first rule = %q, want DOMAIN-SUFFIX,example.com,PROXY", got[0])
	}
}

func TestBuildClientConfigAllTrafficSingBox(t *testing.T) {
	b := testBundle()
	_, out, err := BuildClientConfig(b, BuildOptions{
		Kernel:     KernelSingBox,
		ProxyMode:  ModeSysProxy,
		AllTraffic: true,
	})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	route, _ := cfg["route"].(map[string]any)
	if route["final"] != "proxy" {
		t.Errorf("route.final = %v, want proxy", route["final"])
	}
	rules, _ := route["rules"].([]any)
	hasPrivate, hasCN := false, false
	for _, raw := range rules {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if b, _ := m["ip_is_private"].(bool); b {
			hasPrivate = true
		}
		if rs, ok := m["rule_set"].([]any); ok {
			for _, r := range rs {
				if s, ok := r.(string); ok && (strings.HasPrefix(s, "geosite-cn") || strings.HasPrefix(s, "geoip-cn")) {
					hasCN = true
				}
			}
		}
		if out, _ := m["outbound"].(string); out == "国内" {
			hasCN = true
		}
	}
	if !hasPrivate {
		t.Errorf("expected ip_is_private -> direct rule preserved")
	}
	if hasCN {
		t.Errorf("expected CN-split rule dropped in all-traffic mode")
	}
}

func TestBuildClientConfigAllTrafficMihomo(t *testing.T) {
	b := testBundle()
	_, out, err := BuildClientConfig(b, BuildOptions{
		Kernel:     KernelMihomo,
		ProxyMode:  ModeSysProxy,
		AllTraffic: true,
	})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	rules, _ := cfg["rules"].([]any)
	var lines []string
	for _, raw := range rules {
		if s, ok := raw.(string); ok {
			lines = append(lines, s)
		}
	}
	joined := strings.Join(lines, "\n")
	if !strings.HasSuffix(strings.TrimSpace(joined), "MATCH,PROXY") {
		t.Errorf("expected MATCH,PROXY final rule, got:\n%s", joined)
	}
	if strings.Contains(joined, "RULE-SET,geosite-cn,") || strings.Contains(joined, "RULE-SET,geoip-cn,") {
		t.Errorf("expected CN rule-set dropped in all-traffic mode:\n%s", joined)
	}
	if !strings.Contains(joined, "IP-CIDR,127.0.0.0/8,DIRECT") {
		t.Errorf("expected private IP-CIDR rule preserved:\n%s", joined)
	}
}

func TestBuildClientConfigIPv6SingBoxTUN(t *testing.T) {
	b := testBundle()
	b.Profile.TunStack = ""
	_, out, err := BuildClientConfig(b, BuildOptions{
		Kernel:    KernelSingBox,
		ProxyMode: ModeTUN,
		IPv6:      true,
	})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	addrs := singBoxTunAddresses(t, cfg)
	if !containsAddr(addrs, "fdfe:dcba:9876::1/126") {
		t.Errorf("tun addresses = %v, want IPv6 fdfe:dcba:9876::1/126", addrs)
	}
	if !containsAddr(addrs, "172.19.0.1/30") {
		t.Errorf("tun addresses = %v, want IPv4 172.19.0.1/30 preserved", addrs)
	}
}

func TestBuildClientConfigIPv6SingBoxDisabled(t *testing.T) {
	b := testBundle()
	b.Profile.TunStack = ""
	_, out, err := BuildClientConfig(b, BuildOptions{
		Kernel:    KernelSingBox,
		ProxyMode: ModeTUN,
		IPv6:      false,
	})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, a := range singBoxTunAddresses(t, cfg) {
		if strings.Contains(a, ":") {
			t.Errorf("tun address %q should not be IPv6 when IPv6 disabled", a)
		}
	}
}

func TestBuildClientConfigIPv6Mihomo(t *testing.T) {
	b := testBundle()
	_, out, err := BuildClientConfig(b, BuildOptions{
		Kernel:    KernelMihomo,
		ProxyMode: ModeTUN,
		IPv6:      true,
	})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if v, _ := cfg["ipv6"].(bool); !v {
		t.Errorf("ipv6 = %v, want true", cfg["ipv6"])
	}

	_, out2, err := BuildClientConfig(testBundle(), BuildOptions{Kernel: KernelMihomo, ProxyMode: ModeTUN, IPv6: false})
	if err != nil {
		t.Fatalf("BuildClientConfig: %v", err)
	}
	var cfg2 map[string]any
	if err := yaml.Unmarshal([]byte(out2), &cfg2); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if v, _ := cfg2["ipv6"].(bool); v {
		t.Errorf("ipv6 = %v, want false", cfg2["ipv6"])
	}
}

// singBoxTunAddresses returns the address list of the tun inbound.
func singBoxTunAddresses(t *testing.T, cfg map[string]any) []string {
	t.Helper()
	inbounds, _ := cfg["inbounds"].([]any)
	for _, raw := range inbounds {
		ib, ok := raw.(map[string]any)
		if !ok || ib["type"] != "tun" {
			continue
		}
		addrs, _ := ib["address"].([]any)
		out := make([]string, 0, len(addrs))
		for _, a := range addrs {
			if s, ok := a.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func containsAddr(addrs []string, want string) bool {
	for _, a := range addrs {
		if a == want {
			return true
		}
	}
	return false
}
