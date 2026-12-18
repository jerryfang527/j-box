//go:build !windows

package platform

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// stubHooks is the non-Windows SystemHooks implementation. It keeps the
// requested state in memory so the shared controller logic behaves the same
// way on macOS and Linux, without touching the real system configuration.
//
// The real system proxy / auto-start integration only exists on Windows;
// on other platforms the desktop shell is expected to drive the proxy
// through other means.
type stubHooks struct {
	mu          sync.Mutex
	proxyAddr   string
	proxyBypass string
	autoStart   map[string]string
}

func newSystemHooks() SystemHooks {
	return &stubHooks{autoStart: map[string]string{}}
}

// SetSystemProxy records the requested proxy configuration in memory.
func (h *stubHooks) SetSystemProxy(addr, bypass string) error {
	if addr == "" {
		return fmt.Errorf("platform: empty proxy address")
	}
	if bypass == "" {
		bypass = DefaultProxyBypass
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.proxyAddr = addr
	h.proxyBypass = bypass
	return nil
}

// ClearSystemProxy drops the in-memory proxy configuration.
func (h *stubHooks) ClearSystemProxy() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.proxyAddr = ""
	h.proxyBypass = ""
	return nil
}

// CurrentWiFiSSID reports no Wi-Fi network: the stub has no way to query
// the system, so it reports an empty SSID without an error.
func (h *stubHooks) CurrentWiFiSSID() (string, error) {
	return "", nil
}

// SetAutoStart records or removes the in-memory auto-start entry.
func (h *stubHooks) SetAutoStart(appName, exePath string, enable bool) error {
	if appName == "" {
		return fmt.Errorf("platform: empty auto-start name")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if enable {
		if exePath == "" {
			return fmt.Errorf("platform: empty auto-start path")
		}
		h.autoStart[appName] = exePath
		return nil
	}
	delete(h.autoStart, appName)
	return nil
}

// IsAutoStartEnabled reports whether the in-memory auto-start entry exists.
func (h *stubHooks) IsAutoStartEnabled(appName string) (bool, error) {
	if appName == "" {
		return false, fmt.Errorf("platform: empty auto-start name")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.autoStart[appName]
	return ok, nil
}

// IsElevated reports whether the process runs as root on non-Windows.
func (h *stubHooks) IsElevated() bool {
	return os.Geteuid() == 0
}

// SystemLocalDNS returns no DNS servers: the stub has no physical NIC to
// query, so the configgen falls back to its defaults.
func (h *stubHooks) SystemLocalDNS() []string {
	return nil
}

// WaitTUNAdapterGone is a no-op on non-Windows: there is no Wintun adapter.
func (h *stubHooks) WaitTUNAdapterGone(_ string, _ time.Duration) {}

// CleanupStaleSystemProxy is a no-op on non-Windows.
func (h *stubHooks) CleanupStaleSystemProxy() {}

// ApplyNRPT is a no-op on non-Windows: the NRPT policy is a Windows-only
// mechanism and the desktop shell drives proxy/DNS integration elsewhere.
func (h *stubHooks) ApplyNRPT(_ string) error { return nil }

// ClearNRPT is a no-op on non-Windows.
func (h *stubHooks) ClearNRPT() error { return nil }

// InstalledDesktopApps returns no apps on non-Windows: the per-app split
// picker is a Windows-only feature.
func (h *stubHooks) InstalledDesktopApps() []InstalledApp { return nil }
