package controller

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"jbox/clients/core/runtime"
	"jbox/clients/core/store"
	"jbox/clients/daemon/platform"
	"jbox/internal/collector"
)

// --- mock platform hooks ---

type mockHooks struct {
	mu           sync.Mutex
	proxyAddr    string
	proxyBypass  string
	autoStart    map[string]string
	ssid         string
	ssidCalls    int
	setCalls     int
	clearCalls   int
	elevated     bool
	dnsServers   []string
	dnsCalls     int
	cleanupCalls int
	nrptAddr     string
	nrptCalls    int
	nrptClear    int
	apps         []platform.InstalledApp
}

func newMockHooks(ssid string) *mockHooks {
	return &mockHooks{autoStart: map[string]string{}, ssid: ssid, elevated: true}
}

func (m *mockHooks) SetSystemProxy(addr, bypass string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.proxyAddr = addr
	m.proxyBypass = bypass
	m.setCalls++
	return nil
}

func (m *mockHooks) ClearSystemProxy() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.proxyAddr = ""
	m.proxyBypass = ""
	m.clearCalls++
	return nil
}

func (m *mockHooks) CurrentWiFiSSID() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ssidCalls++
	return m.ssid, nil
}

func (m *mockHooks) ssidCallCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ssidCalls
}

func (m *mockHooks) SetAutoStart(appName, exePath string, enable bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if enable {
		m.autoStart[appName] = exePath
	} else {
		delete(m.autoStart, appName)
	}
	return nil
}

func (m *mockHooks) IsAutoStartEnabled(appName string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.autoStart[appName]
	return ok, nil
}

func (m *mockHooks) setSSID(ssid string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ssid = ssid
}

func (m *mockHooks) proxy() (string, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.proxyAddr, m.proxyBypass
}

func (m *mockHooks) IsElevated() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.elevated
}

func (m *mockHooks) setElevated(v bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.elevated = v
}

func (m *mockHooks) SystemLocalDNS() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dnsCalls++
	return append([]string{}, m.dnsServers...)
}

func (m *mockHooks) WaitTUNAdapterGone(string, time.Duration) {}

func (m *mockHooks) CleanupStaleSystemProxy() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cleanupCalls++
}

func (m *mockHooks) ApplyNRPT(dnsAddr string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nrptAddr = dnsAddr
	m.nrptCalls++
	return nil
}

func (m *mockHooks) ClearNRPT() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nrptClear++
	m.nrptAddr = ""
	return nil
}

func (m *mockHooks) InstalledDesktopApps() []platform.InstalledApp {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]platform.InstalledApp{}, m.apps...)
}

func (m *mockHooks) nrptState() (string, int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nrptAddr, m.nrptCalls, m.nrptClear
}

func (m *mockHooks) cleanupCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cleanupCalls
}

func (m *mockHooks) dnsCallCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dnsCalls
}

// --- fake J-Box server ---

