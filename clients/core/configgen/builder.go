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

// BuildOptions overrides bundle-derived settings when generating a config.
type BuildOptions struct {
	Kernel           string
	ProxyMode        string
	MixedPort        int
	ControllerAddr   string
	ControllerSecret string
	DirectDNSMode    string
	RulesetDir       string
}

// BuildClientConfig renders bundle with opts and returns the suggested file
// name and the config body.
func BuildClientConfig(bundle *collector.ClientSyncBundle, opts BuildOptions) (filename string, content string, err error) {
	if bundle == nil {
		return "", "", errors.New("configgen: nil bundle")
	}

	prof := bundle.Profile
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
	if opts.DirectDNSMode == engine.DNSModeSystem {
		prof.DirectDNS = engine.DNSModeSystem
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

// patchSingBoxClientConfig switches bundled rule-sets to local offline .srs files
// (eliminating startup CDN hangs), rewrites remaining remote URLs away from
// testingcf.jsdelivr.net, and enables cache_file persistence.
func patchSingBoxClientConfig(raw, rulesetDir string) string {
	raw = strings.ReplaceAll(raw, "https://testingcf.jsdelivr.net/", "https://fastly.jsdelivr.net/")
	var cfg map[string]any
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return raw
	}
	exp, _ := cfg["experimental"].(map[string]any)
	if exp == nil {
		exp = map[string]any{}
		cfg["experimental"] = exp
	}
	if _, ok := exp["cache_file"]; !ok {
		exp["cache_file"] = map[string]any{"enabled": true}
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

// patchMihomoClientConfig switches bundled rule-providers to local offline .mrs
// files so Mihomo starts instantly without waiting on external CDNs.
func patchMihomoClientConfig(raw, rulesetDir string) string {
	raw = strings.ReplaceAll(raw, "https://testingcf.jsdelivr.net/", "https://fastly.jsdelivr.net/")
	if rulesetDir == "" {
		return raw
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		return raw
	}
	rps, ok := cfg["rule-providers"].(map[string]any)
	if !ok {
		return raw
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
		return raw
	}
	b, err := yaml.Marshal(cfg)
	if err != nil {
		return raw
	}
	return string(b)
}
