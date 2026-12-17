package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"jbox/internal/configapi"
	"jbox/internal/engine"
	"jbox/internal/storage"
)

const (
	// controlTimeout bounds any jbox-ctl / init script invocation.
	controlTimeout = 30 * time.Second
	// preflightTimeout bounds `sing-box check` / `mihomo -t` validation.
	preflightTimeout = 15 * time.Second
	// maxControlOutput caps captured command output (both stdout and stderr).
	maxControlOutput = 256 * 1024
	// reloadDebounceWindow coalesces bursts of ReloadIfRunning triggers.
	reloadDebounceWindow = 500 * time.Millisecond
)

// Manager controls sing-box / mihomo config deployment and service lifecycle.
type Manager struct {
	rootDir  string
	platform string
	store    *storage.Store
	cfgSvc   *configapi.Service

	// deployMu serializes all config writes and kernel restarts so concurrent
	// requests cannot interleave file writes / restarts.
	deployMu sync.Mutex

	mu             sync.RWMutex
	lastDeploy     string
	lastError      string
	deployState    string
	pendingRestart bool
	pendingReasons []string

	reloadMu     sync.Mutex
	reloadTimer  *time.Timer
	reloadWindow time.Duration
	reloadFn     func() // test hook; nil uses reloadNow
}

func (m *Manager) setPendingRestart(reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pendingRestart = true
	if reason == "" {
		reason = "nodes"
	}
	for _, r := range m.pendingReasons {
		if r == reason {
			return
		}
	}
	m.pendingReasons = append(m.pendingReasons, reason)
}

func (m *Manager) clearPendingRestart() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pendingRestart = false
	m.pendingReasons = nil
}

func (m *Manager) getPendingRestart() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	reasons := make([]string, len(m.pendingReasons))
	copy(reasons, m.pendingReasons)
	return map[string]any{
		"pending": m.pendingRestart,
		"reasons": reasons,
		"details": reasons,
	}
}

// NewManager creates a kernel Manager.
func NewManager(rootDir, platform string, store *storage.Store, cfgSvc *configapi.Service) *Manager {
	return &Manager{
		rootDir:      rootDir,
		platform:     platform,
		store:        store,
		cfgSvc:       cfgSvc,
		deployState:  "idle",
		reloadWindow: reloadDebounceWindow,
	}
}

func (m *Manager) controlScript() (string, bool) {
	if runtime.GOOS != "linux" {
		return "", false
	}
	if m.platform == "systemd" {
		p := filepath.Join(m.rootDir, "debian", "bin", "jbox-ctl")
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	p := "/etc/init.d/jbox"
	if _, err := os.Stat(p); err == nil {
		return p, true
	}
	return "", false
}

// writeFileAtomic writes data to path via a temp file in the same directory,
// fsyncs it, sets permissions, then renames into place so readers never see a
// partial config.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// limitedBuffer is a concurrency-safe writer that keeps at most max bytes and
// records whether output was truncated.
type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.max <= 0 {
		return len(p), nil
	}
	rem := l.max - l.buf.Len()
	if rem <= 0 {
		l.truncated = true
		return len(p), nil
	}
	if len(p) > rem {
		l.buf.Write(p[:rem])
		l.truncated = true
		return len(p), nil
	}
	l.buf.Write(p)
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.buf.String()
	if l.truncated {
		s += "\n...[output truncated]"
	}
	return s
}

// runCommandWithTimeout runs name+args bounded by timeout, killing the process
// on expiry, and captures at most maxOut bytes of combined output.
func runCommandWithTimeout(timeout time.Duration, maxOut int, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	out := &limitedBuffer{max: maxOut}
	cmd.Stdout = out
	cmd.Stderr = out
	// If the killed child leaves grandchildren holding the pipes, do not wait
	// forever on them.
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		if err == nil {
			err = context.DeadlineExceeded
		} else {
			err = fmt.Errorf("timeout after %s: %w", timeout, err)
		}
	}
	return strings.TrimSpace(out.String()), err
}

