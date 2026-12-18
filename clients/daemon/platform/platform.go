// Package platform abstracts the small set of operating-system capabilities
// the J-Box desktop client needs: system proxy configuration, current Wi-Fi
// SSID discovery, per-user auto-start registration, elevation detection, and
// physical-NIC DNS discovery.
//
// The Windows implementation (hooks_windows.go) is the real one; every other
// platform gets a safe stub (hooks_other.go) so the shared controller logic
// stays unit-testable on macOS and Linux.
package platform

import "time"

// InstalledApp is a single installed desktop application discovered on the
// system, used to populate the per-app split picker. ProcessName is the
// executable name (e.g. "chrome.exe") the split rules match against.
type InstalledApp struct {
	Name        string `json:"name"`
	ProcessName string `json:"processName"`
	Path        string `json:"path,omitempty"`
}

// SystemHooks is the operating-system integration surface used by the
// client controller. Implementations must be safe for concurrent use.
type SystemHooks interface {
	// SetSystemProxy points the operating-system proxy at addr (for example
	// "127.0.0.1:7890") and installs bypass as the exclusion list. It saves
	// the user's pre-existing proxy settings first so ClearSystemProxy can
	// restore them (instead of blanking them).
	SetSystemProxy(addr, bypass string) error

	// ClearSystemProxy removes the proxy configuration previously installed
	// by SetSystemProxy, restoring the user's original settings when they
	// were captured.
	ClearSystemProxy() error

	// CurrentWiFiSSID returns the SSID of the currently associated Wi-Fi
	// network, or an empty string when no Wi-Fi network is connected.
	CurrentWiFiSSID() (string, error)

	// SetAutoStart registers (enable=true) or removes (enable=false) the
	// current-user auto-start entry named appName pointing at exePath.
	SetAutoStart(appName, exePath string, enable bool) error

	// IsAutoStartEnabled reports whether an auto-start entry named appName
	// exists for the current user.
	IsAutoStartEnabled(appName string) (bool, error)

	// IsElevated reports whether the current process holds administrator
	// privileges (Windows: UAC token elevation; Unix: euid == 0). TUN mode
	// needs it to install a virtual adapter.
	IsElevated() bool

	// SystemLocalDNS returns the physical NICs' real DNS servers, filtering
	// out loopback, TUN/Wintun/TAP virtual adapters and disconnected ones.
	SystemLocalDNS() []string

	// WaitTUNAdapterGone blocks until the named TUN/Wintun adapter is no
	// longer present, or timeout elapses. Used to avoid Wintun conflicts on
	// fast kernel reconnect / switch.
	WaitTUNAdapterGone(name string, timeout time.Duration)

	// CleanupStaleSystemProxy clears a leftover loopback system proxy
	// (ProxyEnable=1 + loopback ProxyServer) left behind by a crash or
	// power loss while no kernel is running.
	CleanupStaleSystemProxy()

	// ApplyNRPT installs a Windows Name Resolution Policy Table (NRPT) rule
	// that forces all DNS resolution through dnsAddr while the TUN is
	// active. It is a no-op on non-Windows platforms.
	ApplyNRPT(dnsAddr string) error

	// ClearNRPT removes the NRPT rule installed by ApplyNRPT. It is
	// idempotent and never returns an error for a missing rule.
	ClearNRPT() error

	// InstalledDesktopApps lists installed desktop applications for the
	// per-app split picker. It returns an empty slice on non-Windows.
	InstalledDesktopApps() []InstalledApp
}

// TUNAdapterName is the Wintun/TUN adapter name used by the proxy kernels on
// Windows. The controller waits for it to release after a TUN stop.
const TUNAdapterName = "Wintun"

// DefaultProxyBypass is the default exclusion list applied to the system
// proxy: loopback, the full RFC1918 private ranges (10/8, 172.16/12, 192.168/16)
// and <local>.
const DefaultProxyBypass = "localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;192.168.*;<local>"

// DefaultHooks returns the SystemHooks implementation for the current
// operating system.
func DefaultHooks() SystemHooks {
	return newSystemHooks()
}
