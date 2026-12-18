package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"jbox/internal/engine"
)

const (
	// clashAPITimeout bounds the Mihomo Clash API hot reload request.
	clashAPITimeout = 10 * time.Second
	// singBoxReloadSettle is how long we wait after SIGHUP before confirming
	// the process is still alive.
	singBoxReloadSettle = 300 * time.Millisecond
)

// HotReload regenerates the kernel config, validates it, writes it atomically
// and applies it without dropping active connections when the active kernel
// supports it:
//
//   - Mihomo: Clash API `PUT /configs?force=true` (zero-downtime reload);
//   - Sing-box: SIGHUP best-effort reload;
//   - on any hot-reload failure: falls back to a full RestartCore().
//
// When the core is not running, only the config file is updated.
func (m *Manager) HotReload(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.cfgSvc == nil {
		return fmt.Errorf("config service unavailable")
	}
	profile := m.cfgSvc.GetProfile()
	if m.store == nil {
		return fmt.Errorf("storage unavailable")
	}
	nodes, err := m.store.ListNodes(true)
	if err != nil {
		return err
	}
	groups, _ := m.store.ListGroups()

	etcDir := filepath.Join(m.rootDir, "etc")
	dataDir := filepath.Join(m.rootDir, "data")
	_ = os.MkdirAll(etcDir, 0o755)
	_ = os.MkdirAll(dataDir, 0o755)
	m.ensureEntryBypassNFT(profile, etcDir, dataDir)
	if profile.Kernel == "mihomo" {
		_ = os.MkdirAll(filepath.Join(dataDir, "mihomo"), 0o755)
	}

	files, err := buildKernelConfigFiles(profile, nodes, groups, etcDir)
	if err != nil {
		return err
	}

	m.deployMu.Lock()
	backups, err := m.writeConfigWithPreflight(profile.Kernel, files)
	m.deployMu.Unlock()
	if err != nil {
		return err
	}

	if !m.coreRunning() {
		// Nothing running to reload; config is updated on disk.
		return nil
	}

	// Try zero-downtime hot apply first.
	if herr := m.applyHotConfig(ctx, profile); herr != nil {
		// Fall back to a full restart; restore backups on failure.
		if rerr := m.hotRestartFallback(); rerr != nil {
			restoreFiles(backups)
			return fmt.Errorf("hot reload failed (%v); restart failed: %w", herr, rerr)
		}
	}

	m.clearPendingRestart()
	m.recordHotReloadSuccess(profile.Kernel)
	return nil
}

func (m *Manager) recordHotReloadSuccess(kernel string) {
	m.mu.Lock()
	m.deployState = "ready"
	m.lastError = ""
	m.lastDeploy = time.Now().UTC().Format(time.RFC3339)
	m.mu.Unlock()
	m.snapshotGoodConfig(kernel)
}

// hotRestartFallback restarts the core; test hook overrides.
func (m *Manager) hotRestartFallback() error {
	if m.hotRestartFn != nil {
		return m.hotRestartFn()
	}
	return m.RestartCore()
}

// applyHotConfig performs the kernel-specific live reload.
func (m *Manager) applyHotConfig(ctx context.Context, profile engine.Profile) error {
	if profile.Kernel == "mihomo" {
		cfgPath := filepath.Join(m.rootDir, "etc", "mihomo.yaml")
		return m.clashAPIReload(ctx, profile, cfgPath)
	}
	return m.singBoxHotReload(ctx)
}

// clashAPIReload issues PUT http://<controllerAddr>/configs?force=true with
// body {"path":"<cfgPath>"} and the profile's Bearer secret.
func (m *Manager) clashAPIReload(ctx context.Context, profile engine.Profile, cfgPath string) error {
	addr := strings.TrimSpace(profile.ControllerAddr)
	if addr == "" {
		addr = "127.0.0.1:9090"
	}
	base := addr
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "http://" + base
	}
	endpoint := strings.TrimRight(base, "/") + "/configs?force=true"
	payload, err := json.Marshal(map[string]string{"path": cfgPath})
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, clashAPITimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPut, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if profile.ControllerSec != "" {
		req.Header.Set("Authorization", "Bearer "+profile.ControllerSec)
	}
	client := &http.Client{Timeout: clashAPITimeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("clash api reload: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("clash api reload: unexpected status %d", resp.StatusCode)
	}
	return nil
}

// singBoxHotReload sends SIGHUP to the running sing-box process and verifies
// it stays alive; returns an error when unsupported/unavailable so the caller
// falls back to RestartCore().
func (m *Manager) singBoxHotReload(ctx context.Context) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("sing-box SIGHUP reload unsupported on %s", runtime.GOOS)
	}
	out, err := runCommandWithTimeout(3*time.Second, 4096, "pgrep", "-x", "sing-box")
	if err != nil {
		return fmt.Errorf("sing-box process not found: %v", err)
	}
	pid := 0
	for _, f := range strings.Fields(out) {
		if v, perr := strconv.Atoi(f); perr == nil && v > 0 {
			pid = v
			break
		}
	}
	if pid <= 0 {
		return fmt.Errorf("sing-box pid not found")
	}
	if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
		return fmt.Errorf("send SIGHUP: %w", err)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(singBoxReloadSettle):
	}
	if err := syscall.Kill(pid, 0); err != nil {
		return fmt.Errorf("sing-box exited after SIGHUP: %v", err)
	}
	return nil
}

// coreRunning reports whether the managed core is currently active: the
// control script reports active/running, or the controller endpoint answers.
func (m *Manager) coreRunning() bool {
	if out, err := m.runControl("status"); err == nil {
		if strings.Contains(out, "active") || strings.Contains(out, "running") {
			return true
		}
	}
	if m.cfgSvc != nil {
		if m.controllerReachable(m.cfgSvc.GetProfile(), defaultWatchdogProbeTimeout) {
			return true
		}
	}
	return false
}
