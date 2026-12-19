// Package controller implements the J-Box client core state machine. It is
// shared by the desktop UI and the headless daemon: both drive the same
// store, runtime manager and platform hooks through this API.
package controller

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"jbox/clients/core/clashapi"
	"jbox/clients/core/configgen"
	"jbox/clients/core/dnsrewrite"
	"jbox/clients/core/runtime"
	"jbox/clients/core/store"
	"jbox/clients/core/syncclient"
	"jbox/clients/daemon/platform"
	"jbox/internal/collector"
)

// Sentinel errors returned by the controller.
var (
	// ErrNoActiveProfile is returned when an operation requires an active
	// server profile but none is selected.
	ErrNoActiveProfile = errors.New("controller: no active profile")

	// ErrConnectedCannotSync is returned when a profile sync is requested
	// while the client is connected (a sync would swap the live config).
	ErrConnectedCannotSync = errors.New("controller: cannot sync while connected")

	// ErrOfflineProfileCannotSync is returned when a user tries to sync a
	// profile that was imported from an offline backup file rather than paired
	// with a reachable J-Box server.
	ErrOfflineProfileCannotSync = errors.New("controller: offline imported profile cannot sync from server")
)

// Client connection states reported in Snapshot.State.
const (
	StateDisconnected = "disconnected"
	StateConnected    = "connected"
	StatePaused       = "paused"
)

// Snapshot is the JSON-serialisable view of the client state, shared with
// the UI and the IPC layer.
type Snapshot struct {
	State             string `json:"state"`
	Kernel            string `json:"kernel"`
	ProxyMode         string `json:"proxyMode"`
	PausedByWiFi      bool   `json:"pausedByWifi"`
	CurrentSSID       string `json:"currentSsid"`
	ActiveProfileID   string `json:"activeProfileId"`
	ActiveProfileName string `json:"activeProfileName"`
	PID               int    `json:"pid"`
	ConfigPath        string `json:"configPath"`
	LastError         string `json:"lastError"`
	MixedPort         int    `json:"mixedPort"`
	ControllerAddr    string `json:"controllerAddr"`
	IsElevated        bool   `json:"isElevated"`
	// SkippedNodes lists the nodes dropped by config sanitization during the
	// most recent successful config build (kept after disconnect so the UI
	// can still show why a node is missing).
	SkippedNodes []configgen.SkippedNode `json:"skippedNodes,omitempty"`
	// CurrentWiFiSSID mirrors CurrentSSID: the most recently probed Wi-Fi
	// SSID (served from cache; no system call per poll).
	CurrentWiFiSSID string `json:"currentWifiSsid,omitempty"`
}

// Controller aggregates the store, the sync client, the kernel runtime
// manager and the platform hooks into one state machine.
type Controller struct {
	workDir string
	st      *store.Store
	sc      *syncclient.Client
	rt      *runtime.Manager
	hooks   platform.SystemHooks

	mu           sync.Mutex
	connected    bool
	pausedByWiFi bool
	// currentSSID caches the most recent Wi-Fi SSID probe. Status() serves it
	// without touching the OS; EvaluateWiFiPause, RefreshWiFiSSID, the
	// network watcher and the connect flow refresh it.
	currentSSID string
	lastError   string
	rulesetDir  string
	// skippedNodes is the node list dropped by sanitization in the most
	// recent successful config build.
	skippedNodes []configgen.SkippedNode

	// runningMode is the proxy mode of the currently running kernel ("" when
	// disconnected). It drives TUN adapter release on stop/reconnect.
	runningMode string
	// lastNetworkReload is the wall time of the last network-change reload,
	// used to debounce rapid reloads.
	lastNetworkReload time.Time
	// googleCnServer is the loopback DNS rewrite server started when the
	// Google-CN rewrite preference is enabled. Its address is injected into
	// the generated config as BuildOptions.GoogleCnDNSAddr.
	googleCnServer *dnsrewrite.GoogleCnServer
}

// New creates a Controller. workDir is where generated kernel configs are
// written; st, rt and hooks must not be nil.
func New(workDir string, st *store.Store, rt *runtime.Manager, hooks platform.SystemHooks) *Controller {
	if hooks == nil {
		hooks = platform.DefaultHooks()
	}
	c := &Controller{
		workDir: workDir,
		st:      st,
		sc:      syncclient.New(30 * time.Second),
		rt:      rt,
		hooks:   hooks,
	}
	// Prime the SSID cache so the first status poll does not run empty.
	c.currentSSID = probeSSID(hooks)
	// Auto-recover from an unexpected kernel exit: restore the system proxy
	// and flip the state so the status API never reports a fake connection.
	rt.SetOnExit(c.onKernelExit)
	return c
}

// SetSyncClient replaces the HTTP client used for pairing and bundle
// downloads (tests point it at an httptest server).
func (c *Controller) SetSyncClient(sc *syncclient.Client) {
	if sc == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sc = sc
}

// SetRulesetDir configures a local directory containing offline .srs / .mrs
// rule-set files bundled alongside the client binary.
func (c *Controller) SetRulesetDir(dir string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rulesetDir = dir
}

// SetBinaryPaths registers the kernel executable paths with the runtime
// manager. Non-empty values override the corresponding kernel binary; empty
// values are ignored so callers can set just one of the two. This lets the
// desktop front-end point the daemon at bundled kernel binaries at runtime.
func (c *Controller) SetBinaryPaths(singBoxPath, mihomoPath string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if singBoxPath != "" {
		c.rt.SetBinary("sing-box", singBoxPath)
	}
	if mihomoPath != "" {
		c.rt.SetBinary("mihomo", mihomoPath)
	}
}

// ClearKernelCaches removes persisted sing-box/mihomo selector cache databases
// so newly synced, imported, or activated profile group definitions and router
// selections take effect immediately instead of being overridden by stale
// store_selected entries from an earlier config.
func (c *Controller) ClearKernelCaches() {
	if c.workDir == "" {
		return
	}
	for _, name := range []string{"sing-box-cache.db", "cache.db"} {
		_ = os.Remove(filepath.Join(c.workDir, name))
	}
}