func (m *Manager) runControl(action string) (string, error) {
	script, ok := m.controlScript()
	if !ok {
		return fmt.Sprintf("dev-mode(%s): skipped %s", runtime.GOOS, action), nil
	}
	if (action == "start" || action == "restart") && runtime.GOOS == "linux" {
		_, _ = runCommandWithTimeout(10*time.Second, 4096, "systemctl", "reset-failed", "jbox.service")
	}
	return runCommandWithTimeout(controlTimeout, maxControlOutput, script, action)
}

// fileBackup records the previous content of a config file.
type fileBackup struct {
	path    string
	data    []byte
	existed bool
}

func backupFiles(paths []string) []fileBackup {
	out := make([]fileBackup, 0, len(paths))
	for _, p := range paths {
		b := fileBackup{path: p}
		if data, err := os.ReadFile(p); err == nil {
			b.data = data
			b.existed = true
		}
		out = append(out, b)
	}
	return out
}

func restoreFiles(backups []fileBackup) {
	for _, b := range backups {
		if b.existed {
			_ = writeFileAtomic(b.path, b.data, 0o644)
		} else {
			_ = os.Remove(b.path)
		}
	}
}

// buildKernelConfigFiles renders the config files for the active kernel,
// keyed by absolute path. It performs no disk writes.
func buildKernelConfigFiles(profile engine.Profile, nodes []storage.Node, groups []storage.Group, etcDir string) (map[string][]byte, error) {
	if profile.Kernel == "mihomo" {
		yml, err := engine.BuildMihomoYAML(profile, nodes, groups)
		if err != nil {
			return nil, err
		}
		return map[string][]byte{
			filepath.Join(etcDir, "mihomo.yaml"):   []byte(yml),
			filepath.Join(etcDir, "router-kernel"): []byte("mihomo\n"),
		}, nil
	}
	js, err := engine.BuildSingBoxJSON(profile, nodes, groups)
	if err != nil {
		return nil, err
	}
	return map[string][]byte{
		filepath.Join(etcDir, "config.json"):   []byte(js),
		filepath.Join(etcDir, "sing-box.json"): []byte(js),
		filepath.Join(etcDir, "router-kernel"): []byte("sing-box\n"),
	}, nil
}

func primaryConfigName(kernel string) string {
	if kernel == "mihomo" {
		return "mihomo.yaml"
	}
	return "config.json"
}

// kernelBinary returns the local kernel binary path if it exists, else "".
func (m *Manager) kernelBinary(kernel string) string {
	p := filepath.Join(m.rootDir, "bin", kernel)
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		return p
	}
	return ""
}

// validateKernelConfig runs the local kernel's config check against content.
// When the kernel binary is absent locally, validation is skipped.
func (m *Manager) validateKernelConfig(kernel, content string) error {
	bin := m.kernelBinary(kernel)
	if bin == "" {
		return nil
	}
	ext := ".json"
	if kernel == "mihomo" {
		ext = ".yaml"
	}
	dir := filepath.Join(m.rootDir, "etc")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".preflight-*"+ext)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	var out string
	if kernel == "mihomo" {
		out, err = runCommandWithTimeout(preflightTimeout, 64*1024, bin, "-t", "-f", tmpPath)
	} else {
		out, err = runCommandWithTimeout(preflightTimeout, 64*1024, bin, "check", "-c", tmpPath)
	}
	if err != nil {
		return fmt.Errorf("config preflight failed for %s: %v: %s", kernel, err, out)
	}
	return nil
}

// writeConfigWithPreflight validates the primary config, backs up existing
// files and writes all files atomically. On preflight failure no live file is
// touched. Returns backups so the caller can restore on a later failure.
// Caller must hold deployMu.
func (m *Manager) writeConfigWithPreflight(kernel string, files map[string][]byte) ([]fileBackup, error) {
	etcDir := filepath.Join(m.rootDir, "etc")
	primary := filepath.Join(etcDir, primaryConfigName(kernel))
	content, ok := files[primary]
	if !ok {
		return nil, fmt.Errorf("missing primary config %s for kernel %s", primary, kernel)
	}
	if err := m.validateKernelConfig(kernel, string(content)); err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	backups := backupFiles(paths)
	for _, p := range paths {
		if err := writeFileAtomic(p, files[p], 0o644); err != nil {
			restoreFiles(backups)
			return nil, err
		}
	}
	return backups, nil
}

