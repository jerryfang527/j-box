package engine

import (
	"encoding/json"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestBuildMihomoYAMLSnifferToggle(t *testing.T) {
	// Default: enabled
	p := DefaultProfile()
	if !p.SnifferEnabled() {
		t.Fatalf("expected DefaultProfile().SnifferEnabled() == true")
	}
	yml, err := BuildMihomoYAML(p, nil, nil)
	if err != nil {
		t.Fatalf("BuildMihomoYAML returned error: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(yml), &parsed); err != nil {
		t.Fatalf("generated YAML invalid: %v", err)
	}
	sniffer, ok := parsed["sniffer"].(map[string]any)
	if !ok {
		t.Fatalf("expected sniffer section in mihomo YAML")
	}
	for _, k := range []string{"enable", "force-dns-mapping", "parse-pure-ip", "override-destination"} {
		if v, ok := sniffer[k].(bool); !ok || !v {
			t.Errorf("expected sniffer.%s=true, got %#v", k, sniffer[k])
		}
	}
	sniffMap, ok := sniffer["sniff"].(map[string]any)
	if !ok {
		t.Fatalf("expected sniffer.sniff map")
	}
	for _, proto := range []string{"HTTP", "TLS", "QUIC"} {
		if _, ok := sniffMap[proto]; !ok {
			t.Errorf("expected sniffer.sniff.%s to be configured", proto)
		}
	}
	skipDst, ok := sniffer["skip-dst-address"].([]any)
	if !ok || len(skipDst) == 0 {
		t.Errorf("expected non-empty sniffer.skip-dst-address for LAN bypass")
	}

	// Disabled explicitly
	off := false
	p.Sniffer = &off
	ymlOff, err := BuildMihomoYAML(p, nil, nil)
	if err != nil {
		t.Fatalf("BuildMihomoYAML(sniffer=false) error: %v", err)
	}
	var parsedOff map[string]any
	if err := yaml.Unmarshal([]byte(ymlOff), &parsedOff); err != nil {
		t.Fatalf("generated YAML(sniffer=false) invalid: %v", err)
	}
	snifferOff, ok := parsedOff["sniffer"].(map[string]any)
	if !ok {
		t.Fatalf("expected sniffer section when disabled")
	}
	if v, ok := snifferOff["enable"].(bool); !ok || v {
		t.Errorf("expected sniffer.enable=false, got %#v", snifferOff["enable"])
	}
}

func TestBuildSingBoxJSONSnifferToggle(t *testing.T) {
	// Default: sniff action present
	p := DefaultProfile()
	js, err := BuildSingBoxJSON(p, nil, nil)
	if err != nil {
		t.Fatalf("BuildSingBoxJSON returned error: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(js), &cfg); err != nil {
		t.Fatalf("invalid sing-box JSON: %v", err)
	}
	route := cfg["route"].(map[string]any)
	rules := route["rules"].([]any)
	hasSniff := false
	hasHijack := false
	for _, r := range rules {
		rm := r.(map[string]any)
		if rm["action"] == "sniff" {
			hasSniff = true
		}
		if rm["action"] == "hijack-dns" && rm["protocol"] == "dns" {
			hasHijack = true
		}
	}
	if !hasSniff || !hasHijack {
		t.Fatalf("expected sniff and protocol=dns hijack-dns when sniffer=true (hasSniff=%v, hasHijack=%v)", hasSniff, hasHijack)
	}

	// Disabled explicitly: no sniff action, fallback to port 53 hijack-dns
	off := false
	p.Sniffer = &off
	jsOff, err := BuildSingBoxJSON(p, nil, nil)
	if err != nil {
		t.Fatalf("BuildSingBoxJSON(sniffer=false) error: %v", err)
	}
	var cfgOff map[string]any
	if err := json.Unmarshal([]byte(jsOff), &cfgOff); err != nil {
		t.Fatalf("invalid sing-box JSON(sniffer=false): %v", err)
	}
	rulesOff := cfgOff["route"].(map[string]any)["rules"].([]any)
	hasSniffOff := false
	hasPort53Hijack := false
	for _, r := range rulesOff {
		rm := r.(map[string]any)
		if rm["action"] == "sniff" {
			hasSniffOff = true
		}
		if rm["action"] == "hijack-dns" {
			if port, ok := rm["port"].(float64); ok && int(port) == 53 {
				hasPort53Hijack = true
			}
		}
	}
	if hasSniffOff {
		t.Errorf("expected no sniff action when sniffer=false")
	}
	if !hasPort53Hijack {
		t.Errorf("expected port=53 hijack-dns rule when sniffer=false")
	}
}
