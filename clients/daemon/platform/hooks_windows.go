//go:build windows

package platform

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

const (
	// internetSettingsKey is the per-user WinINET proxy configuration key.
	internetSettingsKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	// runKey is the per-user auto-start key.
	runKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

	// WinINET options used to make the system pick up the new proxy
	// settings immediately (and to refresh already-running browsers).
	internetOptionRefresh        = 37
	internetOptionSettingsChange = 39
)

var (
	wininetDll      = syscall.NewLazyDLL("wininet.dll")
	procInternetSet = wininetDll.NewProc("InternetSetOptionW")
)

// windowsHooks implements SystemHooks against the Windows registry and
// netsh.
type windowsHooks struct{}

func newSystemHooks() SystemHooks { return &windowsHooks{} }

// SetSystemProxy writes ProxyEnable/ProxyServer/ProxyOverride into the
// current user's WinINET settings and notifies the system.
func (h *windowsHooks) SetSystemProxy(addr, bypass string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fmt.Errorf("platform: empty proxy address")
	}
	if err := regSetDWORD(internetSettingsKey, "ProxyEnable", 1); err != nil {
		return err
	}
	if err := regSetString(internetSettingsKey, "ProxyServer", addr); err != nil {
		return err
	}
	if strings.TrimSpace(bypass) == "" {
		bypass = DefaultProxyBypass
	}
	if err := regSetString(internetSettingsKey, "ProxyOverride", bypass); err != nil {
		return err
	}
	return notifyProxyChanged()
}

// ClearSystemProxy disables the system proxy and notifies the system.
// It also blanks ProxyServer so a "quit and clear everything" leaves no
// stale proxy address behind in the WinINET settings.
func (h *windowsHooks) ClearSystemProxy() error {
	if err := regSetDWORD(internetSettingsKey, "ProxyEnable", 0); err != nil {
		return err
	}
	// Non-fatal: the proxy is already disabled, so a failure to blank the
	// server string must not abort the cleanup.
	_ = regSetString(internetSettingsKey, "ProxyServer", "")
	return notifyProxyChanged()
}

// CurrentWiFiSSID returns the SSID of the associated Wi-Fi network.
func (h *windowsHooks) CurrentWiFiSSID() (string, error) {
	out, err := runHidden("netsh", "wlan", "show", "interfaces")
	if err != nil {
		return "", fmt.Errorf("platform: netsh wlan show interfaces: %w", err)
	}
	return ParseNetshSSID(out), nil
}

// SetAutoStart adds or removes the HKCU Run entry for appName.
func (h *windowsHooks) SetAutoStart(appName, exePath string, enable bool) error {
	appName = strings.TrimSpace(appName)
	if appName == "" {
		return fmt.Errorf("platform: empty auto-start name")
	}
	if !enable {
		exists, err := h.IsAutoStartEnabled(appName)
		if err != nil {
			return err
		}
		if !exists {
			return nil
		}
		if _, err := runHidden("reg", "delete", runKey, "/v", appName, "/f"); err != nil {
			return fmt.Errorf("platform: delete auto-start %q: %w", appName, err)
		}
		return nil
	}
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		return fmt.Errorf("platform: empty auto-start path")
	}
	if _, err := runHidden("reg", "add", runKey, "/v", appName, "/t", "REG_SZ", "/d", exePath, "/f"); err != nil {
		return fmt.Errorf("platform: add auto-start %q: %w", appName, err)
	}
	return nil
}

// IsAutoStartEnabled reports whether the HKCU Run entry exists.
func (h *windowsHooks) IsAutoStartEnabled(appName string) (bool, error) {
	appName = strings.TrimSpace(appName)
	if appName == "" {
		return false, fmt.Errorf("platform: empty auto-start name")
	}
	// The Run key is enumerated as a whole: reg.exe error texts are
	// localised, so exit codes and value names are the only reliable
	// signals across language packs.
	out, err := runHidden("reg", "query", runKey)
	if err != nil {
		if isExitError(err) {
			// Key missing (or inaccessible): nothing is registered.
			return false, nil
		}
		return false, fmt.Errorf("platform: query auto-start key: %w", err)
	}
	for _, name := range parseRegValueNames(out) {
		if strings.EqualFold(name, appName) {
			return true, nil
		}
	}
	return false, nil
}

// notifyProxyChanged tells WinINET (and therefore browsers) that the proxy
// settings changed.
func notifyProxyChanged() error {
	// InternetSetOptionW returns BOOL: non-zero on success, 0 on failure.
	// LazyProc.Call always returns a non-nil syscall.Errno(0) on Windows.
	if r1, _, err := procInternetSet.Call(0, internetOptionSettingsChange, 0, 0); r1 == 0 {
		return fmt.Errorf("platform: InternetSetOptionW(settings changed): %w", err)
	}
	if r1, _, err := procInternetSet.Call(0, internetOptionRefresh, 0, 0); r1 == 0 {
		return fmt.Errorf("platform: InternetSetOptionW(refresh): %w", err)
	}
	return nil
}

// regSetString writes a REG_SZ value.
func regSetString(key, name, value string) error {
	if _, err := runHidden("reg", "add", key, "/v", name, "/t", "REG_SZ", "/d", value, "/f"); err != nil {
		return fmt.Errorf("platform: reg add %s\\%s: %w", key, name, err)
	}
	return nil
}

// regSetDWORD writes a REG_DWORD value.
func regSetDWORD(key, name string, value uint32) error {
	d := strconv.FormatUint(uint64(value), 10)
	if _, err := runHidden("reg", "add", key, "/v", name, "/t", "REG_DWORD", "/d", d, "/f"); err != nil {
		return fmt.Errorf("platform: reg add %s\\%s: %w", key, name, err)
	}
	return nil
}

// parseRegValueNames extracts the value names listed by "reg query".
func parseRegValueNames(out string) []string {
	var names []string
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if !strings.HasPrefix(strings.ToUpper(fields[1]), "REG_") {
			continue
		}
		names = append(names, fields[0])
	}
	return names
}

// isExitError reports whether err comes from a non-zero process exit.
func isExitError(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee)
}

// runHidden executes a command with the console window hidden and returns
// its combined stdout/stderr.
func runHidden(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
