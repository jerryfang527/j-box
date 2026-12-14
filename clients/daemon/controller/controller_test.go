package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"jbox/clients/core/runtime"
	"jbox/clients/core/store"
	"jbox/clients/daemon/platform"
)

// --- mock platform hooks ---

type mockHooks struct {
	mu          sync.Mutex
	proxyAddr   string
	proxyBypass string
	autoStart   map[string]string
	ssid        string
	setCalls    int
	clearCalls  int
}

func newMockHooks(ssid string) *mockHooks {
	return &mockHooks{autoStart: map[string]string{}, ssid: ssid}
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
	return m.ssid, nil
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

// fakeKernel writes an executable stub that simply stays alive, so the
// runtime manager can "start" a kernel without a real binary.
func fakeKernel(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if goruntime.GOOS == "windows" {
		path := filepath.Join(dir, "fake-kernel.bat")
		script := "@echo off\r\n:loop\r\nping -n 2 127.0.0.1 >nul\r\ngoto loop\r\n"
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake kernel: %v", err)
		}
		return path
	}
	path := filepath.Join(dir, "fake-kernel")
	script := "#!/bin/sh\nwhile true; do sleep 1; done\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake kernel: %v", err)
	}
	return path
}

func newTestController(t *testing.T, hooks platform.SystemHooks) (*Controller, *store.Store) {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	bin := fakeKernel(t)
	rt := runtime.New(dataDir, map[string]string{
		store.KernelSingBox: bin,
		store.KernelMihomo:  bin,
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
	// Keep the runtime manager's stop grace short so tests are fast.
	os.Exit(m.Run())
}

var _ = time.Second
