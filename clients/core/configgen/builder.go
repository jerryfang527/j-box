// Package configgen renders a paired client's bundle into a runnable
// sing-box or mihomo configuration file.
package configgen

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"jbox/internal/collector"
	"jbox/internal/engine"
)

// Kernel identifiers.
const (
	KernelSingBox = "sing-box"
	KernelMihomo  = "mihomo"
)

// Proxy modes.
const (
	ModeSysProxy = "sysproxy"
	ModeTUN      = "tun"
)

// Defaults applied when the caller leaves fields unset.
const (
	DefaultMixedPort      = 7890
	DefaultControllerAddr = "127.0.0.1:19090"
	DefaultTunStack       = "system"
)

// Nameserver sets patched into every generated mihomo client config:
// DefaultNameservers bootstraps DoH hostnames, ProxyServerNameservers
// resolves proxy server domains (airport endpoints). Exposed so the
// controller can report the effective values to the UI.
var (
	DefaultNameservers     = []string{"223.5.5.5", "119.29.29.29"}
	ProxyServerNameservers = []string{"system", "223.5.5.5", "119.29.29.29"}
)

// BuildOptions overrides bundle-derived settings when generating a config.
type BuildOptions struct {
	Kernel           string
	ProxyMode        string
	MixedPort        int
	ControllerAddr   string
	ControllerSecret string
	DirectDNSMode    string
	// Optional per-client DNS overrides (empty/nil = keep the bundle value).
	DirectDNS string
	ProxyDNS  string
	FakeIP    *bool
	RulesetDir string
}