// Connect generates the kernel config for the active profile, starts the
// kernel and (in sysproxy mode) points the system proxy at the local
// mixed port.
func (c *Controller) Connect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connectLocked(ctx)
}

// connectLocked connects using the currently persisted preferences; the
// caller must hold c.mu.
func (c *Controller) connectLocked(ctx context.Context) error {
	return c.connectWithPrefsLocked(ctx, c.st.GetPrefs())
}

// connectWithPrefsLocked performs the connect flow with an explicit preference
// set; the caller must hold c.mu. A switch passes its candidate prefs here so
// the new kernel/mode can be started before the switch is considered complete.
func (c *Controller) connectWithPrefsLocked(ctx context.Context, prefs store.Preferences) error {
	// TUN mode needs an elevated process to install a virtual adapter.
	if prefs.ProxyMode == store.ProxyModeTUN && !c.hooks.IsElevated() {
		return c.fail(errors.New("controller: TUN mode requires administrator privileges; run jbox-daemon as an elevated Windows service"))
	}

	// Release a previous TUN adapter before (re)starting so a fast reconnect
	// or kernel switch never hits a Wintun conflict.
	if c.runningMode == store.ProxyModeTUN {
		_ = c.rt.Stop()
		c.hooks.WaitTUNAdapterGone(platform.TUNAdapterName, 3*time.Second)
	}

	// Manage the Google-CN DNS rewrite server before building the config so
	// its loopback address can be injected as BuildOptions.GoogleCnDNSAddr.
	if err := c.syncGoogleCnServerLocked(prefs); err != nil {
		return c.fail(err)
	}

	name, content, skipped, err := c.buildConfigForPrefs(prefs)
	if err != nil {
		return c.fail(err)
	}
	if err := os.MkdirAll(c.workDir, 0o755); err != nil {
		return c.fail(fmt.Errorf("controller: create work dir: %w", err))
	}
	configPath := filepath.Join(c.workDir, name)
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		return c.fail(fmt.Errorf("controller: write config: %w", err))
	}

	// Block until the kernel's mixed port is actually accepting connections
	// before we touch the system proxy or report success.
	c.rt.SetReadyCheck(fmt.Sprintf("127.0.0.1:%d", prefs.MixedPort), 10*time.Second)
	if err := c.rt.Start(ctx, prefs.Kernel, configPath); err != nil {
		return c.fail(err)
	}

	if prefs.ProxyMode == store.ProxyModeSysProxy {
		addr := fmt.Sprintf("127.0.0.1:%d", prefs.MixedPort)
		if err := c.hooks.SetSystemProxy(addr, platform.DefaultProxyBypass); err != nil {
			// The kernel is up but the system proxy failed: roll back so
			// we never leave a half-connected client behind.
			_ = c.rt.Stop()
			return c.fail(fmt.Errorf("controller: set system proxy: %w", err))
		}
	} else if prefs.ProxyMode == store.ProxyModeTUN {
		// TUN mode: force Windows DNS resolution through the loopback
		// resolver served by the proxy kernel while the TUN is active.
		if err := c.hooks.ApplyNRPT(nrptDNSAddr); err != nil {
			_ = c.rt.Stop()
			return c.fail(fmt.Errorf("controller: apply NRPT: %w", err))
		}
	}

	c.connected = true
	c.runningMode = prefs.ProxyMode
	c.pausedByWiFi = false
	c.lastError = ""
	c.skippedNodes = skipped
	// Refresh the SSID cache on connect (a failed probe keeps the old value).
	c.currentSSID = probeSSID(c.hooks)
	return nil
}

// buildConfigForPrefs renders the kernel config for an arbitrary preference
// set without touching the runtime, proxy or persisted state. It backs both
// the live connect path and the pre-validation done before a mode/kernel
// switch, so an unbuildable candidate config is rejected before any mutation.
// The returned skipped list holds the nodes dropped by sanitization.
func (c *Controller) buildConfigForPrefs(prefs store.Preferences) (string, string, []configgen.SkippedNode, error) {
	profile, ok := c.st.ActiveProfile()
	if !ok {
		return "", "", nil, ErrNoActiveProfile
	}
	if profile.Bundle == nil {
		return "", "", nil, fmt.Errorf("controller: profile %q has no bundle, sync first", profile.ID)
	}
	res, err := configgen.BuildClientConfigWithReport(profile.Bundle, c.buildOptions(prefs))
	if err != nil {
		return "", "", nil, err
	}
	// Mirrors configgen's private clientConfigFilename.
	name := "sing-box.json"
	if prefs.Kernel == configgen.KernelMihomo {
		name = "mihomo.yaml"
	}
	return name, string(res.Data), res.SkippedNodes, nil
}

// buildOptions assembles the configgen.BuildOptions for a preference set,
// including the per-app split and Google-CN rewrite toggles. When the Google-CN
// rewrite server is running its loopback address is injected as
// GoogleCnDNSAddr so the generated config resolves those names through it.
// The caller must hold c.mu.
func (c *Controller) buildOptions(prefs store.Preferences) configgen.BuildOptions {
	opts := configgen.BuildOptions{
		Kernel:           prefs.Kernel,
		ProxyMode:        prefs.ProxyMode,
		MixedPort:        prefs.MixedPort,
		ControllerAddr:   prefs.ControllerAddr,
		ControllerSecret: prefs.ControllerSecret,
		DirectDNSMode:    prefs.DirectDNSMode,
		DirectDNS:        prefs.DirectDNS,
		ProxyDNS:         prefs.ProxyDNS,
		FakeIP:           prefs.FakeIP,
		RulesetDir:       c.rulesetDir,
		LocalDNS:         c.hooks.SystemLocalDNS(),
		IPv6:             prefs.IPv6,
		AllTraffic:       prefs.AllTraffic,
		DirectBypass:     prefs.DirectBypass,
		CustomRules:      prefs.CustomRules,
		AppsMode:         prefs.AppsMode,
		AppsList:         prefs.AppsList,
		GoogleCnRewrite:  prefs.GoogleCnRewrite,
		ChainProxies:     prefs.ChainProxies,
	}
	if prefs.GoogleCnRewrite && c.googleCnServer != nil {
		opts.GoogleCnDNSAddr = c.googleCnServer.Addr()
	}
	return opts
}

