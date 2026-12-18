package kernel

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"jbox/internal/engine"
)

const (
	// defaultWatchdogInterval is how often the watchdog probes the core.
	defaultWatchdogInterval = 15 * time.Second
	// defaultWatchdogFailThreshold is how many consecutive failed recovery
	// attempts trigger RollbackToDirect.
	defaultWatchdogFailThreshold = 3
	// defaultWatchdogProbeTimeout bounds each health probe (HTTP /version or
	// process/status check).
	defaultWatchdogProbeTimeout = 3 * time.Second
)

// WatchdogOptions tunes the runtime core watchdog. Zero values use defaults.
type WatchdogOptions struct {
	Interval      time.Duration
	FailThreshold int
	ProbeTimeout  time.Duration
}

// watchdogState is the snapshot exposed via HandleServiceStatus /
// HandleDeployState under the "watchdog" key.
type watchdogState struct {
	State       string `json:"state"`
	FailCount   int    `json:"failCount"`
	LastError   string `json:"lastError,omitempty"`
	LastAction  string `json:"lastAction,omitempty"`
	LastCheck   string `json:"lastCheck,omitempty"`
	LastHealthy bool   `json:"lastHealthy"`
}

// StartWatchdog launches the runtime core watchdog goroutine, which exits
// cleanly when ctx is canceled.
func (m *Manager) StartWatchdog(ctx context.Context) {
	m.StartWatchdogWithOptions(ctx, WatchdogOptions{})
}

// StartWatchdogWithOptions launches the watchdog with custom timing.
func (m *Manager) StartWatchdogWithOptions(ctx context.Context, opts WatchdogOptions) {
	if opts.Interval <= 0 {
		opts.Interval = defaultWatchdogInterval
	}
	if opts.FailThreshold <= 0 {
		opts.FailThreshold = defaultWatchdogFailThreshold
	}
	if opts.ProbeTimeout <= 0 {
		opts.ProbeTimeout = defaultWatchdogProbeTimeout
	}
	m.wdMu.Lock()
	m.wd.State = "monitoring"
	m.wdMu.Unlock()

	go func() {
		ticker := time.NewTicker(opts.Interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				m.wdMu.Lock()
				m.wd.State = "stopped"
				m.wdMu.Unlock()
				return
			case <-ticker.C:
				if ctx.Err() != nil {
					return
				}
				m.watchdogTick(opts)
			}
		}
	}()
}

func (m *Manager) setWatchdog(update func(s *watchdogState)) {
	m.wdMu.Lock()
	defer m.wdMu.Unlock()
	update(&m.wd)
}

// watchdogStatus returns a copy of the watchdog state for API responses.
func (m *Manager) watchdogStatus() watchdogState {
	m.wdMu.RLock()
	defer m.wdMu.RUnlock()
	s := m.wd
	if s.State == "" {
		s.State = "idle"
	}
	return s
}

// watchdogTick performs one probe + recovery attempt.
func (m *Manager) watchdogTick(opts WatchdogOptions) {
	now := time.Now().UTC().Format(time.RFC3339)

	healthy, reason := m.probeCore(opts.ProbeTimeout)
	if healthy {
		m.setWatchdog(func(s *watchdogState) {
			s.State = "monitoring"
			s.FailCount = 0
			s.LastHealthy = true
			s.LastCheck = now
			s.LastError = ""
		})
		return
	}

	// After a rollback we intentionally stop touching the core (it was stopped
	// or restored to a known-good config to protect the network). Only keep
	// probing; a healthy probe returns us to monitoring above.
	m.wdMu.RLock()
	rolledBack := m.wd.State == "rolled_back"
	m.wdMu.RUnlock()
	if rolledBack {
		m.setWatchdog(func(s *watchdogState) {
			s.LastHealthy = false
			s.LastCheck = now
		})
		return
	}

	m.setWatchdog(func(s *watchdogState) {
		s.State = "recovering"
		s.LastHealthy = false
		s.LastCheck = now
		s.LastError = reason
	})

	restartErr := m.watchdogRestart()
	if restartErr == nil {
		// Restart succeeded: reset consecutive failure counter.
		m.setWatchdog(func(s *watchdogState) {
			s.State = "monitoring"
			s.FailCount = 0
			s.LastHealthy = true
			s.LastAction = "restarted core after probe failure"
			s.LastError = ""
		})
		return
	}

	reason = fmt.Sprintf("%s; restart failed: %v", reason, restartErr)
	m.wdMu.Lock()
	m.wd.FailCount++
	fails := m.wd.FailCount
	m.wd.LastError = reason
	m.wd.LastAction = "restart failed"
	m.wdMu.Unlock()

	if fails >= opts.FailThreshold {
		if err := m.watchdogRollback(reason); err != nil {
			m.setWatchdog(func(s *watchdogState) {
				s.State = "rollback_failed"
				s.LastError = fmt.Sprintf("%s; rollback error: %v", reason, err)
			})
			return
		}
		m.setWatchdog(func(s *watchdogState) {
			s.State = "rolled_back"
			s.FailCount = 0
			s.LastError = reason
		})
	}
}

