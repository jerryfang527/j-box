//go:build windows

package platform

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	// internetSettingsKey is the per-user WinINET proxy configuration key
	// (reg.exe form, HKCU-prefixed).
	internetSettingsKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	// internetSettingsSubKey is the same key in registry-package form.
	internetSettingsSubKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	// runKey is the per-user auto-start key.
	runKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

	// nrptPolicyKey is the Name Resolution Policy Table (NRPT) rule J-Box
	// installs while the TUN is active so all system DNS resolution goes
	// through the loopback resolver served by the proxy kernel.
	nrptPolicyKey = `SOFTWARE\Policies\Microsoft\Windows NT\DnsClient\DnsPolicyConfig\JBox-TUN`

	// appPathsKey lists per-application executable paths (subkey name == the
	// .exe name). Enumerated to discover installed desktop apps.
	appPathsKey = `Software\Microsoft\Windows\CurrentVersion\App Paths`

	// WinINET options used to make the system pick up the new proxy
	// settings immediately (and to refresh already-running browsers).
	internetOptionRefresh        = 37
	internetOptionSettingsChange = 39
)

var (
	wininetDll      = syscall.NewLazyDLL("wininet.dll")
	procInternetSet = wininetDll.NewProc("InternetSetOptionW")
)

// windowsHooks implements SystemHooks against the Windows registry, WinINET,
// iphlpapi and wlanapi.
type windowsHooks struct {
	mu sync.Mutex
	// savedOriginal records whether we captured the user's pre-J-Box proxy
	// settings so ClearSystemProxy can restore them (instead of blanking).
	savedOriginal bool
	origEnable    uint32
	origServer    string
	origOverride  string
	origAutoURL   string
}

func newSystemHooks() SystemHooks { return &windowsHooks{} }

// proxyState is a snapshot of the user's WinINET proxy settings.
type proxyState struct {
	enable   uint32
	server   string
	override string
	autoURL  string
}

// SetSystemProxy writes ProxyEnable/ProxyServer/ProxyOverride into the
// current user's WinINET settings, saving the user's original settings first
// (unless the current proxy is already our own loopback proxy), and notifies
// the system. AutoConfigURL is cleared so the manual proxy takes effect.
func (h *windowsHooks) SetSystemProxy(addr, bypass string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fmt.Errorf("platform: empty proxy address")
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	// Capture the user's original settings exactly once, and only when the
	// current proxy is not already a J-Box loopback proxy (so a crash that
	// left our own 127.0.0.1:<port> behind never becomes the "original").
	if !h.savedOriginal {
		if ps, err := readProxyState(); err == nil && !isLoopbackProxyServer(ps.server) {
			h.origEnable = ps.enable
			h.origServer = ps.server
			h.origOverride = ps.override
			h.origAutoURL = ps.autoURL
			h.savedOriginal = true
		}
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
	// Disable any PAC script so the manual proxy actually wins.
	_ = regSetString(internetSettingsKey, "AutoConfigURL", "")
	return notifyProxyChanged()
}

// ClearSystemProxy disables the system proxy and notifies the system. When a
// pre-J-Box configuration was captured it is restored (including PAC
// AutoConfigURL); otherwise the proxy is simply cleared.
func (h *windowsHooks) ClearSystemProxy() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.savedOriginal {
		if err := regSetDWORD(internetSettingsKey, "ProxyEnable", h.origEnable); err != nil {
			return err
		}
		_ = regSetString(internetSettingsKey, "ProxyServer", h.origServer)
		_ = regSetString(internetSettingsKey, "ProxyOverride", h.origOverride)
		_ = regSetString(internetSettingsKey, "AutoConfigURL", h.origAutoURL)
		h.savedOriginal = false
		return notifyProxyChanged()
	}
	if err := regSetDWORD(internetSettingsKey, "ProxyEnable", 0); err != nil {
		return err
	}
	// Non-fatal: the proxy is already disabled, so a failure to blank the
	// server string must not abort the cleanup.
	_ = regSetString(internetSettingsKey, "ProxyServer", "")
	return notifyProxyChanged()
}

// CleanupStaleSystemProxy clears a leftover loopback system proxy (from a
// crash / power loss). It only touches the registry when the current proxy
// points at a loopback address.
func (h *windowsHooks) CleanupStaleSystemProxy() {
	ps, err := readProxyState()
	if err != nil || ps.enable == 0 {
		return
	}
	if !isLoopbackProxyServer(ps.server) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.savedOriginal = false
	_ = regSetDWORD(internetSettingsKey, "ProxyEnable", 0)
	_ = regSetString(internetSettingsKey, "ProxyServer", "")
	_ = regSetString(internetSettingsKey, "ProxyOverride", "")
	_ = regSetString(internetSettingsKey, "AutoConfigURL", "")
	_ = notifyProxyChanged()
}