// syncGoogleCnServerLocked starts or stops the Google-CN DNS rewrite server to
// match prefs.GoogleCnRewrite. The caller must hold c.mu.
func (c *Controller) syncGoogleCnServerLocked(prefs store.Preferences) error {
	if !prefs.GoogleCnRewrite {
		c.stopGoogleCnServerLocked()
		return nil
	}
	if c.googleCnServer != nil {
		return nil // already serving
	}
	srv, err := dnsrewrite.Start(googleCnUpstreamDNS(c.hooks))
	if err != nil {
		return fmt.Errorf("controller: start google-cn dns rewrite: %w", err)
	}
	c.googleCnServer = srv
	return nil
}

// stopGoogleCnServerLocked stops the Google-CN DNS rewrite server (idempotent).
// The caller must hold c.mu.
func (c *Controller) stopGoogleCnServerLocked() {
	if c.googleCnServer != nil {
		_ = c.googleCnServer.Stop()
		c.googleCnServer = nil
	}
}

// googleCnUpstreamDNS picks the plain-UDP resolver the rewrite server forwards
// to: the first physical-NIC DNS server, falling back to the configgen default.
func googleCnUpstreamDNS(hooks platform.SystemHooks) string {
	if dns := hooks.SystemLocalDNS(); len(dns) > 0 && strings.TrimSpace(dns[0]) != "" {
		return dns[0]
	}
	if len(configgen.DefaultNameservers) > 0 {
		return configgen.DefaultNameservers[0]
	}
	return "223.5.5.5"
}

// nrptDNSAddr is the loopback resolver the Windows NRPT policy points at while
// the TUN is active: the proxy kernel's DNS server listens on loopback:53.
const nrptDNSAddr = "127.0.0.1"

// Disconnect stops the kernel and restores the system proxy settings.
func (c *Controller) Disconnect() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	wasTUN := c.runningMode == store.ProxyModeTUN
	var errs []error
	if err := c.hooks.ClearSystemProxy(); err != nil {
		errs = append(errs, fmt.Errorf("controller: clear system proxy: %w", err))
	}
	if err := c.hooks.ClearNRPT(); err != nil {
		errs = append(errs, fmt.Errorf("controller: clear NRPT: %w", err))
	}
	if err := c.rt.Stop(); err != nil {
		errs = append(errs, fmt.Errorf("controller: stop kernel: %w", err))
	}
	if wasTUN {
		c.hooks.WaitTUNAdapterGone(platform.TUNAdapterName, 3*time.Second)
	}
	c.stopGoogleCnServerLocked()
	c.connected = false
	c.runningMode = ""
	c.pausedByWiFi = false
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	c.lastError = ""
	return nil
}

// switchRuntimeLocked applies a candidate preference set to the running
// client. The caller holds c.mu. It pre-validates config generation before
// mutating anything, persists the candidate prefs, then (when connected)
// clears the old system proxy and starts the new kernel/mode. Any failure
// after prefs were persisted is rolled back into a clean disconnected state,
// so a failed switch can never leave "connected" with no usable kernel/proxy.
func (c *Controller) switchRuntimeLocked(ctx context.Context, oldPrefs, newPrefs store.Preferences) error {
	// Pre-validate: the new kernel/mode must render a config before we touch
	// prefs, the system proxy or the running kernel.
	if _, _, _, err := c.buildConfigForPrefs(newPrefs); err != nil {
		return c.fail(err)
	}
	// Persist the candidate prefs now; rolled back below if the live switch
	// fails. Disconnected switches stop here.
	if err := c.st.SavePrefs(newPrefs); err != nil {
		return fmt.Errorf("controller: save prefs: %w", err)
	}
	if !c.connected {
		return nil
	}
	// Drop the old system proxy before reconnecting: the new mode may not
	// want one, and a failed switch must never keep a stale proxy behind.
	if err := c.hooks.ClearSystemProxy(); err != nil {
		c.rollbackSwitchLocked(oldPrefs)
		return fmt.Errorf("controller: clear system proxy: %w", err)
	}
	if err := c.connectWithPrefsLocked(ctx, newPrefs); err != nil {
		c.rollbackSwitchLocked(oldPrefs)
		return err
	}
	return nil
}

// rollbackSwitchLocked restores the previous prefs and forces a clean,
// disconnected state after a failed live switch. ClearSystemProxy restores the
// user's original proxy settings. The caller holds c.mu.
func (c *Controller) rollbackSwitchLocked(oldPrefs store.Preferences) {
	if err := c.st.SavePrefs(oldPrefs); err != nil {
		c.lastError = fmt.Sprintf("controller: rollback prefs: %v", err)
	}
	_ = c.rt.Stop()
	_ = c.hooks.ClearSystemProxy()
	_ = c.hooks.ClearNRPT()
	c.stopGoogleCnServerLocked()
	c.connected = false
	c.runningMode = ""
	c.pausedByWiFi = false
}