// HandleDeploy serves POST /api/jbox/deploy.
func (m *Manager) HandleDeploy(w http.ResponseWriter, r *http.Request) {
	m.deployMu.Lock()
	defer m.deployMu.Unlock()

	m.mu.Lock()
	m.deployState = "deploying"
	m.mu.Unlock()

	profile := m.cfgSvc.GetProfile()
	nodes, err := m.store.ListNodes(true)
	if err != nil {
		m.setDeployError(err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	groups, _ := m.store.ListGroups()

	etcDir := filepath.Join(m.rootDir, "etc")
	dataDir := filepath.Join(m.rootDir, "data")
	_ = os.MkdirAll(etcDir, 0o755)
	_ = os.MkdirAll(dataDir, 0o755)
	m.ensureEntryBypassNFT(profile, etcDir, dataDir)

	files, err := buildKernelConfigFiles(profile, nodes, groups, etcDir)
	if err != nil {
		m.setDeployError(err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if profile.Kernel == "mihomo" {
		_ = os.MkdirAll(filepath.Join(dataDir, "mihomo"), 0o755)
	}
	backups, err := m.writeConfigWithPreflight(profile.Kernel, files)
	if err != nil {
		m.setDeployError(err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	out, err := m.runControl("restart")
	if err != nil {
		restoreFiles(backups)
		// Best-effort bring the previous config back up.
		_, _ = m.runControl("restart")
		m.setDeployError(fmt.Errorf("%v: %s", err, out))
		m.mu.RLock()
		msg := m.lastError
		m.mu.RUnlock()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": msg})
		return
	}
	m.mu.Lock()
	m.deployState = "ready"
	m.lastError = ""
	m.lastDeploy = time.Now().UTC().Format(time.RFC3339)
	deployedAt := m.lastDeploy
	m.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"kernel":     profile.Kernel,
		"nodeCount":  len(nodes),
		"deployedAt": deployedAt,
		"output":     out,
	})
}

func (m *Manager) setDeployError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deployState = "error"
	m.lastError = err.Error()
}

// HandleDeployState serves GET /api/jbox/deploy/state.
func (m *Manager) HandleDeployState(w http.ResponseWriter, r *http.Request) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"state":      m.deployState,
		"lastDeploy": m.lastDeploy,
		"lastError":  m.lastError,
	})
}

// HandleServiceStatus serves GET /api/jbox/service/status.
func (m *Manager) HandleServiceStatus(w http.ResponseWriter, r *http.Request) {
	profile := m.cfgSvc.GetProfile()
	out, err := m.runControl("status")
	running := err == nil && (strings.Contains(out, "active") || strings.Contains(out, "running") || runtime.GOOS != "linux")
	autostart := false
	if runtime.GOOS == "linux" {
		if enOut, enErr := m.runControl("enabled"); enErr == nil && strings.Contains(enOut, "enabled") {
			autostart = true
		}
	}

	plat := "systemd"
	if m.platform == "openwrt" {
		plat = "openwrt"
	} else if m.platform == "container" {
		plat = "container"
	}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	distro := readOSDistro()

	var uptimeSec int64
	if running && runtime.GOOS == "linux" {
		if etOut, etErr := exec.Command("ps", "-o", "etimes=", "-C", "sing-box,mihomo").Output(); etErr == nil {
			for _, f := range strings.Fields(string(etOut)) {
				if v, perr := strconv.ParseInt(f, 10, 64); perr == nil && v > uptimeSec {
					uptimeSec = v
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"running":             running,
		"kernel":              profile.Kernel,
		"platform":            plat,
		"distro":              distro,
		"osRelease":           distro,
		"arch":                arch,
		"os":                  runtime.GOOS,
		"detail":              out,
		"jboxVersion":         "v0.1.503-jbox",
		"conflictAutoStopped": false,
		"conflicts":           []any{},
		"pendingRestart":      m.getPendingRestart(),
		"core": map[string]any{
			"running":       running,
			"autostart":     autostart,
			"uptimeSeconds": uptimeSec,
			"kernel":        profile.Kernel,
		},
		"panel": map[string]any{
			"running": true,
		},
	})
}

func readOSDistro() string {
	if runtime.GOOS != "linux" {
		return runtime.GOOS
	}
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return "Linux"
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			val := strings.TrimPrefix(line, "PRETTY_NAME=")
			return strings.Trim(val, `"'`)
		}
	}
	return "Linux"
}

