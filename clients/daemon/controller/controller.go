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
	"jbox/clients/core/runtime"
	"jbox/clients/core/store"
	"jbox/clients/core/syncclient"
	"jbox/clients/daemon/platform"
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
	currentSSID  string
	lastError    string
	rulesetDir   string
}

// New creates a Controller. workDir is where generated kernel configs are
// written; st, rt and hooks must not be nil.
func New(workDir string, st *store.Store, rt *runtime.Manager, hooks platform.SystemHooks) *Controller {
	if hooks == nil {
		hooks = platform.DefaultHooks()
	}
	return &Controller{
		workDir: workDir,
		st:      st,
		sc:      syncclient.New(30 * time.Second),
		rt:      rt,
		hooks:   hooks,
	}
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

// Store exposes the underlying store.
func (c *Controller) Store() *store.Store { return c.st }

// WorkDir returns the directory generated configs are written to.
func (c *Controller) WorkDir() string { return c.workDir }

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

// connectLocked performs the connect flow; the caller must hold c.mu.
func (c *Controller) connectLocked(ctx context.Context) error {
	prefs := c.st.GetPrefs()
	profile, ok := c.st.ActiveProfile()
	if !ok {
		return c.fail(ErrNoActiveProfile)
	}
	if profile.Bundle == nil {
		return c.fail(fmt.Errorf("controller: profile %q has no bundle, sync first", profile.ID))
	}

	name, content, err := configgen.BuildClientConfig(profile.Bundle, configgen.BuildOptions{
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
	})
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
	}

	c.connected = true
	c.pausedByWiFi = false
	c.lastError = ""
	return nil
}

// Disconnect stops the kernel and restores the system proxy settings.
func (c *Controller) Disconnect() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	var errs []error
	if err := c.hooks.ClearSystemProxy(); err != nil {
		errs = append(errs, fmt.Errorf("controller: clear system proxy: %w", err))
	}
	if err := c.rt.Stop(); err != nil {
		errs = append(errs, fmt.Errorf("controller: stop kernel: %w", err))
	}
	c.connected = false
	c.pausedByWiFi = false
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	c.lastError = ""
	return nil
}

// SwitchKernel validates and persists the kernel choice. When the client is
// running, the config is regenerated and the kernel is hot-swapped.
func (c *Controller) SwitchKernel(ctx context.Context, kernel string) error {
	kernel = strings.TrimSpace(kernel)
	if kernel != store.KernelSingBox && kernel != store.KernelMihomo {
		return fmt.Errorf("controller: unsupported kernel %q", kernel)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	prefs := c.st.GetPrefs()
	prefs.Kernel = kernel
	if err := c.st.SavePrefs(prefs); err != nil {
		return fmt.Errorf("controller: save prefs: %w", err)
	}
	if !c.connected {
		return nil
	}
	// Regenerate the config for the new kernel and restart it.
	return c.connectLocked(ctx)
}

// SwitchProxyMode validates and persists the proxy mode. When the client
// is running, the old system proxy is cleared first and the client is
// reconnected with the new mode.
func (c *Controller) SwitchProxyMode(ctx context.Context, mode string) error {
	mode = strings.TrimSpace(mode)
	if mode != store.ProxyModeSysProxy && mode != store.ProxyModeTUN {
		return fmt.Errorf("controller: unsupported proxy mode %q", mode)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	prefs := c.st.GetPrefs()
	prefs.ProxyMode = mode
	if err := c.st.SavePrefs(prefs); err != nil {
		return fmt.Errorf("controller: save prefs: %w", err)
	}
	if !c.connected {
		return nil
	}
	// Drop the old system proxy before re-connecting: the new mode may
	// not want a system proxy at all.
	if err := c.hooks.ClearSystemProxy(); err != nil {
		return fmt.Errorf("controller: clear system proxy: %w", err)
	}
	return c.connectLocked(ctx)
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
	c.mu.Unlock()

	prefs := c.st.GetPrefs()
	rtStatus := c.rt.Status()

	state := StateDisconnected
	switch {
	case paused:
		state = StatePaused
	case connected:
		state = StateConnected
	}

	snap := Snapshot{
		State:          state,
		Kernel:         prefs.Kernel,
		ProxyMode:      prefs.ProxyMode,
		PausedByWiFi:   paused,
		CurrentSSID:    ssid,
		PID:            rtStatus.PID,
		ConfigPath:     rtStatus.ConfigPath,
		LastError:      lastError,
		MixedPort:      prefs.MixedPort,
		ControllerAddr: prefs.ControllerAddr,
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