// SwitchKernel validates and persists the kernel choice. When the client is
// running, the config is regenerated and the kernel is hot-swapped; a failed
// swap rolls the prefs back and disconnects cleanly.
func (c *Controller) SwitchKernel(ctx context.Context, kernel string) error {
	kernel = strings.TrimSpace(kernel)
	if kernel != store.KernelSingBox && kernel != store.KernelMihomo {
		return fmt.Errorf("controller: unsupported kernel %q", kernel)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	oldPrefs := c.st.GetPrefs()
	newPrefs := oldPrefs
	newPrefs.Kernel = kernel
	return c.switchRuntimeLocked(ctx, oldPrefs, newPrefs)
}

// SwitchProxyMode validates and persists the proxy mode. When the client is
// running, the old system proxy is cleared first and the client is reconnected
// with the new mode. TUN mode requires elevation and is rejected before any
// state is touched; a failed reconnect rolls back prefs and disconnects.
func (c *Controller) SwitchProxyMode(ctx context.Context, mode string) error {
	mode = strings.TrimSpace(mode)
	if mode != store.ProxyModeSysProxy && mode != store.ProxyModeTUN {
		return fmt.Errorf("controller: unsupported proxy mode %q", mode)
	}

	// TUN needs admin rights to install the virtual adapter. Reject before
	// locking or mutating anything: prefs, system proxy and state stay intact.
	if mode == store.ProxyModeTUN && !c.hooks.IsElevated() {
		return errors.New("TUN 透明代理需要管理员权限，请以管理员身份运行 J-Box")
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	oldPrefs := c.st.GetPrefs()
	newPrefs := oldPrefs
	newPrefs.ProxyMode = mode
	return c.switchRuntimeLocked(ctx, oldPrefs, newPrefs)
}

// normalizeGroupMode maps accepted group-mode spellings (including the
// aliases used by different kernels and UIs) to the canonical bundle type.
func normalizeGroupMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "selector", "select":
		return "selector", nil
	case "urltest", "url-test":
		return "urltest", nil
	case "fallback", "failover":
		return "fallback", nil
	case "loadbalance", "load-balance":
		return "loadbalance", nil
	}
	return "", fmt.Errorf("controller: unsupported group mode %q (want selector, urltest, fallback or loadbalance)", mode)
}

// GroupModes returns the active profile's bundle groups as a
// name -> canonical policy type map. Only groups present in this map are
// user-editable in the UI; routing-only groups are not.
func (c *Controller) GroupModes() map[string]string {
	modes := map[string]string{}
	profile, ok := c.st.ActiveProfile()
	if !ok || profile.Bundle == nil {
		return modes
	}
	for _, g := range profile.Bundle.Groups {
		if g.Name == "" {
			continue
		}
		if normalized, err := normalizeGroupMode(g.Type); err == nil {
			modes[g.Name] = normalized
		}
	}
	return modes
}

// UpdateGroupMode validates and persists the policy type of one group in the
// active profile's bundle. When the kernel is running, the client config is
// regenerated and the kernel hot-restarts so the change takes effect.
func (c *Controller) UpdateGroupMode(ctx context.Context, groupName, mode string) error {
	groupName = strings.TrimSpace(groupName)
	if groupName == "" {
		return fmt.Errorf("controller: group name is empty")
	}
	normalized, err := normalizeGroupMode(mode)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	profile, ok := c.st.ActiveProfile()
	if !ok {
		return ErrNoActiveProfile
	}
	if profile.Bundle == nil {
		return fmt.Errorf("controller: profile %q has no bundle, sync first", profile.ID)
	}
	found := false
	for i := range profile.Bundle.Groups {
		if profile.Bundle.Groups[i].Name == groupName {
			profile.Bundle.Groups[i].Type = normalized
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("controller: group %q not found in profile %q", groupName, profile.ID)
	}
	if err := c.st.UpsertProfile(profile); err != nil {
		return fmt.Errorf("controller: save profile: %w", err)
	}
	if c.rt.Status().State == runtime.StateRunning {
		// Regenerate the config and hot-restart the kernel; use a fresh
		// background context so a cancelled request cannot leave the
		// kernel half-restarted.
		return c.connectLocked(context.Background())
	}
	return nil
}

// DNSSettings is the JSON-serialisable DNS state shown by the UI: what the
// client is configured to resolve with, what the paired router's profile
// says, and the nameserver sets patched into generated mihomo configs.
type DNSSettings struct {
	Enabled                bool     `json:"enabled"` // the client DNS engine is always on
	DirectDNSMode          string   `json:"directDnsMode"`
	DirectDNS              string   `json:"directDns"` // per-client override, "" = follow the router
	ProxyDNS               string   `json:"proxyDns"`  // per-client override, "" = follow the router
	DefaultNameservers     []string `json:"defaultNameservers"`
	ProxyServerNameservers []string `json:"proxyServerNameservers"`
	FakeIP                 bool     `json:"fakeIp"`
	RouterDirectDNS        string   `json:"routerDirectDns"`
	RouterProxyDNS         string   `json:"routerProxyDns"`
}

// DNSSettings returns the effective DNS state of the client.
func (c *Controller) DNSSettings() DNSSettings {
	prefs := c.st.GetPrefs()
	out := DNSSettings{
		Enabled:                true,
		DirectDNSMode:          prefs.DirectDNSMode,
		DirectDNS:              prefs.DirectDNS,
		ProxyDNS:               prefs.ProxyDNS,
		DefaultNameservers:     append([]string{}, configgen.DefaultNameservers...),
		ProxyServerNameservers: append([]string{}, configgen.ProxyServerNameservers...),
		FakeIP:                 prefs.FakeIP != nil && *prefs.FakeIP,
	}
	if profile, ok := c.st.ActiveProfile(); ok && profile.Bundle != nil {
		out.RouterDirectDNS = profile.Bundle.Profile.DirectDNS
		out.RouterProxyDNS = profile.Bundle.Profile.ProxyDNS
	}
	return out
}

// UnlockSnapshots returns a deep copy of the active profile's node unlock
// badges keyed by node tag. It always returns a non-nil map, even when there
// is no active profile or the bundle carries no snapshots, so callers can
// range over it without nil checks.
func (c *Controller) UnlockSnapshots() map[string][]collector.NodeUnlockBadge {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string][]collector.NodeUnlockBadge{}
	profile, ok := c.st.ActiveProfile()
	if !ok || profile.Bundle == nil {
		return out
	}
	for tag, badges := range profile.Bundle.UnlockSnapshots {
		cp := make([]collector.NodeUnlockBadge, len(badges))
		copy(cp, badges)
		out[tag] = cp
	}
	return out
}