// IsElevated reports whether the current process holds an elevated UAC token.
func (h *windowsHooks) IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// CurrentWiFiSSID returns the SSID of the associated Wi-Fi network, probing
// wlanapi.dll first (zero console windows) and falling back to netsh.
func (h *windowsHooks) CurrentWiFiSSID() (string, error) {
	if ssid, ok := wlanCurrentSSID(); ok {
		return ssid, nil
	}
	out, err := runHidden("netsh", "wlan", "show", "interfaces")
	if err != nil {
		return "", fmt.Errorf("platform: netsh wlan show interfaces: %w", err)
	}
	return ParseNetshSSID(out), nil
}

// SystemLocalDNS returns the real DNS servers of active physical adapters.
func (h *windowsHooks) SystemLocalDNS() []string {
	var out []string
	seen := make(map[string]struct{})
	for _, a := range adapterAddresses() {
		if !isPhysicalAdapter(a) {
			continue
		}
		for dns := a.FirstDnsServerAddress; dns != nil; dns = dns.Next {
			ip := dns.Address.IP()
			if ip == nil {
				continue
			}
			s := ip.String()
			if _, dup := seen[s]; dup {
				continue
			}
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

// WaitTUNAdapterGone blocks until no adapter whose friendly name contains
// name remains, or timeout elapses.
func (h *windowsHooks) WaitTUNAdapterGone(name string, timeout time.Duration) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for adapterPresent(name) && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
	}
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

// --- registry helpers ---

// readProxyState reads the current WinINET proxy values via the registry
// package (locale-independent). Missing values default to empty/zero.
func readProxyState() (proxyState, error) {
	var ps proxyState
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsSubKey, registry.QUERY_VALUE)
	if err != nil {
		return ps, err
	}
	defer k.Close()
	if v, _, err := k.GetIntegerValue("ProxyEnable"); err == nil {
		ps.enable = uint32(v)
	}
	if v, _, err := k.GetStringValue("ProxyServer"); err == nil {
		ps.server = v
	}
	if v, _, err := k.GetStringValue("ProxyOverride"); err == nil {
		ps.override = v
	}
	if v, _, err := k.GetStringValue("AutoConfigURL"); err == nil {
		ps.autoURL = v
	}
	return ps, nil
}

// isLoopbackProxyServer reports whether a ProxyServer string points at a
// loopback address (e.g. "127.0.0.1:7890", "localhost:7890", "[::1]:7890").
func isLoopbackProxyServer(server string) bool {
	server = strings.TrimSpace(server)
	if server == "" {
		return false
	}
	// A ProxyServer string can list several servers separated by ';' or '='.
	hosts := strings.FieldsFunc(server, func(r rune) bool {
		return r == ';' || r == '=' || r == ' '
	})
	if len(hosts) == 0 {
		return false
	}
	for _, h := range hosts {
		host, _, err := net.SplitHostPort(strings.TrimSpace(h))
		if err != nil {
			host = strings.Trim(strings.TrimSpace(h), "[]")
		}
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	return true
}

// --- adapter enumeration (iphlpapi) ---

// adapterAddresses returns the raw adapter list from GetAdaptersAddresses.
func adapterAddresses() []*windows.IpAdapterAddresses {
	flags := uint32(windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST)
	var size uint32
	if err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, nil, &size); err != windows.ERROR_BUFFER_OVERFLOW {
		return nil
	}
	buf := make([]byte, size)
	if err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size); err != nil {
		return nil
	}
	var out []*windows.IpAdapterAddresses
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		out = append(out, a)
	}
	return out
}

// isPhysicalAdapter reports whether an adapter is a real, connected physical
// NIC (not loopback, not a TUN/Wintun/TAP virtual adapter, not disconnected).
func isPhysicalAdapter(a *windows.IpAdapterAddresses) bool {
	if a.OperStatus != windows.IfOperStatusUp {
		return false
	}
	switch a.IfType {
	case windows.IF_TYPE_SOFTWARE_LOOPBACK, windows.IF_TYPE_TUNNEL, windows.IF_TYPE_PPP:
		return false
	}
	friendly := strings.ToLower(windows.UTF16PtrToString(a.FriendlyName))
	desc := strings.ToLower(windows.UTF16PtrToString(a.Description))
	for _, marker := range []string{"wintun", "tap-", "tap ", "tun ", "open-box", "openbox", "sing-box", "singbox", "mihomo", "jbox", "j-box", "virtual"} {
		if strings.Contains(friendly, marker) || strings.Contains(desc, marker) {
			return false
		}
	}
	return true
}

// adapterPresent reports whether any adapter's friendly name contains name.
func adapterPresent(name string) bool {
	for _, a := range adapterAddresses() {
		friendly := strings.ToLower(windows.UTF16PtrToString(a.FriendlyName))
		if strings.Contains(friendly, name) {
			return true
		}
	}
	return false
}