type fakeServer struct {
	*httptest.Server
	mu       sync.Mutex
	token    string
	bundle   []byte
	pairCode string
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	fs := &fakeServer{token: "test-token", pairCode: "1234"}

	fs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		token := fs.token
		bundle := fs.bundle
		fs.mu.Unlock()

		switch {
		case r.URL.Path == "/api/jbox/client-sync/pair" && r.Method == http.MethodPost:
			var req struct {
				PairingCode string `json:"pairingCode"`
				DeviceID    string `json:"deviceId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":            true,
				"token":         token,
				"routerId":      "router-1",
				"routerName":    "Test Router",
				"deviceId":      req.DeviceID,
				"schemaVersion": 1,
			})
		case r.URL.Path == "/api/jbox/client-sync/bundle" && r.Method == http.MethodGet:
			if r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(bundle)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(fs.Close)
	return fs
}

func (f *fakeServer) setBundle(b []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bundle = b
}

// --- helpers ---

func newTestController(t *testing.T, hooks platform.SystemHooks) (*Controller, *store.Store) {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	// The fake kernel is this test binary re-executed with JBOX_FAKE_KERNEL=1
	// (see TestMain). It binds the default mixed port so the controller's
	// ready check succeeds.
	t.Setenv("JBOX_FAKE_KERNEL", "1")
	rt := runtime.New(dataDir, map[string]string{
		store.KernelSingBox: os.Args[0],
		store.KernelMihomo:  os.Args[0],
	})
	ctrl := New(dataDir, st, rt, hooks)
	return ctrl, st
}

func mustPair(t *testing.T, ctrl *Controller, fs *fakeServer) *store.ServerProfile {
	t.Helper()
	profile, err := ctrl.PairAndSync(context.Background(), fs.URL, "1234", "test-device", "0.0.1")
	if err != nil {
		t.Fatalf("PairAndSync: %v", err)
	}
	return profile
}

func testBundleJSON(t *testing.T) []byte {
	t.Helper()
	bundle := map[string]any{
		"schemaVersion": 1,
		"routerId":      "router-1",
		"routerName":    "Test Router",
		"profile": map[string]any{
			"kernel":         "sing-box",
			"controllerAddr": "127.0.0.1:19090",
			"mixedPort":      7890,
			"tunEnable":      false,
			"directDns":      "system",
		},
		"nodes":  []any{},
		"groups": []any{},
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		t.Fatalf("marshal bundle: %v", err)
	}
	return data
}

// bundleWithNodesJSON returns a bundle (same shape as testBundleJSON) that
// carries the given node objects.
func bundleWithNodesJSON(t *testing.T, nodes ...map[string]any) []byte {
	t.Helper()
	bundle := map[string]any{
		"schemaVersion": 1,
		"routerId":      "router-1",
		"routerName":    "Test Router",
		"profile": map[string]any{
			"kernel":         "sing-box",
			"controllerAddr": "127.0.0.1:19090",
			"mixedPort":      7890,
			"tunEnable":      false,
			"directDns":      "system",
		},
		"nodes":  nodes,
		"groups": []any{},
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		t.Fatalf("marshal bundle: %v", err)
	}
	return data
}

// --- tests ---

func TestPairAndSyncStoresAndActivatesProfile(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	hooks := newMockHooks("HomeNet")
	ctrl, st := newTestController(t, hooks)

	profile := mustPair(t, ctrl, fs)
	if profile.Token != "test-token" {
		t.Errorf("token = %q, want test-token", profile.Token)
	}
	if profile.RouterName != "Test Router" {
		t.Errorf("routerName = %q, want Test Router", profile.RouterName)
	}
	if profile.Bundle == nil {
		t.Fatalf("bundle not stored on profile")
	}

	prefs := st.GetPrefs()
	if prefs.ActiveProfileID != profile.ID {
		t.Errorf("activeProfileId = %q, want %q", prefs.ActiveProfileID, profile.ID)
	}
	stored, ok := st.GetProfile(profile.ID)
	if !ok {
		t.Fatalf("profile %q not persisted", profile.ID)
	}
	if stored.Token != "test-token" {
		t.Errorf("persisted token = %q", stored.Token)
	}
}

func TestPairAndSyncRejectsBadLink(t *testing.T) {
	ctrl, _ := newTestController(t, newMockHooks(""))
	if _, err := ctrl.PairAndSync(context.Background(), "not-a-url", "1234", "dev", "1"); err == nil {
		t.Fatalf("expected error for invalid pair link")
	}
}

func TestConnectAppliesSystemProxyAndDisconnectRestores(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	hooks := newMockHooks("HomeNet")
	ctrl, _ := newTestController(t, hooks)
	mustPair(t, ctrl, fs)

	ctx := context.Background()
	if err := ctrl.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	addr, bypass := hooks.proxy()
	if addr != "127.0.0.1:7890" {
		t.Errorf("system proxy addr = %q, want 127.0.0.1:7890", addr)
	}
	if bypass != platform.DefaultProxyBypass {
		t.Errorf("bypass = %q, want %q", bypass, platform.DefaultProxyBypass)
	}
	snap := ctrl.Status()
	if snap.State != StateConnected {
		t.Errorf("state = %q, want %q", snap.State, StateConnected)
	}
	if snap.ActiveProfileID == "" {
		t.Errorf("expected active profile in snapshot")
	}

	if err := ctrl.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	addr, _ = hooks.proxy()
	if addr != "" {
		t.Errorf("system proxy not cleared: %q", addr)
	}
	if snap := ctrl.Status(); snap.State != StateDisconnected {
		t.Errorf("state = %q, want %q", snap.State, StateDisconnected)
	}
}

func TestConnectWithoutActiveProfileFails(t *testing.T) {
	ctrl, _ := newTestController(t, newMockHooks(""))
	err := ctrl.Connect(context.Background())
	if err == nil {
		t.Fatalf("expected error without active profile")
	}
	if !strings.Contains(err.Error(), "no active profile") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestSyncProfileRefusesWhileConnected(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	ctrl, _ := newTestController(t, newMockHooks("HomeNet"))
	profile := mustPair(t, ctrl, fs)

	if err := ctrl.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	_, err := ctrl.SyncProfile(context.Background(), profile.ID)
	if err == nil {
		t.Fatalf("expected ErrConnectedCannotSync")
	}
	if err != ErrConnectedCannotSync {
		t.Errorf("err = %v, want ErrConnectedCannotSync", err)
	}
}

func TestSyncProfileUpdatesBundleWhenDisconnected(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	ctrl, st := newTestController(t, newMockHooks("HomeNet"))
	profile := mustPair(t, ctrl, fs)

	// Server now serves an updated bundle.
	updated := testBundleJSON(t)
	updated = append(updated[:len(updated)-1], []byte(`,"routerName":"Renamed"}`)...)
	fs.setBundle(updated)

	got, err := ctrl.SyncProfile(context.Background(), profile.ID)
	if err != nil {
		t.Fatalf("SyncProfile: %v", err)
	}
	if got.Bundle == nil || got.Bundle.RouterName != "Renamed" {
		t.Errorf("bundle not updated: %#v", got.Bundle)
	}
	if got.LastSyncAt == "" {
		t.Errorf("expected lastSyncAt to be set")
	}
	stored, _ := st.GetProfile(profile.ID)
	if stored.Bundle == nil || stored.Bundle.RouterName != "Renamed" {
		t.Errorf("persisted bundle not updated")
	}
	if stored.SyncError != "" {
		t.Errorf("expected empty syncError, got %q", stored.SyncError)
	}
}

func TestSyncProfileRecordsSyncErrorOnUnauthorized(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	ctrl, st := newTestController(t, newMockHooks("HomeNet"))
	profile := mustPair(t, ctrl, fs)

	// Break the token so the server rejects the bundle request.
	fs.mu.Lock()
	fs.token = "wrong-token"
	fs.mu.Unlock()

	if _, err := ctrl.SyncProfile(context.Background(), profile.ID); err == nil {
		t.Fatalf("expected unauthorized error")
	}
	stored, _ := st.GetProfile(profile.ID)
	if stored.SyncError == "" {
		t.Errorf("expected syncError to be recorded")
	}
}

func TestWiFiPauseDisconnectsAndResumes(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	hooks := newMockHooks("HomeNet")
	ctrl, st := newTestController(t, hooks)
	mustPair(t, ctrl, fs)

	prefs := st.GetPrefs()
	prefs.PauseWiFiSSIDs = []string{"HomeNet"}
	if err := st.SavePrefs(prefs); err != nil {
		t.Fatalf("save prefs: %v", err)
	}

	ctx := context.Background()
	if err := ctrl.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	// Entering the paused network disconnects.
	if err := ctrl.EvaluateWiFiPause(ctx); err != nil {
		t.Fatalf("EvaluateWiFiPause: %v", err)
	}
	snap := ctrl.Status()
	if snap.State != StatePaused {
		t.Fatalf("state = %q, want %q", snap.State, StatePaused)
	}
	if !snap.PausedByWiFi {
		t.Errorf("expected pausedByWiFi to be set")
	}
	if addr, _ := hooks.proxy(); addr != "" {
		t.Errorf("system proxy should be cleared while paused, got %q", addr)
	}

	// Leaving the paused network resumes the connection.
	hooks.setSSID("OfficeNet")
	if err := ctrl.EvaluateWiFiPause(ctx); err != nil {
		t.Fatalf("EvaluateWiFiPause: %v", err)
	}
	snap = ctrl.Status()
	if snap.State != StateConnected {
		t.Fatalf("state = %q, want %q", snap.State, StateConnected)
	}
	if snap.PausedByWiFi {
		t.Errorf("expected pausedByWiFi to be cleared")
	}
	if snap.CurrentSSID != "OfficeNet" {
		t.Errorf("currentSsid = %q, want OfficeNet", snap.CurrentSSID)
	}
}

func TestSwitchKernelPersistsAndReconnects(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	hooks := newMockHooks("HomeNet")
	ctrl, st := newTestController(t, hooks)
	mustPair(t, ctrl, fs)

	ctx := context.Background()
	if err := ctrl.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if err := ctrl.SwitchKernel(ctx, store.KernelMihomo); err != nil {
		t.Fatalf("SwitchKernel: %v", err)
	}
	prefs := st.GetPrefs()
	if prefs.Kernel != store.KernelMihomo {
		t.Errorf("kernel = %q, want %q", prefs.Kernel, store.KernelMihomo)
	}
	if snap := ctrl.Status(); snap.State != StateConnected {
		t.Errorf("state = %q, want connected after kernel switch", snap.State)
	}
	if err := ctrl.SwitchKernel(ctx, "v2ray"); err == nil {
		t.Errorf("expected error for unsupported kernel")
	}
}

func TestSwitchProxyModePersistsAndReconnects(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	hooks := newMockHooks("HomeNet")
	ctrl, st := newTestController(t, hooks)
	mustPair(t, ctrl, fs)

	ctx := context.Background()
	if err := ctrl.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if err := ctrl.SwitchProxyMode(ctx, store.ProxyModeTUN); err != nil {
		t.Fatalf("SwitchProxyMode: %v", err)
	}
	prefs := st.GetPrefs()
	if prefs.ProxyMode != store.ProxyModeTUN {
		t.Errorf("proxyMode = %q, want %q", prefs.ProxyMode, store.ProxyModeTUN)
	}
	// TUN mode must not touch the system proxy.
	if addr, _ := hooks.proxy(); addr != "" {
		t.Errorf("system proxy should be empty in tun mode, got %q", addr)
	}
	if snap := ctrl.Status(); snap.State != StateConnected {
		t.Errorf("state = %q, want connected after mode switch", snap.State)
	}
	if err := ctrl.SwitchProxyMode(ctx, "socks"); err == nil {
		t.Errorf("expected error for unsupported proxy mode")
	}
}

func TestStatusAndLogs(t *testing.T) {
	ctrl, _ := newTestController(t, newMockHooks("HomeNet"))
	snap := ctrl.Status()
	if snap.State != StateDisconnected {
		t.Errorf("state = %q, want disconnected", snap.State)
	}
	if snap.MixedPort != store.DefaultMixedPort {
		t.Errorf("mixedPort = %d, want %d", snap.MixedPort, store.DefaultMixedPort)
	}
	if snap.ControllerAddr != store.DefaultControllerAddr {
		t.Errorf("controllerAddr = %q, want %q", snap.ControllerAddr, store.DefaultControllerAddr)
	}
	if logs := ctrl.Logs(10); len(logs) != 0 {
		t.Errorf("expected no logs, got %v", logs)
	}
	if ctrl.ClashClient() == nil {
		t.Errorf("expected a clash api client")
	}
}

func TestConnectSkipsBadNodesAndReportsThem(t *testing.T) {
	fs := newFakeServer(t)
	// One valid node, one with an unsupported protocol, one with a bad port.
	fs.setBundle(bundleWithNodesJSON(t,
		map[string]any{"id": "n1", "name": "good", "tag": "good", "protocol": "ss", "server": "1.2.3.4", "port": 8388,
			"extra": map[string]any{"cipher": "aes-128-gcm", "password": "pw"}},
		map[string]any{"id": "n2", "name": "badproto", "tag": "badproto", "protocol": "carrier-pigeon", "server": "1.2.3.4", "port": 8388},
		map[string]any{"id": "n3", "name": "badport", "tag": "badport", "protocol": "ss", "server": "1.2.3.4", "port": 99999,
			"extra": map[string]any{"cipher": "aes-128-gcm", "password": "pw"}},
	))
	hooks := newMockHooks("HomeNet")
	ctrl, _ := newTestController(t, hooks)
	mustPair(t, ctrl, fs)

	// Before connecting nothing has been skipped yet.
	if snap := ctrl.Status(); len(snap.SkippedNodes) != 0 {
		t.Errorf("skippedNodes before connect = %v, want empty", snap.SkippedNodes)
	}

	if err := ctrl.Connect(context.Background()); err != nil {
		t.Fatalf("Connect with bad nodes: %v", err)
	}
	if snap := ctrl.Status(); snap.State != StateConnected {
		t.Fatalf("state = %q, want connected", snap.State)
	}

	snap := ctrl.Status()
	got := map[string]string{}
	for _, n := range snap.SkippedNodes {
		got[n.Tag] = n.Reason
	}
	if len(got) != 2 {
		t.Fatalf("skippedNodes = %+v, want 2 entries", snap.SkippedNodes)
	}
	if got["badproto"] != "不支持的协议" {
		t.Errorf("badproto reason = %q, want 不支持的协议", got["badproto"])
	}
	if got["badport"] != "端口非法" {
		t.Errorf("badport reason = %q, want 端口非法", got["badport"])
	}

	// The generated kernel config must not reference the dropped nodes.
	data, err := os.ReadFile(filepath.Join(ctrl.workDir, "sing-box.json"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	for _, tag := range []string{"badproto", "badport"} {
		if strings.Contains(string(data), `"`+tag+`"`) {
			t.Errorf("config still references skipped node %q", tag)
		}
	}
	if !strings.Contains(string(data), `"good"`) {
		t.Errorf("config is missing the valid node")
	}

	// The caller must not be able to mutate the controller's copy via the
	// snapshot (Status returns a copy).
	snap.SkippedNodes[0].Tag = "mutated"
	if again := ctrl.Status(); again.SkippedNodes[0].Tag == "mutated" {
		t.Errorf("Status() returned the internal slice, not a copy")
	}

	// The last build result survives a disconnect.
	if err := ctrl.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if n := len(ctrl.Status().SkippedNodes); n != 2 {
		t.Errorf("skippedNodes after disconnect = %d, want 2", n)
	}
}

func TestStatusReportsCurrentWiFiSSID(t *testing.T) {
	hooks := newMockHooks("HomeNet")
	ctrl, _ := newTestController(t, hooks)
	// New() primes the cache at initialisation.
	snap := ctrl.Status()
	if snap.CurrentWiFiSSID != "HomeNet" || snap.CurrentSSID != "HomeNet" {
		t.Fatalf("currentWifiSsid = %q / currentSsid = %q, want HomeNet", snap.CurrentWiFiSSID, snap.CurrentSSID)
	}

	// Status() serves the cache: it must not issue a probe per call.
	before := hooks.ssidCallCount()
	for i := 0; i < 5; i++ {
		_ = ctrl.Status()
	}
	if after := hooks.ssidCallCount(); after != before {
		t.Errorf("Status() probed the OS: ssid calls %d -> %d", before, after)
	}

	// The background Wi-Fi patrol (EvaluateWiFiPause) refreshes the cache.
	hooks.setSSID("OfficeNet")
	if err := ctrl.EvaluateWiFiPause(context.Background()); err != nil {
		t.Fatalf("EvaluateWiFiPause: %v", err)
	}
	if got := ctrl.Status().CurrentWiFiSSID; got != "OfficeNet" {
		t.Errorf("currentWifiSsid after patrol = %q, want OfficeNet", got)
	}

	// On-demand refresh.
	hooks.setSSID("CafeWifi")
	if got := ctrl.RefreshWiFiSSID(); got != "CafeWifi" {
		t.Errorf("RefreshWiFiSSID = %q, want CafeWifi", got)
	}
	if got := ctrl.Status().CurrentWiFiSSID; got != "CafeWifi" {
		t.Errorf("currentWifiSsid after refresh = %q, want CafeWifi", got)
	}

	// A connect also refreshes the cache.
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	mustPair(t, ctrl, fs)
	hooks.setSSID("GymWifi")
	if err := ctrl.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if got := ctrl.Status().CurrentWiFiSSID; got != "GymWifi" {
		t.Errorf("currentWifiSsid after connect = %q, want GymWifi", got)
	}
	if err := ctrl.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}

	// JSON tags match the desktop contract.
	data, err := json.Marshal(ctrl.Status())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(data), `"currentWifiSsid":"GymWifi"`) {
		t.Errorf("missing currentWifiSsid tag: %s", data)
	}
}

func TestMarshalSnapshot(t *testing.T) {
	data, err := MarshalSnapshot(Snapshot{State: StateConnected})
	if err != nil {
		t.Fatalf("MarshalSnapshot: %v", err)
	}
	if !strings.Contains(string(data), `"state":"connected"`) {
		t.Errorf("unexpected json: %s", data)
	}
}

func TestControllerConcurrentStatus(t *testing.T) {
	ctrl, _ := newTestController(t, newMockHooks("HomeNet"))
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = ctrl.Status()
				_ = ctrl.Logs(5)
			}
		}()
	}
	wg.Wait()
}

func TestMain(m *testing.M) {
	if os.Getenv("JBOX_FAKE_KERNEL") == "1" {
		fakeKernelMain()
		return
	}
	os.Exit(m.Run())
}

// fakeKernelMain is the entry point of the re-executed test binary acting as
// a fake proxy kernel: it binds the mixed port (so the ready check passes),
// then stays alive until signaled.
func fakeKernelMain() {
	port := os.Getenv("JBOX_FAKE_PORT")
	if port == "" {
		port = "7890"
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err == nil {
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				_ = c.Close()
			}
		}()
	}
	if ms, err := strconv.Atoi(os.Getenv("JBOX_FAKE_EXIT_AFTER_MS")); err == nil && ms > 0 {
		time.Sleep(time.Duration(ms) * time.Millisecond)
		return
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	<-sig
}

func TestKernelCrashRestoresProxyAndState(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	hooks := newMockHooks("HomeNet")
	ctrl, _ := newTestController(t, hooks)
	mustPair(t, ctrl, fs)

	if err := ctrl.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if snap := ctrl.Status(); snap.State != StateConnected {
		t.Fatalf("state = %q, want connected", snap.State)
	}

	pid := ctrl.Status().PID
	if pid <= 0 {
		t.Fatalf("no kernel pid after connect")
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		t.Fatalf("find process: %v", err)
	}
	_ = p.Kill()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ctrl.Status().State == StateDisconnected {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	snap := ctrl.Status()
	if snap.State != StateDisconnected {
		t.Fatalf("state = %q, want disconnected after crash", snap.State)
	}
	if addr, _ := hooks.proxy(); addr != "" {
		t.Errorf("system proxy not restored after crash: %q", addr)
	}
	if snap.LastError == "" {
		t.Errorf("expected lastError after crash")
	}
}

func TestConnectTUNRequiresElevation(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	hooks := newMockHooks("HomeNet")
	hooks.setElevated(false)
	ctrl, st := newTestController(t, hooks)
	mustPair(t, ctrl, fs)

	prefs := st.GetPrefs()
	prefs.ProxyMode = store.ProxyModeTUN
	if err := st.SavePrefs(prefs); err != nil {
		t.Fatalf("save prefs: %v", err)
	}

	err := ctrl.Connect(context.Background())
	if err == nil || !strings.Contains(err.Error(), "administrator") {
		t.Fatalf("err = %v, want administrator privilege error", err)
	}
}

func TestCleanupStaleSystemProxyDelegates(t *testing.T) {
	hooks := newMockHooks("")
	ctrl, _ := newTestController(t, hooks)
	ctrl.CleanupStaleSystemProxy()
	if n := hooks.cleanupCount(); n != 1 {
		t.Errorf("cleanupCalls = %d, want 1", n)
	}
}

func TestDefaultProxyBypassCoversRFC1918(t *testing.T) {
	b := platform.DefaultProxyBypass
	for _, seg := range []string{"localhost", "127.*", "10.*", "192.168.*", "<local>"} {
		if !strings.Contains(b, seg) {
			t.Errorf("DefaultProxyBypass missing %q", seg)
		}
	}
	for i := 16; i <= 31; i++ {
		seg := "172." + strconv.Itoa(i) + ".*"
		if !strings.Contains(b, seg) {
			t.Errorf("DefaultProxyBypass missing %q", seg)
		}
	}
}

func TestConnectInjectsLocalDNS(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	hooks := newMockHooks("HomeNet")
	hooks.dnsServers = []string{"10.0.0.53"}
	ctrl, _ := newTestController(t, hooks)
	mustPair(t, ctrl, fs)
	if err := ctrl.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if n := hooks.dnsCallCount(); n == 0 {
		t.Errorf("SystemLocalDNS was not consulted during connect")
	}
	_ = ctrl.Disconnect()
}

func TestSwitchProxyModeTUNRequiresElevationDoesNotPolluteState(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	hooks := newMockHooks("HomeNet")
	ctrl, st := newTestController(t, hooks)
	mustPair(t, ctrl, fs)

	if err := ctrl.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	before := ctrl.Status()
	if before.State != StateConnected {
		t.Fatalf("precondition state = %q, want connected", before.State)
	}
	proxyBefore, bypassBefore := hooks.proxy()
	if proxyBefore == "" {
		t.Fatalf("precondition: system proxy not set")
	}

	// Drop elevation and attempt a TUN switch. It must be rejected before
	// touching prefs, the system proxy or the connection state.
	hooks.setElevated(false)
	err := ctrl.SwitchProxyMode(context.Background(), store.ProxyModeTUN)
	if err == nil || !strings.Contains(err.Error(), "管理员") {
		t.Fatalf("err = %v, want Chinese administrator-privilege error", err)
	}

	if got := st.GetPrefs().ProxyMode; got != store.ProxyModeSysProxy {
		t.Errorf("proxyMode = %q, want %q (prefs must not change)", got, store.ProxyModeSysProxy)
	}
	proxyAfter, bypassAfter := hooks.proxy()
	if proxyAfter != proxyBefore || bypassAfter != bypassBefore {
		t.Errorf("system proxy changed on rejected switch: %q/%q -> %q/%q", proxyBefore, bypassBefore, proxyAfter, bypassAfter)
	}
	if clearCalls := hookClearCalls(hooks); clearCalls != 0 {
		t.Errorf("ClearSystemProxy called %d times on rejected switch, want 0", clearCalls)
	}
	after := ctrl.Status()
	if after.State != StateConnected || after.ProxyMode != store.ProxyModeSysProxy {
		t.Errorf("state changed on rejected switch: %+v", after)
	}
}

func TestSwitchKernelFailureRollsBack(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	hooks := newMockHooks("HomeNet")
	ctrl, st := newTestController(t, hooks)
	mustPair(t, ctrl, fs)

	if err := ctrl.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if got := st.GetPrefs().Kernel; got != store.KernelSingBox {
		t.Fatalf("precondition kernel = %q, want %q", got, store.KernelSingBox)
	}

	// Point the mihomo binary at a nonexistent path so rt.Start fails during
	// the live switch, after prefs were persisted.
	ctrl.SetBinaryPaths("", filepath.Join(t.TempDir(), "does-not-exist"))
	err := ctrl.SwitchKernel(context.Background(), store.KernelMihomo)
	if err == nil {
		t.Fatalf("expected SwitchKernel to fail with a broken binary")
	}

	// Prefs must roll back and the client must go cleanly disconnected, with
	// no fake "connected" state and no leftover system proxy.
	if got := st.GetPrefs().Kernel; got != store.KernelSingBox {
		t.Errorf("kernel = %q after rollback, want %q", got, store.KernelSingBox)
	}
	snap := ctrl.Status()
	if snap.State != StateDisconnected {
		t.Errorf("state = %q after failed switch, want disconnected (no fake connection)", snap.State)
	}
	if addr, _ := hooks.proxy(); addr != "" {
		t.Errorf("system proxy not cleared after failed switch: %q", addr)
	}
}

func TestUpdateDNSSettingsNonCustomClearsDirectDNS(t *testing.T) {
	ctrl, st := newTestController(t, newMockHooks(""))

	// Establish a custom DirectDNS override first.
	if err := ctrl.UpdateDNSSettings(context.Background(), "custom", "223.5.5.5", "", false); err != nil {
		t.Fatalf("UpdateDNSSettings(custom): %v", err)
	}
	if got := st.GetPrefs().DirectDNS; got != "223.5.5.5" {
		t.Fatalf("custom DirectDNS = %q, want 223.5.5.5", got)
	}

	// Switching back to system must clear the stale override even though the
	// caller still sends the old directDNS value.
	if err := ctrl.UpdateDNSSettings(context.Background(), "system", "223.5.5.5", "", false); err != nil {
		t.Fatalf("UpdateDNSSettings(system): %v", err)
	}
	prefs := st.GetPrefs()
	if prefs.DirectDNS != "" {
		t.Errorf("DirectDNS = %q after switching to system, want empty", prefs.DirectDNS)
	}
	if prefs.DirectDNSMode != "system" {
		t.Errorf("directDnsMode = %q, want system", prefs.DirectDNSMode)
	}
}

func TestStatusReportsIsElevated(t *testing.T) {
	hooks := newMockHooks("")
	ctrl, _ := newTestController(t, hooks)
	hooks.setElevated(true)
	if !ctrl.Status().IsElevated {
		t.Errorf("IsElevated = false, want true")
	}
	hooks.setElevated(false)
	if ctrl.Status().IsElevated {
		t.Errorf("IsElevated = true, want false")
	}
}

// hookClearCalls returns how many times ClearSystemProxy was invoked.
func hookClearCalls(m *mockHooks) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.clearCalls
}

// --- subscription management (Wave B) ---

const subClashYAML = `mixed-port: 7890
proxies:
  - name: "HK-01"
    type: trojan
    server: hk.example.com
    port: 443
    password: pw1
    sni: hk.example.com
  - name: "JP-01"
    type: vless
    server: jp.example.com
    port: 443
    uuid: 11111111-2222-4333-8444-555555555555
    tls: true
    network: ws
    ws-opts:
      path: /ray
`

// subServer serves a subscription body and an optional quota header, counting
// how many times it was fetched.
type subServer struct {
	*httptest.Server
	mu   sync.Mutex
	body string
	info string
	hits int
}

func newSubServer(body, info string) *subServer {
	s := &subServer{body: body, info: info}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits++
		s.mu.Unlock()
		if s.info != "" {
			w.Header().Set("Subscription-Userinfo", s.info)
		}
		_, _ = w.Write([]byte(s.body))
	}))
	return s
}

func (s *subServer) setBody(body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.body = body
}

func (s *subServer) hitCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits
}

func TestImportSubscriptionURL(t *testing.T) {
	srv := newSubServer(subClashYAML, "upload=100; download=200; total=1000; expire=1893456000")
	defer srv.Close()
	ctrl, st := newTestController(t, newMockHooks(""))

	profile, err := ctrl.ImportSubscriptionURL(context.Background(), "我的机场", srv.URL)
	if err != nil {
		t.Fatalf("ImportSubscriptionURL: %v", err)
	}
	if profile.SourceType != store.SourceStandalone {
		t.Errorf("sourceType = %q, want %q", profile.SourceType, store.SourceStandalone)
	}
	if profile.Bundle == nil || profile.Bundle.RouterID != "standalone" {
		t.Fatalf("bundle = %+v", profile.Bundle)
	}
	if prefs := st.GetPrefs(); prefs.ActiveProfileID != profile.ID {
		t.Errorf("activeProfileId = %q, want %q", prefs.ActiveProfileID, profile.ID)
	}
	stored, ok := st.GetProfile(profile.ID)
	if !ok || stored.EffectiveSourceType() != store.SourceStandalone {
		t.Errorf("stored profile source type = %+v (ok=%v)", stored, ok)
	}

	items, err := ctrl.ListSubscriptions("")
	if err != nil {
		t.Fatalf("ListSubscriptions: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("subscriptions = %d, want 1", len(items))
	}
	item := items[0]
	if !item.Enabled || item.NodeCount != 2 || item.URL != srv.URL || item.UpdatedAt == "" {
		t.Errorf("item = %+v", item)
	}
	if item.Upload != 100 || item.Download != 200 || item.Total != 1000 || item.Expire != 1893456000 {
		t.Errorf("usage = %+v", item)
	}
}

func TestImportSubscriptionURLRefusedWhileConnected(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	ctrl, _ := newTestController(t, newMockHooks("HomeNet"))
	mustPair(t, ctrl, fs)
	if err := ctrl.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer ctrl.Disconnect()

	if _, err := ctrl.ImportSubscriptionURL(context.Background(), "x", "http://example.com/sub"); err == nil || !strings.Contains(err.Error(), "断开") {
		t.Errorf("err = %v, want Chinese disconnect error", err)
	}
}

func TestImportRawNodes(t *testing.T) {
	ctrl, st := newTestController(t, newMockHooks(""))
	raw := "trojan://pw@tk.example.com:443?security=tls&sni=tk.example.com#TK-01\n"
	profile, err := ctrl.ImportRawNodes("手动", raw)
	if err != nil {
		t.Fatalf("ImportRawNodes: %v", err)
	}
	if profile.EffectiveSourceType() != store.SourceStandalone || profile.Bundle == nil || len(profile.Bundle.Nodes) != 1 {
		t.Errorf("profile = %+v", profile)
	}
	if st.GetPrefs().ActiveProfileID != profile.ID {
		t.Errorf("imported raw profile not activated")
	}
}

func TestToggleSubscription(t *testing.T) {
	srv := newSubServer(subClashYAML, "")
	defer srv.Close()
	ctrl, _ := newTestController(t, newMockHooks(""))
	if _, err := ctrl.ImportSubscriptionURL(context.Background(), "机场", srv.URL); err != nil {
		t.Fatalf("import: %v", err)
	}
	items, _ := ctrl.ListSubscriptions("")
	subID := items[0].ID

	if err := ctrl.ToggleSubscription("", subID, false); err != nil {
		t.Fatalf("ToggleSubscription(false): %v", err)
	}
	items, _ = ctrl.ListSubscriptions("")
	if items[0].Enabled {
		t.Errorf("subscription still enabled after toggle off")
	}
	if err := ctrl.ToggleSubscription("", subID, true); err != nil {
		t.Fatalf("ToggleSubscription(true): %v", err)
	}
	items, _ = ctrl.ListSubscriptions("")
	if !items[0].Enabled {
		t.Errorf("subscription not re-enabled")
	}
	if err := ctrl.ToggleSubscription("", "nope", true); err == nil {
		t.Errorf("expected error for unknown sub id")
	}
}

func TestRefreshLocalSubscriptions(t *testing.T) {
	srv := newSubServer(subClashYAML, "")
	defer srv.Close()
	ctrl, _ := newTestController(t, newMockHooks(""))
	if _, err := ctrl.ImportSubscriptionURL(context.Background(), "机场", srv.URL); err != nil {
		t.Fatalf("import: %v", err)
	}
	before := srv.hitCount()

	srv.setBody("trojan://pw@new.example.com:443#NEW-01\n")
	report, err := ctrl.RefreshLocalSubscriptions(context.Background(), "", "")
	if err != nil {
		t.Fatalf("RefreshLocalSubscriptions: %v", err)
	}
	if report.UpdatedSubs != 1 {
		t.Errorf("report = %+v", report)
	}
	if srv.hitCount() != before+1 {
		t.Errorf("server hits = %d, want %d", srv.hitCount(), before+1)
	}
	items, _ := ctrl.ListSubscriptions("")
	if items[0].NodeCount != 1 {
		t.Errorf("nodeCount = %d, want 1", items[0].NodeCount)
	}
}

func TestDiagnoseRoute(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	ctrl, _ := newTestController(t, newMockHooks("HomeNet"))
	mustPair(t, ctrl, fs)

	res, err := ctrl.DiagnoseRoute("https://google.com")
	if err != nil {
		t.Fatalf("DiagnoseRoute: %v", err)
	}
	if res.Target != "google.com" {
		t.Errorf("target = %q, want google.com", res.Target)
	}
	if res.Action == "" || res.MatchedRule == "" {
		t.Errorf("result = %+v", res)
	}
}

func TestDiagnoseRouteNoActiveProfile(t *testing.T) {
	ctrl, _ := newTestController(t, newMockHooks(""))
	if _, err := ctrl.DiagnoseRoute("google.com"); err != ErrNoActiveProfile {
		t.Errorf("err = %v, want ErrNoActiveProfile", err)
	}
}

func TestGoogleCnRewriteLifecycle(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	hooks := newMockHooks("HomeNet")
	ctrl, st := newTestController(t, hooks)
	mustPair(t, ctrl, fs)

	prefs := st.GetPrefs()
	prefs.GoogleCnRewrite = true
	if err := st.SavePrefs(prefs); err != nil {
		t.Fatalf("save prefs: %v", err)
	}

	if err := ctrl.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if ctrl.googleCnServer == nil || ctrl.googleCnServer.Addr() == "" {
		t.Fatalf("googleCnServer not started")
	}
	data, err := os.ReadFile(filepath.Join(ctrl.workDir, "sing-box.json"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(data), "google-cn-rewrite") {
		t.Errorf("config does not inject the google-cn rewrite DNS server")
	}

	if err := ctrl.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if ctrl.googleCnServer != nil {
		t.Errorf("googleCnServer not stopped on disconnect")
	}

	// Reconnect with the rewrite off: the server must stay nil.
	prefs = st.GetPrefs()
	prefs.GoogleCnRewrite = false
	if err := st.SavePrefs(prefs); err != nil {
		t.Fatalf("save prefs: %v", err)
	}
	if err := ctrl.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if ctrl.googleCnServer != nil {
		t.Errorf("googleCnServer must be nil when rewrite is off")
	}
	_ = ctrl.Disconnect()
}

func TestNRPTAppliedOnTUNConnectAndClearedOnDisconnect(t *testing.T) {
	fs := newFakeServer(t)
	fs.setBundle(testBundleJSON(t))
	hooks := newMockHooks("HomeNet")
	ctrl, st := newTestController(t, hooks)
	mustPair(t, ctrl, fs)

	prefs := st.GetPrefs()
	prefs.ProxyMode = store.ProxyModeTUN
	if err := st.SavePrefs(prefs); err != nil {
		t.Fatalf("save prefs: %v", err)
	}

	if err := ctrl.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	addr, calls, _ := hooks.nrptState()
	if calls != 1 || addr != "127.0.0.1" {
		t.Errorf("ApplyNRPT = addr %q calls %d, want 127.0.0.1 x1", addr, calls)
	}

	if err := ctrl.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if _, _, clears := hooks.nrptState(); clears != 1 {
		t.Errorf("ClearNRPT calls = %d, want 1", clears)
	}
}

func TestCleanupStaleSystemProxyClearsNRPT(t *testing.T) {
	hooks := newMockHooks("")
	ctrl, _ := newTestController(t, hooks)
	ctrl.CleanupStaleSystemProxy()
	if _, _, clears := hooks.nrptState(); clears != 1 {
		t.Errorf("ClearNRPT calls = %d, want 1", clears)
	}
}

// --- unlock snapshots + chain proxies (Wave B) ---

func TestUnlockSnapshotsWithoutProfileReturnsEmptyMap(t *testing.T) {
	ctrl, _ := newTestController(t, newMockHooks(""))
	got := ctrl.UnlockSnapshots()
	if got == nil {
		t.Fatal("UnlockSnapshots returned nil map, want non-nil empty map")
	}
	if len(got) != 0 {
		t.Errorf("UnlockSnapshots = %#v, want empty", got)
	}
}

func TestUnlockSnapshotsReturnsDeepCopy(t *testing.T) {
	fs := newFakeServer(t)
	bundle := map[string]any{
		"schemaVersion": 1,
		"routerId":      "router-1",
		"routerName":    "Test Router",
		"profile": map[string]any{
			"kernel":         "sing-box",
			"controllerAddr": "127.0.0.1:19090",
			"mixedPort":      7890,
			"tunEnable":      false,
			"directDns":      "system",
		},
		"nodes":  []any{},
		"groups": []any{},
		"unlockSnapshots": map[string]any{
			"HK-01": []any{
				map[string]any{"platform": "netflix", "status": "unlocked", "region": "HK", "checkedAt": "2026-12-19T10:00:00Z"},
				map[string]any{"platform": "chatgpt", "status": "failed", "region": "HK"},
			},
		},
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		t.Fatalf("marshal bundle: %v", err)
	}
	fs.setBundle(data)
	ctrl, _ := newTestController(t, newMockHooks("HomeNet"))
	mustPair(t, ctrl, fs)

	got := ctrl.UnlockSnapshots()
	badges := got["HK-01"]
	if len(badges) != 2 {
		t.Fatalf("HK-01 badges = %d, want 2 (%#v)", len(badges), got)
	}
	if badges[0].Platform != "netflix" || badges[0].Status != "unlocked" || badges[0].Region != "HK" {
		t.Errorf("badge[0] = %+v", badges[0])
	}
	if badges[1].Platform != "chatgpt" || badges[1].Status != "failed" {
		t.Errorf("badge[1] = %+v", badges[1])
	}

	// Mutate the returned map and slice; the stored bundle must be unaffected.
	badges[0].Status = "mutated"
	badges[0].Platform = "mutated"
	got["HK-01"] = append(got["HK-01"], collector.NodeUnlockBadge{Platform: "injected", Status: "x"})
	got["OTHER"] = []collector.NodeUnlockBadge{{Platform: "x"}}

	again := ctrl.UnlockSnapshots()
	if len(again) != 1 {
		t.Errorf("after mutation map keys = %#v, want only HK-01", again)
	}
	fresh := again["HK-01"]
	if len(fresh) != 2 {
		t.Fatalf("after mutation badges = %d, want 2", len(fresh))
	}
	if fresh[0].Platform != "netflix" || fresh[0].Status != "unlocked" {
		t.Errorf("stored badge mutated through returned copy: %+v", fresh[0])
	}
}

func TestBuildOptionsPassesChainProxiesAndAppliesToConfig(t *testing.T) {
	fs := newFakeServer(t)
	bundle := bundleWithNodesJSON(t,
		map[string]any{"id": "n1", "name": "front", "tag": "front", "protocol": "vless", "server": "1.1.1.1", "port": 443},
		map[string]any{"id": "n2", "name": "land", "tag": "land", "protocol": "vless", "server": "2.2.2.2", "port": 443},
	)
	fs.setBundle(bundle)
	ctrl, st := newTestController(t, newMockHooks("HomeNet"))
	mustPair(t, ctrl, fs)

	prefs := st.GetPrefs()
	prefs.Kernel = store.KernelSingBox
	prefs.ChainProxies = []store.ChainProxy{{
		ID: "c1", Name: "front->land", FrontTag: "front", LandingTag: "land", Enabled: true,
	}}
	if err := st.SavePrefs(prefs); err != nil {
		t.Fatalf("save prefs: %v", err)
	}
	prefs = st.GetPrefs()

	ctrl.mu.Lock()
	opts := ctrl.buildOptions(prefs)
	ctrl.mu.Unlock()
	if len(opts.ChainProxies) != 1 || opts.ChainProxies[0].FrontTag != "front" || opts.ChainProxies[0].LandingTag != "land" {
		t.Fatalf("buildOptions ChainProxies = %#v", opts.ChainProxies)
	}

	ctrl.mu.Lock()
	_, cfg, _, err := ctrl.buildConfigForPrefs(prefs)
	ctrl.mu.Unlock()
	if err != nil {
		t.Fatalf("buildConfigForPrefs: %v", err)
	}
	var parsed struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal([]byte(cfg), &parsed); err != nil {
		t.Fatalf("parse generated sing-box config: %v", err)
	}
	found := false
	for _, ob := range parsed.Outbounds {
		if ob["tag"] == "land" {
			found = true
			if ob["detour"] != "front" {
				t.Errorf("land detour = %v, want front", ob["detour"])
			}
		}
	}
	if !found {
		t.Errorf("land outbound not found in generated config")
	}
}