// UpdateDNSSettings validates and persists the per-client DNS overrides.
// When the kernel is running, the config is regenerated and the kernel
// hot-restarts so the change takes effect immediately.
func (c *Controller) UpdateDNSSettings(_ context.Context, directDNSMode, directDNS, proxyDNS string, fakeIP bool) error {
	directDNSMode = strings.TrimSpace(directDNSMode)
	switch directDNSMode {
	case "system", "router", "custom":
	default:
		return fmt.Errorf("controller: unsupported direct dns mode %q (want system, router or custom)", directDNSMode)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	prefs := c.st.GetPrefs()
	prefs.DirectDNSMode = directDNSMode
	prefs.DirectDNS = strings.TrimSpace(directDNS)
	// A non-custom mode (system/router/cn/dot) must not keep a stale custom
	// DirectDNS value: configgen would apply the leftover override and mask
	// the system resolver the user just switched back to.
	if directDNSMode != "custom" {
		prefs.DirectDNS = ""
	}
	prefs.ProxyDNS = strings.TrimSpace(proxyDNS)
	prefs.FakeIP = &fakeIP
	if err := c.st.SavePrefs(prefs); err != nil {
		return fmt.Errorf("controller: save prefs: %w", err)
	}
	if !c.connected {
		return nil
	}
	// Hot-reload the kernel with a fresh background context so a cancelled
	// request cannot leave the kernel half-restarted.
	return c.connectLocked(context.Background())
}

// PairAndSync pairs this device with a J-Box server, downloads the config
// bundle, stores the profile and makes it the active one.
func (c *Controller) PairAndSync(ctx context.Context, linkOrURL, pairingCode, deviceName, appVersion string) (*store.ServerProfile, error) {
	serverURL, routerID, err := syncclient.ParsePairLink(linkOrURL)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	sc := c.sc
	c.mu.Unlock()

	deviceID := newDeviceID()
	resp, err := sc.Pair(ctx, serverURL, syncclient.PairRequest{
		PairingCode: pairingCode,
		DeviceID:    deviceID,
		DeviceName:  deviceName,
		Platform:    platformName(),
		AppVersion:  appVersion,
	})
	if err != nil {
		return nil, err
	}
	if resp.DeviceID != "" {
		deviceID = resp.DeviceID
	}
	bundle, err := sc.FetchBundle(ctx, serverURL, resp.Token, deviceID)
	if err != nil {
		return nil, err
	}

	profile := store.ServerProfile{
		ID:         deviceID,
		Name:       firstNonEmpty(resp.RouterName, routerID, serverURL),
		ServerURL:  serverURL,
		DeviceID:   deviceID,
		DeviceName: deviceName,
		RouterID:   firstNonEmpty(resp.RouterID, routerID),
		RouterName: resp.RouterName,
		Token:      resp.Token,
		LastSyncAt: time.Now().Format(time.RFC3339),
		Bundle:     bundle,
	}
	if err := c.st.UpsertProfile(profile); err != nil {
		return nil, fmt.Errorf("controller: save profile: %w", err)
	}

	prefs := c.st.GetPrefs()
	prefs.ActiveProfileID = profile.ID
	if err := c.st.SavePrefs(prefs); err != nil {
		return nil, fmt.Errorf("controller: save prefs: %w", err)
	}
	c.ClearKernelCaches()
	return &profile, nil
}

// ImportBackup parses an offline J-Box backup JSON (from GET /api/jbox/backup
// on the router panel) or a raw ClientSyncBundle JSON, stores it as a local
// offline profile, and makes it the active profile.
func (c *Controller) ImportBackup(data []byte, name string) (*store.ServerProfile, error) {
	bundle, err := syncclient.ParseOfflineBundle(data)
	if err != nil {
		return nil, err
	}

	profileName := strings.TrimSpace(name)
	profileName = strings.TrimSuffix(profileName, ".json")
	profileName = strings.TrimSuffix(profileName, ".JSON")
	profileName = strings.TrimSpace(profileName)
	if profileName == "" {
		profileName = firstNonEmpty(bundle.RouterName, "离线配置")
	}

	profileID := "offline-" + randomHex(8)
	profile := store.ServerProfile{
		ID:         profileID,
		Name:       profileName,
		ServerURL:  "",
		RouterID:   firstNonEmpty(bundle.RouterID, "offline"),
		RouterName: profileName,
		LastSyncAt: firstNonEmpty(bundle.ExportedAt, time.Now().Format(time.RFC3339)),
		Bundle:     bundle,
	}
	if err := c.st.UpsertProfile(profile); err != nil {
		return nil, fmt.Errorf("controller: save profile: %w", err)
	}

	prefs := c.st.GetPrefs()
	prefs.ActiveProfileID = profile.ID
	if err := c.st.SavePrefs(prefs); err != nil {
		return nil, fmt.Errorf("controller: save prefs: %w", err)
	}
	c.ClearKernelCaches()
	return &profile, nil
}

// SyncProfile downloads the latest bundle for a profile and stores it.
// It fails with ErrConnectedCannotSync while the client is connected.
// A 401/403 server rejection is recorded in the profile's SyncError.
func (c *Controller) SyncProfile(ctx context.Context, profileID string) (*store.ServerProfile, error) {
	c.mu.Lock()
	if c.connected {
		c.mu.Unlock()
		return nil, ErrConnectedCannotSync
	}
	sc := c.sc
	c.mu.Unlock()

	profile, ok := c.st.GetProfile(profileID)
	if !ok {
		return nil, fmt.Errorf("controller: unknown profile %q", profileID)
	}
	if strings.TrimSpace(profile.ServerURL) == "" {
		return nil, ErrOfflineProfileCannotSync
	}

	bundle, err := sc.FetchBundle(ctx, profile.ServerURL, profile.Token, profile.DeviceID)
	if err != nil {
		if errors.Is(err, syncclient.ErrUnauthorized) || errors.Is(err, syncclient.ErrSyncDisabled) {
			profile.SyncError = err.Error()
			if saveErr := c.st.UpsertProfile(profile); saveErr != nil {
				return nil, fmt.Errorf("controller: save profile sync error: %w", saveErr)
			}
			return nil, err
		}
		return nil, err
	}

	profile.Bundle = bundle
	profile.SyncError = ""
	profile.LastSyncAt = time.Now().Format(time.RFC3339)
	if err := c.st.UpsertProfile(profile); err != nil {
		return nil, fmt.Errorf("controller: save profile: %w", err)
	}
	c.ClearKernelCaches()
	return &profile, nil
}

// SubscriptionItem is the JSON-serialisable view of one subscription inside a
// profile's bundle, including the traffic quota parsed from the airport's
// Subscription-Userinfo header.
type SubscriptionItem struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Enabled   bool   `json:"enabled"`
	NodeCount int    `json:"nodeCount"`
	UpdatedAt string `json:"updatedAt"`
	Upload    int64  `json:"upload"`
	Download  int64  `json:"download"`
	Total     int64  `json:"total"`
	Expire    int64  `json:"expire"`
}