// --- WLAN API (wlanapi.dll) ---

const (
	wlanClientVersion2              = 2
	wlanIntfOpcodeCurrentConnection = 7
	wlanInterfaceStateConnected     = 1
	// WLAN_CONNECTION_ATTRIBUTES.wlanAssociationAttributes is a DOT11_SSID at
	// offset 0x208 (uSSIDLength: ULONG at +0, ucSSID: 32 bytes at +4).
	wlanSSIDLengthOffset = 0x208
	wlanSSIDBytesOffset  = 0x20c
)

var (
	wlanapiDLL             = syscall.NewLazyDLL("wlanapi.dll")
	procWlanOpenHandle     = wlanapiDLL.NewProc("WlanOpenHandle")
	procWlanEnumInterfaces = wlanapiDLL.NewProc("WlanEnumInterfaces")
	procWlanQueryInterface = wlanapiDLL.NewProc("WlanQueryInterface")
	procWlanCloseHandle    = wlanapiDLL.NewProc("WlanCloseHandle")
	procWlanFreeMemory     = wlanapiDLL.NewProc("WlanFreeMemory")
)

// wlanInterfaceInfo mirrors WLAN_INTERFACE_INFO (532 bytes).
type wlanInterfaceInfo struct {
	InterfaceGuid        windows.GUID
	InterfaceDescription [256]uint16
	IsState              uint32
}

// wlanInterfaceInfoList mirrors the WLAN_INTERFACE_INFO_LIST header; the
// InterfaceInfo array follows it at offset 8.
type wlanInterfaceInfoList struct {
	NumberOfItems uint32
	Index         uint32
}

// wlanCurrentSSID returns the current SSID via wlanapi.dll. The bool is false
// when the API is unavailable or no interface is connected.
func wlanCurrentSSID() (string, bool) {
	var clientHandle uintptr
	var negotiated uint32
	r, _, _ := procWlanOpenHandle.Call(
		uintptr(wlanClientVersion2),
		0,
		uintptr(unsafe.Pointer(&negotiated)),
		uintptr(unsafe.Pointer(&clientHandle)),
	)
	if r != 0 || clientHandle == 0 {
		return "", false
	}
	defer procWlanCloseHandle.Call(clientHandle, 0)

	var ifaceList *wlanInterfaceInfoList
	r, _, _ = procWlanEnumInterfaces.Call(clientHandle, 0, uintptr(unsafe.Pointer(&ifaceList)))
	if r != 0 || ifaceList == nil {
		return "", false
	}
	defer procWlanFreeMemory.Call(uintptr(unsafe.Pointer(ifaceList)))

	n := int(ifaceList.NumberOfItems)
	if n <= 0 {
		return "", false
	}
	base := uintptr(unsafe.Pointer(ifaceList))
	infos := unsafe.Slice((*wlanInterfaceInfo)(unsafe.Pointer(base+8)), n)
	for i := 0; i < n; i++ {
		info := &infos[i]
		if info.IsState != wlanInterfaceStateConnected {
			continue
		}
		var dataSize uint32
		var dataPtr uintptr
		r, _, _ = procWlanQueryInterface.Call(
			clientHandle,
			uintptr(unsafe.Pointer(&info.InterfaceGuid)),
			uintptr(wlanIntfOpcodeCurrentConnection),
			0,
			uintptr(unsafe.Pointer(&dataSize)),
			uintptr(unsafe.Pointer(&dataPtr)),
			0,
		)
		if r != 0 || dataPtr == 0 || dataSize <= wlanSSIDBytesOffset {
			continue
		}
		ssid := readDot11SSID(dataPtr)
		procWlanFreeMemory.Call(dataPtr)
		if ssid != "" {
			return ssid, true
		}
	}
	return "", false
}

// readDot11SSID extracts the SSID from a WLAN_CONNECTION_ATTRIBUTES buffer.
func readDot11SSID(p uintptr) string {
	length := *(*uint32)(unsafe.Add(unsafe.Pointer(p), wlanSSIDLengthOffset))
	if length > 32 {
		length = 32
	}
	if length == 0 {
		return ""
	}
	b := unsafe.Slice((*byte)(unsafe.Add(unsafe.Pointer(p), wlanSSIDBytesOffset)), int(length))
	return string(b)
}

// --- WinINET / reg.exe helpers ---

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

// --- NRPT policy ---

