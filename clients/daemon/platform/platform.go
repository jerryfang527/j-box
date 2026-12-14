// Package platform abstracts the small set of operating-system capabilities
// the J-Box desktop client needs: system proxy configuration, current Wi-Fi
// SSID discovery, and per-user auto-start registration.
//
// The Windows implementation (hooks_windows.go) is the real one; every other
// platform gets a safe stub (hooks_other.go) so the shared controller logic
// stays unit-testable on macOS and Linux.
package platform

// SystemHooks is the operating-system integration surface used by the
// client controller. Implementations must be safe for concurrent use.
type SystemHooks interface {
	// SetSystemProxy points the operating-system proxy at addr (for example
	// "127.0.0.1:7890") and installs bypass as the exclusion list.
	SetSystemProxy(addr, bypass string) error

	// ClearSystemProxy removes any proxy configuration previously installed
	// by SetSystemProxy.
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
}

// DefaultProxyBypass is the default exclusion list applied to the system
// proxy: loopback, the RFC1918 ranges used by this LAN, and <local>.
const DefaultProxyBypass = "localhost;127.*;10.*;172.16.*;192.168.*;<local>"

// DefaultHooks returns the SystemHooks implementation for the current
// operating system.
func DefaultHooks() SystemHooks {
	return newSystemHooks()
}