// ImportSubscriptionURL downloads an airport subscription and stores it as a
// new standalone profile (SourceType "standalone"), activated for connect.
// It is refused while the client is connected because a swap of the live
// config would strand the running kernel.
func (c *Controller) ImportSubscriptionURL(ctx context.Context, name, rawURL string) (store.ServerProfile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.connected {
		return store.ServerProfile{}, errors.New("已连接：导入订阅前请先断开连接")
	}
	bundle, err := syncclient.ImportSubscriptionURL(ctx, name, rawURL, "")
	if err != nil {
		return store.ServerProfile{}, err
	}
	return c.activateStandaloneBundleLocked(bundle)
}

// ImportRawNodes builds a standalone profile from pasted node content.
func (c *Controller) ImportRawNodes(name, rawContent string) (store.ServerProfile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.connected {
		return store.ServerProfile{}, errors.New("已连接：导入节点前请先断开连接")
	}
	bundle, err := syncclient.ImportRawNodes(name, rawContent)
	if err != nil {
		return store.ServerProfile{}, err
	}
	return c.activateStandaloneBundleLocked(bundle)
}

// activateStandaloneBundleLocked stores an imported standalone bundle as a new
// profile and makes it the active one. The caller must hold c.mu.
func (c *Controller) activateStandaloneBundleLocked(bundle *collector.ClientSyncBundle) (store.ServerProfile, error) {
	if bundle == nil {
		return store.ServerProfile{}, errors.New("controller: nil bundle")
	}
	profile := store.ServerProfile{
		ID:         "standalone-" + randomHex(8),
		Name:       firstNonEmpty(bundle.RouterName, "独立订阅"),
		ServerURL:  "",
		RouterID:   firstNonEmpty(bundle.RouterID, store.SourceStandalone),
		RouterName: firstNonEmpty(bundle.RouterName, "独立订阅"),
		LastSyncAt: time.Now().Format(time.RFC3339),
		SourceType: store.SourceStandalone,
		Bundle:     bundle,
	}
	if err := c.st.UpsertProfile(profile); err != nil {
		return store.ServerProfile{}, fmt.Errorf("controller: save profile: %w", err)
	}
	prefs := c.st.GetPrefs()
	prefs.ActiveProfileID = profile.ID
	if err := c.st.SavePrefs(prefs); err != nil {
		return store.ServerProfile{}, fmt.Errorf("controller: save prefs: %w", err)
	}
	c.ClearKernelCaches()
	return profile, nil
}

// resolveProfileLocked returns the profile referenced by profileID, or the
// active profile when profileID is empty. The caller must hold c.mu.
func (c *Controller) resolveProfileLocked(profileID string) (store.ServerProfile, bool) {
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		return c.st.ActiveProfile()
	}
	return c.st.GetProfile(profileID)
}

// ListSubscriptions returns the subscriptions of the given profile (or the
// active profile when profileID is empty).
func (c *Controller) ListSubscriptions(profileID string) ([]SubscriptionItem, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	profile, ok := c.resolveProfileLocked(profileID)
	if !ok {
		if strings.TrimSpace(profileID) == "" {
			return nil, ErrNoActiveProfile
		}
		return nil, fmt.Errorf("controller: unknown profile %q", profileID)
	}
	if profile.Bundle == nil {
		return nil, fmt.Errorf("controller: profile %q has no bundle, sync first", profile.ID)
	}
	items := make([]SubscriptionItem, 0, len(profile.Bundle.Subscriptions))
	for _, sub := range profile.Bundle.Subscriptions {
		item := SubscriptionItem{
			ID:        sub.ID,
			Name:      sub.Name,
			URL:       sub.URL,
			Enabled:   sub.Enabled,
			NodeCount: sub.NodeCount,
			UpdatedAt: sub.UpdatedAt,
		}
		if usage, ok := syncclient.SubscriptionUsage(sub); ok {
			item.Upload = usage.Upload
			item.Download = usage.Download
			item.Total = usage.Total
			item.Expire = usage.Expire
		}
		items = append(items, item)
	}
	return items, nil
}