// ApplyNRPT installs the J-Box NRPT rule that forces all DNS resolution
// through dnsAddr while the TUN is active. It requires an elevated token:
// the NRPT lives under HKLM policies and is only honoured when the DnsClient
// service reads it from there.
func (h *windowsHooks) ApplyNRPT(dnsAddr string) error {
	dnsAddr = strings.TrimSpace(dnsAddr)
	if dnsAddr == "" {
		return fmt.Errorf("platform: empty NRPT dns address")
	}
	if !h.IsElevated() {
		return errors.New("platform: NRPT requires administrator privileges")
	}
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, nrptPolicyKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("platform: create NRPT key: %w", err)
	}
	defer k.Close()
	if err := k.SetStringValue("Name", "."); err != nil {
		return fmt.Errorf("platform: set NRPT Name: %w", err)
	}
	if err := k.SetStringValue("GenericDNSServers", dnsAddr); err != nil {
		return fmt.Errorf("platform: set NRPT GenericDNSServers: %w", err)
	}
	if err := k.SetDWordValue("ConfigOptions", 8); err != nil {
		return fmt.Errorf("platform: set NRPT ConfigOptions: %w", err)
	}
	if err := k.SetDWordValue("Version", 2); err != nil {
		return fmt.Errorf("platform: set NRPT Version: %w", err)
	}
	return nil
}

// ClearNRPT removes the J-Box NRPT rule. A missing key is a silent no-op so
// the disconnect / self-heal path never fails on a clean machine.
func (h *windowsHooks) ClearNRPT() error {
	if err := registry.DeleteKey(registry.LOCAL_MACHINE, nrptPolicyKey); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("platform: delete NRPT key: %w", err)
	}
	return nil
}

// --- installed desktop apps ---

// InstalledDesktopApps enumerates installed desktop applications from three
// sources: HKLM/HKCU App Paths (authoritative .exe name + full path), the
// running process list, and Start Menu .lnk shortcuts. Results are de-duped
// by process name and sorted by display name.
func (h *windowsHooks) InstalledDesktopApps() []InstalledApp {
	seen := make(map[string]struct{})
	var out []InstalledApp
	add := func(a InstalledApp) {
		key := strings.ToLower(strings.TrimSpace(a.ProcessName))
		if key == "" {
			return
		}
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		if strings.TrimSpace(a.Name) == "" {
			a.Name = humanizeExeName(a.ProcessName)
		}
		out = append(out, a)
	}

	// 1. App Paths registry: subkey name is the exact .exe name, the default
	//    value is the full path.
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		k, err := registry.OpenKey(root, appPathsKey, registry.READ)
		if err != nil {
			continue
		}
		names, err := k.ReadSubKeyNames(0)
		_ = k.Close()
		if err != nil {
			continue
		}
		for _, n := range names {
			if !strings.HasSuffix(strings.ToLower(n), ".exe") {
				continue
			}
			path := ""
			if sk, err := registry.OpenKey(root, appPathsKey+`\`+n, registry.QUERY_VALUE); err == nil {
				if v, _, err := sk.GetStringValue(""); err == nil {
					path = v
				}
				_ = sk.Close()
			}
			add(InstalledApp{Name: humanizeExeName(n), ProcessName: n, Path: path})
		}
	}

	// 2. Running processes: exact .exe names (no full path).
	for _, exe := range runningProcessNames() {
		add(InstalledApp{Name: humanizeExeName(exe), ProcessName: exe})
	}

	// 3. Start Menu shortcuts: display name + best-effort process name.
	for _, lnk := range startMenuShortcuts() {
		base := strings.TrimSpace(strings.TrimSuffix(filepath.Base(lnk), filepath.Ext(lnk)))
		if base == "" {
			continue
		}
		add(InstalledApp{Name: base, ProcessName: base + ".exe"})
	}

	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// humanizeExeName derives a readable display name from an executable name.
func humanizeExeName(exe string) string {
	base := strings.TrimSpace(strings.TrimSuffix(strings.ToLower(exe), ".exe"))
	if base == "" {
		return strings.TrimSpace(exe)
	}
	return strings.ToUpper(base[:1]) + base[1:]
}

// runningProcessNames returns the image names of all running processes via a
// Toolhelp32 snapshot.
func runningProcessNames() []string {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snapshot)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var out []string
	for err := windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		name := strings.TrimSpace(windows.UTF16ToString(entry.ExeFile[:]))
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}

// startMenuShortcuts returns the paths of every .lnk file under the all-users
// and current-user Start Menu Programs directories.
func startMenuShortcuts() []string {
	var dirs []string
	if pd := os.Getenv("ProgramData"); pd != "" {
		dirs = append(dirs, filepath.Join(pd, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	if ad := os.Getenv("APPDATA"); ad != "" {
		dirs = append(dirs, filepath.Join(ad, "Microsoft", "Windows", "Start Menu", "Programs"))
	}
	var out []string
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if strings.EqualFold(filepath.Ext(path), ".lnk") {
				out = append(out, path)
			}
			return nil
		})
	}
	return out
}
