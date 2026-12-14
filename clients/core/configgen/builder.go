// Package configgen renders a paired client's bundle into a runnable
// sing-box or mihomo configuration file.
package configgen

import (
	"errors"
	"fmt"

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
	if opts.DirectDNSMode != "" {
		prof.DirectDNS = opts.DirectDNSMode
	}

	switch opts.Kernel {
	case KernelSingBox:
		out, err := engine.BuildSingBoxJSON(prof, bundle.Nodes, bundle.Groups)
		if err != nil {
			return "", "", fmt.Errorf("configgen: build sing-box: %w", err)
		}
		return "sing-box.json", out, nil
	case KernelMihomo:
		out, err := engine.BuildMihomoYAML(prof, bundle.Nodes, bundle.Groups)
		if err != nil {
			return "", "", fmt.Errorf("configgen: build mihomo: %w", err)
		}
		return "mihomo.yaml", out, nil
	default:
		return "", "", fmt.Errorf("configgen: unsupported kernel %q", opts.Kernel)
	}
}