// ToggleSubscription flips a subscription's enabled flag and persists it.
func (c *Controller) ToggleSubscription(profileID, subID string, enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	profile, ok := c.resolveProfileLocked(profileID)
	if !ok {
		if strings.TrimSpace(profileID) == "" {
			return ErrNoActiveProfile
		}
		return fmt.Errorf("controller: unknown profile %q", profileID)
	}
	if profile.Bundle == nil {
		return fmt.Errorf("controller: profile %q has no bundle, sync first", profile.ID)
	}
	found := false
	for i := range profile.Bundle.Subscriptions {
		if profile.Bundle.Subscriptions[i].ID == subID {
			profile.Bundle.Subscriptions[i].Enabled = enabled
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("controller: subscription %q not found in profile %q", subID, profile.ID)
	}
	if err := c.st.UpsertProfile(profile); err != nil {
		return fmt.Errorf("controller: save profile: %w", err)
	}
	return nil
}

// RefreshLocalSubscriptions re-pulls the profile's subscription(s) client-side.
// When connected the local mixed port is used as the fetch proxy; a refresh
// that pulled new nodes hot-restarts the kernel so they take effect.
func (c *Controller) RefreshLocalSubscriptions(ctx context.Context, profileID, subID string) (*syncclient.LocalRefreshReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	profile, ok := c.resolveProfileLocked(profileID)
	if !ok {
		if strings.TrimSpace(profileID) == "" {
			return nil, ErrNoActiveProfile
		}
		return nil, fmt.Errorf("controller: unknown profile %q", profileID)
	}
	if profile.Bundle == nil {
		return nil, fmt.Errorf("controller: profile %q has no bundle, sync first", profile.ID)
	}

	proxyURL := ""
	if c.connected {
		prefs := c.st.GetPrefs()
		proxyURL = fmt.Sprintf("http://127.0.0.1:%d", prefs.MixedPort)
	}

	newBundle, report, err := syncclient.RefreshLocalSubscriptions(ctx, profile.Bundle, subID, proxyURL)
	if err != nil {
		return nil, err
	}
	profile.Bundle = newBundle
	if err := c.st.UpsertProfile(profile); err != nil {
		return nil, fmt.Errorf("controller: save profile: %w", err)
	}

	// When connected and the refresh pulled new nodes, hot-restart the kernel
	// so the updated node set takes effect without a manual reconnect. Only
	// the active profile's live config is affected.
	if c.connected && report.UpdatedSubs > 0 {
		if prefs := c.st.GetPrefs(); prefs.ActiveProfileID == profile.ID {
			if err := c.connectLocked(context.Background()); err != nil {
				return report, err
			}
		}
	}
	return report, nil
}

// DiagnoseRoute simulates how the active profile's routing table handles
// target (a domain or IP) using the current preferences.
func (c *Controller) DiagnoseRoute(target string) (configgen.RouteEvalResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	profile, ok := c.st.ActiveProfile()
	if !ok {
		return configgen.RouteEvalResult{}, ErrNoActiveProfile
	}
	prefs := c.st.GetPrefs()
	return configgen.EvaluateRoute(profile.Bundle, c.buildOptions(prefs), target), nil
}

// InstalledDesktopApps returns the installed desktop applications discovered
// by the platform hooks (Windows-only; empty elsewhere).
func (c *Controller) InstalledDesktopApps() []platform.InstalledApp {
	return c.hooks.InstalledDesktopApps()
}

// EvaluateWiFiPause checks the current Wi-Fi SSID against the configured
// pause list: entering a paused network disconnects the client, leaving it
// reconnects automatically.
func (c *Controller) EvaluateWiFiPause(ctx context.Context) error {
	ssid, err := c.hooks.CurrentWiFiSSID()
	if err != nil {
		return fmt.Errorf("controller: read wifi ssid: %w", err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.currentSSID = ssid

	prefs := c.st.GetPrefs()
	if ssid == "" || !matchesAny(prefs.PauseWiFiSSIDs, ssid) {
		// Not (or no longer) on a paused network: resume if we were paused.
		if c.pausedByWiFi {
			c.pausedByWiFi = false
			if err := c.connectLocked(ctx); err != nil {
				c.pausedByWiFi = true
				return err
			}
		}
		return nil
	}

	// On a paused network: disconnect if we are currently connected.
	if c.connected {
		if err := c.hooks.ClearSystemProxy(); err != nil {
			return fmt.Errorf("controller: clear system proxy: %w", err)
		}
		if err := c.rt.Stop(); err != nil {
			return fmt.Errorf("controller: stop kernel: %w", err)
		}
		c.connected = false
	}
	c.pausedByWiFi = true
	return nil
}

// RefreshWiFiSSID probes the operating system for the current Wi-Fi SSID,
// updates the cache and returns it. A failed probe keeps the previous cached
// value and returns it.
func (c *Controller) RefreshWiFiSSID() string {
	ssid := probeSSID(c.hooks)
	c.mu.Lock()
	if ssid != "" || c.currentSSID == "" {
		c.currentSSID = ssid
	}
	out := c.currentSSID
	c.mu.Unlock()
	return out
}

// probeSSID reads the current SSID from the hooks, mapping errors to "".
func probeSSID(hooks platform.SystemHooks) string {
	ssid, err := hooks.CurrentWiFiSSID()
	if err != nil {
		return ""
	}
	return ssid
}

// ClashClient returns a Clash API client for the configured controller
// address and secret.
func (c *Controller) ClashClient() *clashapi.Client {
	prefs := c.st.GetPrefs()
	return clashapi.New(prefs.ControllerAddr, prefs.ControllerSecret)
}

// Status returns the current client snapshot.
func (c *Controller) Status() Snapshot {
	c.mu.Lock()
	connected := c.connected
	paused := c.pausedByWiFi
	ssid := c.currentSSID
	lastError := c.lastError
	isElevated := c.hooks.IsElevated()
	skipped := append([]configgen.SkippedNode(nil), c.skippedNodes...)
	c.mu.Unlock()

	prefs := c.st.GetPrefs()
	rtStatus := c.rt.Status()

	state := StateDisconnected
	switch {
	case paused:
		state = StatePaused
	case connected && (rtStatus.State == runtime.StateRunning || rtStatus.State == runtime.StateStarting):
		state = StateConnected
	}

	snap := Snapshot{
		State:           state,
		Kernel:          prefs.Kernel,
		ProxyMode:       prefs.ProxyMode,
		PausedByWiFi:    paused,
		CurrentSSID:     ssid,
		PID:             rtStatus.PID,
		ConfigPath:      rtStatus.ConfigPath,
		LastError:       lastError,
		IsElevated:      isElevated,
		MixedPort:       prefs.MixedPort,
		ControllerAddr:  prefs.ControllerAddr,
		SkippedNodes:    skipped,
		CurrentWiFiSSID: ssid,
	}
	if rtStatus.LastError != "" && snap.LastError == "" {
		snap.LastError = rtStatus.LastError
	}
	if profile, ok := c.st.ActiveProfile(); ok {
		snap.ActiveProfileID = profile.ID
		snap.ActiveProfileName = profile.Name
	}
	return snap
}

// Logs returns the most recent kernel log lines (oldest first).
func (c *Controller) Logs(limit int) []string {
	return c.rt.Logs(limit)
}

// onKernelExit is the runtime manager's unexpected-exit callback. It runs
// outside c.mu's critical sections and acquires the lock itself.
func (c *Controller) onKernelExit(err error, unexpected bool) {
	if !unexpected {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	prefs := c.st.GetPrefs()
	if prefs.ProxyMode == store.ProxyModeSysProxy {
		_ = c.hooks.ClearSystemProxy()
	}
	_ = c.hooks.ClearNRPT()
	c.stopGoogleCnServerLocked()
	c.connected = false
	c.runningMode = ""
	c.lastError = fmt.Sprintf("kernel exited unexpectedly: %v", err)
}

// CleanupStaleSystemProxy clears a leftover loopback system proxy when no
// kernel is running (crash / power-loss recovery). Call at startup.
func (c *Controller) CleanupStaleSystemProxy() {
	st := c.rt.Status().State
	if st == runtime.StateRunning || st == runtime.StateStarting {
		return
	}
	c.hooks.CleanupStaleSystemProxy()
	// Also clear any stale NRPT rule left by a crashed TUN session so Windows
	// DNS resolution is never left pointing at a dead loopback resolver.
	c.mu.Lock()
	_ = c.hooks.ClearNRPT()
	c.stopGoogleCnServerLocked()
	c.mu.Unlock()
}

const (
	// networkWatchInterval is how often the background watcher re-samples the
	// physical network fingerprint.
	networkWatchInterval = 10 * time.Second
	// networkReloadDebounce collapses rapid network changes: at most one
	// config reload per this window.
	networkReloadDebounce = 3 * time.Second
)

// StartNetworkWatcher begins a background loop that re-samples the physical
// network fingerprint (local DNS servers + Wi-Fi SSID) and reloads the live
// config when it changes while connected. It detects suspend/resume via a
// wall-clock jump and debounces flapping interfaces.
func (c *Controller) StartNetworkWatcher(ctx context.Context) {
	go c.watchNetwork(ctx)
}

// autoRefreshTick is how often the background auto-refresh loop re-checks
// whether the configured interval has elapsed.
const autoRefreshTick = time.Minute

// StartAutoRefresh begins a background loop that periodically refreshes the
// active profile: standalone profiles re-pull their airport subscriptions
// client-side, router profiles re-sync from their server. The interval is
// prefs.AutoRefreshHours (0 = disabled). A last-refresh timestamp prevents
// duplicate refreshes within one interval.
func (c *Controller) StartAutoRefresh(ctx context.Context) {
	go c.autoRefreshLoop(ctx)
}

func (c *Controller) autoRefreshLoop(ctx context.Context) {
	ticker := time.NewTicker(autoRefreshTick)
	defer ticker.Stop()
	var lastRefresh time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		prefs := c.st.GetPrefs()
		if prefs.AutoRefreshHours <= 0 {
			continue
		}
		if interval := time.Duration(prefs.AutoRefreshHours) * time.Hour; time.Since(lastRefresh) < interval {
			continue
		}
		profile, ok := c.st.ActiveProfile()
		if !ok {
			lastRefresh = time.Now()
			continue
		}
		lastRefresh = time.Now()
		var err error
		switch profile.EffectiveSourceType() {
		case store.SourceStandalone:
			_, err = c.RefreshLocalSubscriptions(ctx, profile.ID, "")
		case store.SourceRouter:
			_, err = c.SyncProfile(ctx, profile.ID)
		}
		if err != nil {
			c.mu.Lock()
			c.lastError = fmt.Sprintf("controller: auto refresh: %v", err)
			c.mu.Unlock()
		}
	}
}

func (c *Controller) watchNetwork(ctx context.Context) {
	ticker := time.NewTicker(networkWatchInterval)
	defer ticker.Stop()
	fingerprint := c.networkFingerprint()
	lastWall := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := time.Now()
		// A wall-clock jump forward (or backward) means the machine slept and
		// woke: the network almost certainly changed under it.
		jumped := now.Sub(lastWall) > networkWatchInterval*3 || now.Before(lastWall)
		lastWall = now
		next := c.networkFingerprint()
		if next == fingerprint && !jumped {
			continue
		}
		fingerprint = next
		c.reloadOnNetworkChange(ctx)
	}
}

// networkFingerprint summarises the physical network identity used to detect
// real changes (DNS server list + Wi-Fi SSID).
func (c *Controller) networkFingerprint() string {
	dns := c.hooks.SystemLocalDNS()
	ssid := probeSSID(c.hooks)
	c.mu.Lock()
	c.currentSSID = ssid
	c.mu.Unlock()
	return strings.Join(dns, ",") + "|" + ssid
}

// reloadOnNetworkChange regenerates and restarts the live config, debounced
// so a flapping interface does not cause a reload storm.
func (c *Controller) reloadOnNetworkChange(ctx context.Context) {
	c.mu.Lock()
	if !c.connected {
		c.mu.Unlock()
		return
	}
	if time.Since(c.lastNetworkReload) < networkReloadDebounce {
		c.mu.Unlock()
		return
	}
	c.lastNetworkReload = time.Now()
	c.mu.Unlock()

	// Small settle window so a flapping interface stabilises first.
	select {
	case <-ctx.Done():
		return
	case <-time.After(1 * time.Second):
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected {
		return
	}
	_ = c.connectLocked(ctx)
}

// fail records err as the last error and returns it.
func (c *Controller) fail(err error) error {
	c.lastError = err.Error()
	return err
}

// matchesAny reports whether value equals any of the entries (case
// insensitive, whitespace trimmed).
func matchesAny(entries []string, value string) bool {
	value = strings.TrimSpace(value)
	for _, e := range entries {
		if strings.EqualFold(strings.TrimSpace(e), value) {
			return true
		}
	}
	return false
}

// firstNonEmpty returns the first non-empty argument.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// platformName returns the current platform identifier sent to the server.
func platformName() string { return goruntime.GOOS }

// newDeviceID returns a random per-device identifier.
func newDeviceID() string {
	return "cli-" + randomHex(12)
}

// randomHex returns n random bytes hex-encoded.
func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand never fails on supported platforms; fall back to a
		// timestamp so the caller still gets a unique-ish identifier.
		return hex.EncodeToString([]byte(time.Now().Format("20060102150405.000000000")))[:2*n]
	}
	return hex.EncodeToString(buf)
}

// MarshalSnapshot is a small helper used by the IPC layer.
func MarshalSnapshot(s Snapshot) ([]byte, error) {
	return json.Marshal(s)
}