// BuildClientConfig renders bundle with opts and returns the suggested file
// name and the config body.
func BuildClientConfig(bundle *collector.ClientSyncBundle, opts BuildOptions) (filename string, content string, err error) {
	if bundle == nil {
		return "", "", errors.New("configgen: nil bundle")
	}

	prof := bundle.Profile
	if len(bundle.Selections) > 0 {
		mergedSel := map[string]string{}
		for k, v := range prof.Selections {
			mergedSel[k] = v
		}
		for k, v := range bundle.Selections {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				mergedSel[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		prof.Selections = mergedSel
	}
	prof.Kernel = opts.Kernel
	if opts.MixedPort > 0 {
		prof.MixedPort = opts.MixedPort
	} else if prof.MixedPort <= 0 {
		prof.MixedPort = DefaultMixedPort
	}
	if opts.ControllerAddr != "" {
		prof.ControllerAddr = opts.ControllerAddr
	} else if prof.ControllerAddr == "" {
		prof.ControllerAddr = DefaultControllerAddr
	}
	prof.ControllerSec = opts.ControllerSecret
	prof.TunEnable = opts.ProxyMode == ModeTUN
	if prof.TunEnable && prof.TunStack == "" {
		prof.TunStack = DefaultTunStack
	}
	if opts.DirectDNS != "" {
		prof.DirectDNS = strings.TrimSpace(opts.DirectDNS)
	} else if opts.DirectDNSMode == engine.DNSModeSystem {
		prof.DirectDNS = engine.DNSModeSystem
	}
	if opts.ProxyDNS != "" {
		prof.ProxyDNS = strings.TrimSpace(opts.ProxyDNS)
	}
	if opts.FakeIP != nil {
		prof.DNS.FakeIP = *opts.FakeIP
	}

	switch opts.Kernel {
	case KernelSingBox:
		out, err := engine.BuildSingBoxJSON(prof, bundle.Nodes, bundle.Groups)
		if err != nil {
			return "", "", fmt.Errorf("configgen: build sing-box: %w", err)
		}
		out = patchSingBoxClientConfig(out, opts.RulesetDir)
		return "sing-box.json", out, nil
	case KernelMihomo:
		out, err := engine.BuildMihomoYAML(prof, bundle.Nodes, bundle.Groups)
		if err != nil {
			return "", "", fmt.Errorf("configgen: build mihomo: %w", err)
		}
		out = patchMihomoClientConfig(out, opts.RulesetDir)
		return "mihomo.yaml", out, nil
	default:
		return "", "", fmt.Errorf("configgen: unsupported kernel %q", opts.Kernel)
	}
}

// Prefixes of the router-only AI probe scaffolding that must never leak
// into a client bundle: 16 dedicated inbounds plus 16 hidden selectors.
const (
	aiProbeInboundPrefix  = "ai-probe-in-"
	aiProbeMihomoPrefix   = "ai-probe-"
	aiProbeOutboundPrefix = "__AI_PROBE_"
)

// patchSingBoxClientConfig switches bundled rule-sets to local offline .srs files
// (eliminating startup CDN hangs), rewrites remaining remote URLs away from
// testingcf.jsdelivr.net, enables cache_file persistence, and strips the
// router-only AI probe inbounds/outbounds/rules.
func patchSingBoxClientConfig(raw, rulesetDir string) string {
	raw = strings.ReplaceAll(raw, "https://testingcf.jsdelivr.net/", "https://fastly.jsdelivr.net/")
	var cfg map[string]any
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return raw
	}
	stripSingBoxAIProbe(cfg)
	exp, _ := cfg["experimental"].(map[string]any)
	if exp == nil {
		exp = map[string]any{}
		cfg["experimental"] = exp
	}
	if _, ok := exp["cache_file"]; !ok {
		exp["cache_file"] = map[string]any{"enabled": true, "path": "sing-box-cache.db"}
	}
	if rulesetDir != "" {
		if route, ok := cfg["route"].(map[string]any); ok {
			if rsList, ok := route["rule_set"].([]any); ok {
				for i, item := range rsList {
					rs, ok := item.(map[string]any)
					if !ok {
						continue
					}
					tag, _ := rs["tag"].(string)
					if tag == "" {
						continue
					}
					localPath := filepath.Join(rulesetDir, tag+".srs")
					if fi, err := os.Stat(localPath); err == nil && !fi.IsDir() {
						rsList[i] = map[string]any{
							"type":   "local",
							"tag":    tag,
							"format": "binary",
							"path":   filepath.ToSlash(localPath),
						}
					}
				}
			}
		}
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return raw
	}
	return string(b)
}

// isAIProbeName reports whether a tag/name belongs to the router-only AI
// probe scaffolding. Mihomo names its listeners "ai-probe-<n>" while
// sing-box uses "ai-probe-in-<n>"; the broader prefix covers both.
func isAIProbeName(s string) bool {
	return strings.HasPrefix(s, aiProbeInboundPrefix) || strings.HasPrefix(s, aiProbeMihomoPrefix)
}

// isAIProbeOutboundName reports whether a tag/name is a hidden AI probe
// selector ("__AI_PROBE_<n>__").
func isAIProbeOutboundName(s string) bool {
	return strings.HasPrefix(s, aiProbeOutboundPrefix)
}

// stripSingBoxAIProbe removes the 16 ai-probe inbounds, their hidden
// __AI_PROBE_ outbounds and every routing rule bound to them.
func stripSingBoxAIProbe(cfg map[string]any) {
	if list, ok := cfg["inbounds"].([]any); ok {
		kept := make([]any, 0, len(list))
		for _, raw := range list {
			ib, ok := raw.(map[string]any)
			if ok {
				tag, _ := ib["tag"].(string)
				if isAIProbeName(tag) {
					continue
				}
			}
			kept = append(kept, raw)
		}
		cfg["inbounds"] = kept
	}
	if list, ok := cfg["outbounds"].([]any); ok {
		kept := make([]any, 0, len(list))
		for _, raw := range list {
			ob, ok := raw.(map[string]any)
			if ok {
				tag, _ := ob["tag"].(string)
				if isAIProbeOutboundName(tag) {
					continue
				}
			}
			kept = append(kept, raw)
		}
		cfg["outbounds"] = kept
	}
	route, ok := cfg["route"].(map[string]any)
	if !ok {
		return
	}
	rules, ok := route["rules"].([]any)
	if !ok {
		return
	}
	kept := make([]any, 0, len(rules))
	for _, raw := range rules {
		rule, ok := raw.(map[string]any)
		if ok && ruleReferencesAIProbe(rule) {
			continue
		}
		kept = append(kept, raw)
	}
	route["rules"] = kept
}

// ruleReferencesAIProbe reports whether a sing-box route rule binds to any
// ai-probe inbound. The "inbound" field may be a string or a list of strings.
func ruleReferencesAIProbe(rule map[string]any) bool {
	switch v := rule["inbound"].(type) {
	case string:
		return isAIProbeName(v)
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && isAIProbeName(s) {
				return true
			}
		}
	case []string:
		for _, s := range v {
			if isAIProbeName(s) {
				return true
			}
		}
	}
	return false
}