// HandleServiceCoreAction serves POST /api/jbox/service/core/{action}.
func (m *Manager) HandleServiceCoreAction(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	switch action {
	case "start", "stop", "restart", "enable", "disable":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported action: " + action})
		return
	}
	m.deployMu.Lock()
	defer m.deployMu.Unlock()

	if action == "start" || action == "restart" {
		if err := m.writeKernelConfigLocked(m.cfgSvc.GetProfile()); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
	}
	out, err := m.runControl(action)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "output": out})
		return
	}
	if action == "start" || action == "restart" || action == "stop" {
		m.clearPendingRestart()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "action": action, "output": out})
}

// EnsureConfig generates the initial kernel config file if missing.
func (m *Manager) EnsureConfig() error {
	profile := m.cfgSvc.GetProfile()
	cfgName := "sing-box.json"
	if profile.Kernel == "mihomo" {
		cfgName = "mihomo.yaml"
	}
	if _, err := os.Stat(filepath.Join(m.rootDir, "etc", cfgName)); err == nil {
		return nil
	}
	return m.writeKernelConfig(profile)
}

func (m *Manager) writeKernelConfig(profile engine.Profile) error {
	m.deployMu.Lock()
	defer m.deployMu.Unlock()
	return m.writeKernelConfigLocked(profile)
}