// probeCore reports whether the active core is alive: controller /version
// reachable within timeout, or the core process/service active.
func (m *Manager) probeCore(timeout time.Duration) (bool, string) {
	if m.wdProbeFn != nil {
		return m.wdProbeFn()
	}
	if m.cfgSvc == nil {
		// No config service wired (unit tests / early boot): nothing to probe.
		return true, ""
	}
	profile := m.cfgSvc.GetProfile()

	if m.controllerReachable(profile, timeout) {
		return true, ""
	}

	if runtime.GOOS != "linux" {
		// Dev mode: the core service is not managed on non-Linux hosts, so an
		// unreachable controller must not trigger rollback loops.
		return true, "dev-mode: core not managed on " + runtime.GOOS
	}

	out, err := m.runControl("status")
	if err == nil && (strings.Contains(out, "active") || strings.Contains(out, "running")) {
		return true, ""
	}
	return false, "core process not running and controller unreachable"
}

// controllerReachable does GET http://<controllerAddr>/version with the
// profile secret and a bounded timeout.
func (m *Manager) controllerReachable(profile engine.Profile, timeout time.Duration) bool {
	addr := strings.TrimSpace(profile.ControllerAddr)
	if addr == "" {
		return false
	}
	if timeout <= 0 {
		timeout = defaultWatchdogProbeTimeout
	}
	base := addr
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "http://" + base
	}
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(base, "/")+"/version", nil)
	if err != nil {
		return false
	}
	if profile.ControllerSec != "" {
		req.Header.Set("Authorization", "Bearer "+profile.ControllerSec)
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

// watchdogRestart restarts the core under deployMu. Test hook overrides.
func (m *Manager) watchdogRestart() error {
	if m.wdRestartFn != nil {
		return m.wdRestartFn()
	}
	m.deployMu.Lock()
	defer m.deployMu.Unlock()
	return m.restartCoreLocked()
}

// watchdogRollback triggers RollbackToDirect. Test hook overrides.
func (m *Manager) watchdogRollback(reason string) error {
	if m.wdRollbackFn != nil {
		return m.wdRollbackFn(reason)
	}
	return m.RollbackToDirect(reason)
}

// RollbackToDirect protects the whole-house network when the core keeps
// crashing after repeated restarts: it backs up the broken config, restores
// the last known-good config if one exists (and restarts), otherwise stops the
// broken core so traffic is not black-holed. Caller may hold no locks.
func (m *Manager) RollbackToDirect(reason string) error {
	m.deployMu.Lock()
	defer m.deployMu.Unlock()
	return m.rollbackToDirectLocked(reason)
}

// rollbackToDirectLocked implements RollbackToDirect. Caller must hold
// deployMu.
func (m *Manager) rollbackToDirectLocked(reason string) error {
	profile := m.profileOrDefault()
	etcDir := filepath.Join(m.rootDir, "etc")
	dataDir := filepath.Join(m.rootDir, "data")
	primaryName := primaryConfigName(profile.Kernel)
	primary := filepath.Join(etcDir, primaryName)

	// 1. Back up the broken config for post-mortem.
	if data, err := os.ReadFile(primary); err == nil && len(data) > 0 {
		badPath := filepath.Join(etcDir, fmt.Sprintf("%s.bad-%d", primaryName, time.Now().Unix()))
		_ = writeFileAtomic(badPath, data, 0o644)
		m.setWatchdog(func(s *watchdogState) {
			s.LastAction = "backed up broken config to " + filepath.Base(badPath)
		})
	}

	// 2. Restore the last known-good config if available and try restarting.
	goodPath := lastGoodConfigPath(dataDir, profile.Kernel)
	if good, err := os.ReadFile(goodPath); err == nil && len(good) > 0 {
		if werr := writeFileAtomic(primary, good, 0o644); werr == nil {
			if _, rerr := m.runControl("restart"); rerr == nil {
				m.clearPendingRestart()
				m.setWatchdog(func(s *watchdogState) {
					s.LastAction = "restored last known-good config and restarted core"
					s.LastError = reason
				})
				return nil
			}
		}
	}

	// 3. No good config / restart failed: stop the broken core so the network
	// is not left in a broken state.
	out, err := m.runControl("stop")
	m.setWatchdog(func(s *watchdogState) {
		s.LastError = reason
		s.LastAction = "stopped broken core to protect network"
	})
	if err != nil {
		return fmt.Errorf("stop core failed: %v: %s", err, out)
	}
	return nil
}

func lastGoodConfigPath(dataDir, kernel string) string {
	return filepath.Join(dataDir, "last-good-"+primaryConfigName(kernel))
}

// snapshotGoodConfig copies the currently deployed primary config to the
// last-known-good slot. Best-effort; errors are ignored.
func (m *Manager) snapshotGoodConfig(kernel string) {
	etcDir := filepath.Join(m.rootDir, "etc")
	dataDir := filepath.Join(m.rootDir, "data")
	name := primaryConfigName(kernel)
	data, err := os.ReadFile(filepath.Join(etcDir, name))
	if err != nil || len(data) == 0 {
		return
	}
	_ = writeFileAtomic(lastGoodConfigPath(dataDir, kernel), data, 0o644)
}

// profileOrDefault returns the live profile or engine defaults when no config
// service is wired (tests / early boot).
func (m *Manager) profileOrDefault() engine.Profile {
	if m.cfgSvc != nil {
		return m.cfgSvc.GetProfile()
	}
	return engine.DefaultProfile()
}
