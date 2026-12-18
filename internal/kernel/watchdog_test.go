package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jbox/internal/configapi"
	"jbox/internal/storage"
)

func newTestManager(t *testing.T, kernel string, ctrlAddr, ctrlSec string) (*Manager, *storage.Store) {
	t.Helper()
	root := t.TempDir()
	store, err := storage.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	profile := map[string]any{
		"kernel":           kernel,
		"controllerAddr":   ctrlAddr,
		"controllerSecret": ctrlSec,
	}
	raw, _ := json.Marshal(profile)
	if err := store.SetKV("__internal_profile_json", string(raw)); err != nil {
		t.Fatalf("set profile kv: %v", err)
	}
	m := NewManager(root, "systemd", store, configapi.NewService(store))
	return m, store
}

func TestWatchdogRollbackAfterConsecutiveFailures(t *testing.T) {
	m := &Manager{rootDir: t.TempDir(), platform: "systemd"}
	var restarts, rollbacks atomic.Int32
	m.wdProbeFn = func() (bool, string) { return false, "simulated core down" }
	m.wdRestartFn = func() error {
		restarts.Add(1)
		return errors.New("restart failed")
	}
	m.wdRollbackFn = func(reason string) error {
		rollbacks.Add(1)
		if !strings.Contains(reason, "simulated core down") {
			t.Errorf("rollback reason = %q, want it to include probe reason", reason)
		}
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.StartWatchdogWithOptions(ctx, WatchdogOptions{
		Interval:      15 * time.Millisecond,
		FailThreshold: 3,
		ProbeTimeout:  50 * time.Millisecond,
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if rollbacks.Load() >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := rollbacks.Load(); got != 1 {
		t.Fatalf("rollback calls = %d, want 1 (restarts=%d)", got, restarts.Load())
	}
	if got := restarts.Load(); got < 3 {
		t.Fatalf("restart attempts = %d, want >= 3 before rollback", got)
	}
	st := m.watchdogStatus()
	if st.State != "rolled_back" {
		t.Fatalf("watchdog state = %q, want rolled_back", st.State)
	}
	if st.LastError == "" {
		t.Fatalf("expected LastError to be recorded")
	}

	// After rollback, watchdog stops retrying restarts.
	before := restarts.Load()
	time.Sleep(80 * time.Millisecond)
	if restarts.Load() != before {
		t.Fatalf("watchdog kept restarting after rollback")
	}

	// Status must be exposed in deploy state and service status responses.
	rec := httptest.NewRecorder()
	m.HandleDeployState(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/deploy/state", nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode deploy state: %v", err)
	}
	wd, ok := body["watchdog"].(map[string]any)
	if !ok {
		t.Fatalf("deploy state missing watchdog: %v", body)
	}
	if wd["state"] != "rolled_back" {
		t.Fatalf("deploy state watchdog.state = %v, want rolled_back", wd["state"])
	}

	// Canceling ctx stops the goroutine cleanly.
	cancel()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m.watchdogStatus().State == "stopped" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st := m.watchdogStatus(); st.State != "stopped" {
		t.Fatalf("watchdog state after cancel = %q, want stopped", st.State)
	}
}

func TestWatchdogRecoversWhenRestartSucceeds(t *testing.T) {
	m := &Manager{rootDir: t.TempDir(), platform: "systemd"}
	var restarts, rollbacks atomic.Int32
	m.wdProbeFn = func() (bool, string) { return false, "simulated core down" }
	m.wdRestartFn = func() error {
		restarts.Add(1)
		return nil
	}
	m.wdRollbackFn = func(string) error {
		rollbacks.Add(1)
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.StartWatchdogWithOptions(ctx, WatchdogOptions{
		Interval:      15 * time.Millisecond,
		FailThreshold: 2,
		ProbeTimeout:  50 * time.Millisecond,
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if restarts.Load() >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if restarts.Load() < 1 {
		t.Fatalf("expected watchdog to restart core, restarts=%d", restarts.Load())
	}
	if rollbacks.Load() != 0 {
		t.Fatalf("rollback should not fire when restart succeeds, got %d", rollbacks.Load())
	}
}

func TestWatchdogHealthyDoesNotRestart(t *testing.T) {
	m := &Manager{rootDir: t.TempDir(), platform: "systemd"}
	var restarts atomic.Int32
	m.wdProbeFn = func() (bool, string) { return true, "" }
	m.wdRestartFn = func() error {
		restarts.Add(1)
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.StartWatchdogWithOptions(ctx, WatchdogOptions{
		Interval:      10 * time.Millisecond,
		FailThreshold: 3,
		ProbeTimeout:  50 * time.Millisecond,
	})
	time.Sleep(80 * time.Millisecond)
	cancel()
	if restarts.Load() != 0 {
		t.Fatalf("healthy core must not be restarted, got %d", restarts.Load())
	}
	if st := m.watchdogStatus(); st.FailCount != 0 {
		t.Fatalf("FailCount = %d, want 0", st.FailCount)
	}
}

func TestRollbackToDirectBacksUpAndRestoresLastGoodConfig(t *testing.T) {
	m := &Manager{rootDir: t.TempDir(), platform: "systemd"}
	etcDir := filepath.Join(m.rootDir, "etc")
	dataDir := filepath.Join(m.rootDir, "data")
	if err := os.MkdirAll(etcDir, 0o755); err != nil {
		t.Fatalf("mkdir etc: %v", err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	// Default profile kernel is sing-box → primary config.json.
	broken := `{"broken":true}`
	if err := os.WriteFile(filepath.Join(etcDir, "config.json"), []byte(broken), 0o644); err != nil {
		t.Fatalf("seed broken config: %v", err)
	}
	good := `{"good":true}`
	if err := os.WriteFile(filepath.Join(dataDir, "last-good-config.json"), []byte(good), 0o644); err != nil {
		t.Fatalf("seed good config: %v", err)
	}

	if err := m.RollbackToDirect("test rollback"); err != nil {
		t.Fatalf("RollbackToDirect: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(etcDir, "config.json"))
	if err != nil {
		t.Fatalf("read restored config: %v", err)
	}
	if string(got) != good {
		t.Fatalf("restored config = %q, want last-good", string(got))
	}
	entries, _ := os.ReadDir(etcDir)
	foundBad := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "config.json.bad-") {
			foundBad = true
		}
	}
	if !foundBad {
		t.Fatalf("expected broken config backup config.json.bad-* in etc dir")
	}
	if st := m.watchdogStatus(); !strings.Contains(st.LastAction, "restored last known-good") {
		t.Fatalf("LastAction = %q, want restore action", st.LastAction)
	}
}

func TestHotReloadMihomoUsesClashAPIWithBearer(t *testing.T) {
	var mu sync.Mutex
	var gotMethod, gotPath, gotQuery, gotAuth string
	var gotBody map[string]any
	var versionHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			versionHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":"v1.19.34"}`))
			return
		}
		mu.Lock()
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	m, _ := newTestManager(t, "mihomo", addr, "topsecret")
	fallbackCalls := 0
	m.hotRestartFn = func() error {
		fallbackCalls++
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.HotReload(ctx); err != nil {
		t.Fatalf("HotReload: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotMethod != http.MethodPut {
		t.Fatalf("method = %q, want PUT", gotMethod)
	}
	if gotPath != "/configs" {
		t.Fatalf("path = %q, want /configs", gotPath)
	}
	if gotQuery != "force=true" {
		t.Fatalf("query = %q, want force=true", gotQuery)
	}
	if gotAuth != "Bearer topsecret" {
		t.Fatalf("Authorization = %q, want Bearer topsecret", gotAuth)
	}
	wantCfg := filepath.Join(m.rootDir, "etc", "mihomo.yaml")
	if gotBody["path"] != wantCfg {
		t.Fatalf("body path = %v, want %s", gotBody["path"], wantCfg)
	}
	if fallbackCalls != 0 {
		t.Fatalf("fallback restart should not be called on successful hot reload")
	}
	if versionHits.Load() == 0 {
		t.Fatalf("expected /version probe to detect running core")
	}
	if _, err := os.Stat(wantCfg); err != nil {
		t.Fatalf("config not written to disk: %v", err)
	}
}

func TestHotReloadMihomoFallsBackToRestartOnAPIFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			_, _ = w.Write([]byte(`{"version":"v1.19.34"}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	m, _ := newTestManager(t, "mihomo", addr, "secret")
	var fallbackCalls atomic.Int32
	m.hotRestartFn = func() error {
		fallbackCalls.Add(1)
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.HotReload(ctx); err != nil {
		t.Fatalf("HotReload with fallback: %v", err)
	}
	if got := fallbackCalls.Load(); got != 1 {
		t.Fatalf("fallback restart calls = %d, want 1", got)
	}
}

func TestHandleMihomoDeleteActiveKernelRejected(t *testing.T) {
	m, _ := newTestManager(t, "mihomo", "127.0.0.1:9090", "")
	binDir := filepath.Join(m.rootDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	binPath := filepath.Join(binDir, "mihomo")
	if err := os.WriteFile(binPath, []byte("fake-mihomo-binary"), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}

	rec := httptest.NewRecorder()
	m.HandleMihomoDelete(rec, httptest.NewRequest(http.MethodDelete, "/api/jbox/kernel/mihomo", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if _, err := os.Stat(binPath); err != nil {
		t.Fatalf("mihomo binary must not be deleted while active: %v", err)
	}
}

func TestHandleMihomoDeleteRemovesBinaryWhenInactive(t *testing.T) {
	m, _ := newTestManager(t, "sing-box", "127.0.0.1:9090", "")
	binDir := filepath.Join(m.rootDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	binPath := filepath.Join(binDir, "mihomo")
	content := []byte("fake-mihomo-binary-1234567890")
	if err := os.WriteFile(binPath, content, 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}

	rec := httptest.NewRecorder()
	m.HandleMihomoDelete(rec, httptest.NewRequest(http.MethodDelete, "/api/jbox/kernel/mihomo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(binPath); !os.IsNotExist(err) {
		t.Fatalf("expected mihomo binary to be deleted, stat err=%v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got, ok := body["released"].(float64); !ok || int64(got) != int64(len(content)) {
		t.Fatalf("released = %v, want %d", body["released"], len(content))
	}
}