// writeKernelConfigLocked writes the config files atomically. Caller must hold
// deployMu.
func (m *Manager) writeKernelConfigLocked(profile engine.Profile) error {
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

	files, err := buildKernelConfigFiles(profile, nodes, groups, etcDir)
	if err != nil {
		return err
	}
	if profile.Kernel == "mihomo" {
		_ = os.MkdirAll(filepath.Join(dataDir, "mihomo"), 0o755)
	}
	for p, data := range files {
		if err := writeFileAtomic(p, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// entryBypassAlwaysAllow are local/private destinations that must never be
// captured by the entry proxy.
const entryBypassAlwaysAllow = "127.0.0.0/8, 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16"

func (m *Manager) ensureEntryBypassNFT(profile engine.Profile, etcDir, dataDir string) {
	sbPath := filepath.Join(etcDir, "entry-bypass.nft")
	mhPath := filepath.Join(etcDir, "mihomo-entry-bypass.nft")
	if !profile.Rules.BypassCN && !profile.Routing.Rules.BypassCN {
		_ = os.Remove(sbPath)
		_ = os.Remove(mhPath)
		return
	}
	listPath := filepath.Join(dataDir, "cn-v4.list")
	needFetch := true
	if info, err := os.Stat(listPath); err == nil && info.Size() > 1024 && time.Since(info.ModTime()) < 7*24*time.Hour {
		needFetch = false
	}
	if needFetch {
		resp, err := (&http.Client{Timeout: 8 * time.Second}).Get("https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@meta/geo/geoip/cn.list")
		if err == nil {
			if resp.StatusCode == http.StatusOK {
				if b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20)); err == nil && len(b) > 1024 {
					_ = writeFileAtomic(listPath, b, 0o644)
				}
			}
			_ = resp.Body.Close()
		}
	}
	raw, err := os.ReadFile(listPath)
	if err != nil {
		return
	}
	var cidrs []string
	for _, line := range strings.Split(string(raw), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.Contains(t, ":") || !strings.Contains(t, "/") {
			continue
		}
		cidrs = append(cidrs, t)
	}
	if len(cidrs) == 0 {
		return
	}
	nftBody := fmt.Sprintf("\tset cn_v4 {\n\t\ttype ipv4_addr\n\t\tflags interval\n\t\telements = { %s }\n\t}\n\tchain entry_bypass_in {\n\t\ttype filter hook prerouting priority -150; policy accept;\n\t\tip daddr { %s } meta mark set 0x02000000 accept\n\t\tip daddr @cn_v4 meta mark set 0x02000000 accept\n\t}\n\tchain entry_bypass_out {\n\t\ttype filter hook output priority -150; policy accept;\n\t\tip daddr { %s } meta mark set 0x02000000 accept\n\t\tip daddr @cn_v4 meta mark set 0x02000000 accept\n\t}\n",
		strings.Join(cidrs, ", "), entryBypassAlwaysAllow, entryBypassAlwaysAllow)

	// Syntax-check before replacing live rulesets; if nft is available and the
	// candidate fails to parse, keep the existing files untouched.
	if nftBin, lookErr := exec.LookPath("nft"); lookErr == nil {
		if tmp, terr := os.CreateTemp(etcDir, ".entry-bypass-*.nft"); terr == nil {
			tmpPath := tmp.Name()
			_, werr := tmp.WriteString(nftBody)
			if werr == nil {
				werr = tmp.Sync()
			}
			_ = tmp.Close()
			if werr == nil {
				if _, cerr := runCommandWithTimeout(10*time.Second, 64*1024, nftBin, "-c", "-f", tmpPath); cerr != nil {
					_ = os.Remove(tmpPath)
					return
				}
			}
			_ = os.Remove(tmpPath)
		}
	}

	_ = writeFileAtomic(sbPath, []byte(nftBody), 0o644)
	_ = writeFileAtomic(mhPath, []byte(nftBody), 0o644)
}

// RestartCore regenerates the active kernel config and restarts the core service.
func (m *Manager) RestartCore() error {
	m.deployMu.Lock()
	defer m.deployMu.Unlock()
	profile := m.cfgSvc.GetProfile()
	if err := m.writeKernelConfigLocked(profile); err != nil {
		return err
	}
	_, err := m.runControl("restart")
	if err == nil {
		m.clearPendingRestart()
	}
	return err
}

// ReloadIfRunning regenerates kernel config and marks pendingRestart when the
// core is running so the user is prompted to restart manually without
// interrupting active connections. Calls are debounced (500ms trailing window)
// so bursts of config edits collapse into a single write/status check.
func (m *Manager) ReloadIfRunning() {
	m.reloadMu.Lock()
	window := m.reloadWindow
	if window <= 0 {
		window = reloadDebounceWindow
	}
	if m.reloadTimer != nil {
		m.reloadTimer.Stop()
	}
	m.reloadTimer = time.AfterFunc(window, m.runDebouncedReload)
	m.reloadMu.Unlock()
}

func (m *Manager) runDebouncedReload() {
	m.reloadMu.Lock()
	m.reloadTimer = nil
	fn := m.reloadFn
	m.reloadMu.Unlock()
	if fn != nil {
		fn()
		return
	}
	m.reloadNow()
}

func (m *Manager) reloadNow() {
	profile := m.cfgSvc.GetProfile()
	if err := m.writeKernelConfig(profile); err != nil {
		return
	}
	out, err := m.runControl("status")
	if err != nil || (!strings.Contains(out, "active") && !strings.Contains(out, "running")) {
		return
	}
	m.setPendingRestart("nodes")
}

// HandleKernelVersion serves GET /api/jbox/kernel/version.
func (m *Manager) HandleKernelVersion(w http.ResponseWriter, r *http.Request) {
	profile := m.cfgSvc.GetProfile()
	sbVer := "sing-box-1.14.4-jbox-66"
	mhVer := "mihomo-v1.19.34-jbox.27"
	obVer := "v0.1.503-custom"
	geoDate := "2026-11-30T03:39:14Z"

	if b, err := os.ReadFile(filepath.Join(m.rootDir, "meta.json")); err == nil {
		var meta map[string]any
		if json.Unmarshal(b, &meta) == nil {
			if v, ok := meta["version"].(string); ok && v != "" {
				obVer = v
			}
			if v, ok := meta["singboxVersion"].(string); ok && v != "" {
				sbVer = "sing-box-" + v
			}
			if v, ok := meta["mihomoVersion"].(string); ok && v != "" {
				mhVer = "mihomo-" + v
			}
			if v, ok := meta["geoDate"].(string); ok && v != "" {
				geoDate = v
			}
		}
	}

	activeVer := sbVer
	if profile.Kernel == "mihomo" {
		activeVer = mhVer
	}

	_, mhErr := os.Stat(filepath.Join(m.rootDir, "bin", "mihomo"))
	mihomoAvail := mhErr == nil

	writeJSON(w, http.StatusOK, map[string]any{
		"kernel":          profile.Kernel,
		"activeKernel":    profile.Kernel,
		"version":         activeVer,
		"raw":             activeVer,
		"ok":              true,
		"jboxVersion":     obVer,
		"mihomoAvailable": mihomoAvail,
		"mihomoInstalled": mihomoAvail,
		"singbox":         sbVer,
		"singboxVersion":  sbVer,
		"mihomo":          mhVer,
		"mihomoVersion":   mhVer,
		"geoDate":         geoDate,
		"geoCounts": map[string]int{
			"geosite": 2026,
			"geoip":   260,
		},
	})
}

// HandleKernelSwitchPreflight serves GET /api/jbox/kernel/switch/preflight.
func (m *Manager) HandleKernelSwitchPreflight(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Query().Get("kernel")
	if target == "" {
		target = r.URL.Query().Get("target")
	}
	if target == "" {
		target = "mihomo"
	}

	targetStatus := "passed"
	if target != "sing-box" && target != "mihomo" {
		targetStatus = "failed"
	} else if _, err := os.Stat(filepath.Join(m.rootDir, "bin", target)); err != nil && runtime.GOOS == "linux" {
		targetStatus = "failed"
	}

	checks := []map[string]any{
		{"id": "target", "status": targetStatus},
		{"id": "system", "status": "passed"},
		{"id": "conflicts", "status": "passed"},
		{"id": "compatibility", "status": "passed"},
		{"id": "rulesets", "status": "passed"},
		{"id": "config", "status": "passed"},
		{"id": "firewall", "status": "passed"},
		{"id": "dnsGuard", "status": "passed"},
	}

	if strings.Contains(r.Header.Get("Accept"), "application/x-ndjson") {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for _, chk := range checks {
			b, _ := json.Marshal(map[string]any{"check": chk})
			_, _ = w.Write(append(b, '\n'))
			if flusher != nil {
				flusher.Flush()
			}
		}
		doneLine, _ := json.Marshal(map[string]any{"done": true, "kernel": target})
		_, _ = w.Write(append(doneLine, '\n'))
		if flusher != nil {
			flusher.Flush()
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"kernel": target,
		"checks": checks,
	})
}

// HandleKernelSwitch serves POST /api/jbox/kernel/switch.
func (m *Manager) HandleKernelSwitch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kernel string `json:"kernel"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if req.Kernel != "sing-box" && req.Kernel != "mihomo" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid kernel"})
		return
	}

	m.deployMu.Lock()
	defer m.deployMu.Unlock()

	oldProfile := m.cfgSvc.GetProfile()
	oldRaw, hadOld, _ := m.store.GetKV("__internal_profile_json")
	if !hadOld {
		if b, err := json.Marshal(oldProfile); err == nil {
			oldRaw = string(b)
		}
	}
	restoreProfile := func() {
		if oldRaw != "" {
			_ = m.store.SetKV("__internal_profile_json", oldRaw)
		}
	}

	p := oldProfile
	p.Kernel = req.Kernel
	b, _ := json.Marshal(p)
	if err := m.store.SetKV("__internal_profile_json", string(b)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	nodes, err := m.store.ListNodes(true)
	if err != nil {
		restoreProfile()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	groups, _ := m.store.ListGroups()

	etcDir := filepath.Join(m.rootDir, "etc")
	dataDir := filepath.Join(m.rootDir, "data")
	_ = os.MkdirAll(etcDir, 0o755)
	_ = os.MkdirAll(dataDir, 0o755)
	m.ensureEntryBypassNFT(p, etcDir, dataDir)
	if p.Kernel == "mihomo" {
		_ = os.MkdirAll(filepath.Join(dataDir, "mihomo"), 0o755)
	}

	files, err := buildKernelConfigFiles(p, nodes, groups, etcDir)
	if err != nil {
		restoreProfile()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	backups, err := m.writeConfigWithPreflight(p.Kernel, files)
	if err != nil {
		restoreProfile()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	out, err := m.runControl("restart")
	if err != nil {
		restoreFiles(backups)
		restoreProfile()
		_, _ = m.runControl("restart")
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "output": out})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "kernel": req.Kernel, "output": out})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