// stripMihomoAIProbe removes the 16 ai-probe listeners, their hidden
// __AI_PROBE_ proxy-groups and every rule line referencing them.
func stripMihomoAIProbe(cfg map[string]any) {
	if list, ok := cfg["listeners"].([]any); ok {
		kept := make([]any, 0, len(list))
		for _, raw := range list {
			l, ok := raw.(map[string]any)
			if ok {
				name, _ := l["name"].(string)
				if isAIProbeName(name) {
					continue
				}
			}
			kept = append(kept, raw)
		}
		cfg["listeners"] = kept
	}
	if list, ok := cfg["proxy-groups"].([]any); ok {
		kept := make([]any, 0, len(list))
		for _, raw := range list {
			g, ok := raw.(map[string]any)
			if ok {
				name, _ := g["name"].(string)
				if isAIProbeOutboundName(name) {
					continue
				}
			}
			kept = append(kept, raw)
		}
		cfg["proxy-groups"] = kept
	}
	if list, ok := cfg["rules"].([]any); ok {
		kept := make([]any, 0, len(list))
		for _, raw := range list {
			line, ok := raw.(string)
			if ok && (strings.Contains(line, aiProbeOutboundPrefix) || strings.Contains(line, aiProbeInboundPrefix)) {
				continue
			}
			kept = append(kept, raw)
		}
		cfg["rules"] = kept
	}
}

// patchMihomoClientConfig switches bundled rule-providers to local offline .mrs
// files so Mihomo starts instantly without waiting on external CDNs. It also
// strips the router-only AI probe listeners/groups/rules, and does so even
// when no ruleset directory is supplied.
func patchMihomoClientConfig(raw, rulesetDir string) string {
	raw = strings.ReplaceAll(raw, "https://testingcf.jsdelivr.net/", "https://fastly.jsdelivr.net/")
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		return raw
	}
	stripMihomoAIProbe(cfg)
	// Ensure Mihomo resolves proxy server hostnames (e.g. airport domains like
	// *.459292.xyz) and DoH bootstraps through direct/system DNS instead of
	// blocked overseas DoH servers.
	if dnsCfg, ok := cfg["dns"].(map[string]any); ok {
		dnsCfg["default-nameserver"] = []string{"223.5.5.5", "119.29.29.29"}
		dnsCfg["proxy-server-nameserver"] = []string{"223.5.5.5", "119.29.29.29"}
	}
	if rulesetDir == "" {
		b, err := yaml.Marshal(cfg)
		if err != nil {
			return raw
		}
		return string(b)
	}
	rps, ok := cfg["rule-providers"].(map[string]any)
	if !ok {
		b, err := yaml.Marshal(cfg)
		if err != nil {
			return raw
		}
		return string(b)
	}
	changed := false
	for tag, item := range rps {
		rp, ok := item.(map[string]any)
		if !ok {
			continue
		}
		localPath := filepath.Join(rulesetDir, tag+".mrs")
		if fi, err := os.Stat(localPath); err == nil && !fi.IsDir() {
			rp["type"] = "file"
			rp["path"] = filepath.ToSlash(localPath)
			delete(rp, "url")
			delete(rp, "interval")
			changed = true
		}
	}
	if !changed {
		b, err := yaml.Marshal(cfg)
		if err != nil {
			return raw
		}
		return string(b)
	}
	b, err := yaml.Marshal(cfg)
	if err != nil {
		return raw
	}
	return string(b)
}
