// Package configgen renders a paired client's bundle into a runnable
// sing-box or mihomo configuration file.
package configgen

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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
		out = patchSingBoxClientConfig(out)
		return "sing-box.json", out, nil
	case KernelMihomo:
		out, err := engine.BuildMihomoYAML(prof, bundle.Nodes, bundle.Groups)
		if err != nil {
			return "", "", fmt.Errorf("configgen: build mihomo: %w", err)
		}
		out = strings.ReplaceAll(out, "https://testingcf.jsdelivr.net/", "https://fastly.jsdelivr.net/")
		return "mihomo.yaml", out, nil
	default:
		return "", "", fmt.Errorf("configgen: unsupported kernel %q", opts.Kernel)
	}
}

// patchSingBoxClientConfig switches rule-set URLs away from testingcf.jsdelivr.net
// (frequently TLS-poisoned on domestic direct links) and enables cache_file so
// downloaded rule-sets persist across restarts.
func patchSingBoxClientConfig(raw string) string {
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
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return raw
	}
	return string(b)
}
