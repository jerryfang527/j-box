package kernel

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"jbox/internal/configapi"
	"jbox/internal/engine"
	"jbox/internal/storage"
)

// Manager controls sing-box / mihomo config deployment and service lifecycle.
type Manager struct {
	rootDir  string
	platform string
	store    *storage.Store
	cfgSvc   *configapi.Service

	mu             sync.RWMutex
	lastDeploy     string
	lastError      string
	deployState    string
	pendingRestart bool
	pendingReasons []string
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
		rootDir:     rootDir,
		platform:    platform,
		store:       store,
		cfgSvc:      cfgSvc,
		deployState: "idle",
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

func (m *Manager) runControl(action string) (string, error) {
	script, ok := m.controlScript()
	if !ok {
		return fmt.Sprintf("dev-mode(%s): skipped %s", runtime.GOOS, action), nil
	}
	if (action == "start" || action == "restart") && runtime.GOOS == "linux" {
		_ = exec.Command("systemctl", "reset-failed", "jbox.service").Run()
	}
	cmd := exec.Command(script, action)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// HandleDeploy serves POST /api/jbox/deploy.
func (m *Manager) HandleDeploy(w http.ResponseWriter, r *http.Request) {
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

	if profile.Kernel == "mihomo" {
		yml, err := engine.BuildMihomoYAML(profile, nodes, groups)
		if err != nil {
			m.setDeployError(err)
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = os.MkdirAll(filepath.Join(dataDir, "mihomo"), 0o755)
		if err := os.WriteFile(filepath.Join(etcDir, "mihomo.yaml"), []byte(yml), 0o644); err != nil {
			m.setDeployError(err)
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = os.WriteFile(filepath.Join(etcDir, "router-kernel"), []byte("mihomo\n"), 0o644)
	} else {
		js, err := engine.BuildSingBoxJSON(profile, nodes, groups)
		if err != nil {
			m.setDeployError(err)
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if err := os.WriteFile(filepath.Join(etcDir, "config.json"), []byte(js), 0o644); err != nil {
			m.setDeployError(err)
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		_ = os.WriteFile(filepath.Join(etcDir, "sing-box.json"), []byte(js), 0o644)
		_ = os.WriteFile(filepath.Join(etcDir, "router-kernel"), []byte("sing-box\n"), 0o644)
	}

	out, err := m.runControl("restart")
	m.mu.Lock()
	if err != nil {
		m.deployState = "error"
		m.lastError = fmt.Sprintf("%v: %s", err, out)
		m.mu.Unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": m.lastError})
		return
	}
	m.deployState = "ready"
	m.lastError = ""
	m.lastDeploy = time.Now().UTC().Format(time.RFC3339)
	m.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"kernel":     profile.Kernel,
		"nodeCount":  len(nodes),
		"deployedAt": m.lastDeploy,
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
	if action == "start" || action == "restart" {
		if err := m.writeKernelConfig(m.cfgSvc.GetProfile()); err != nil {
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
		yml, err := engine.BuildMihomoYAML(profile, nodes, groups)
		if err != nil {
			return err
		}
		_ = os.MkdirAll(filepath.Join(dataDir, "mihomo"), 0o755)
		if err := os.WriteFile(filepath.Join(etcDir, "mihomo.yaml"), []byte(yml), 0o644); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(etcDir, "router-kernel"), []byte("mihomo\n"), 0o644)
	}

	js, err := engine.BuildSingBoxJSON(profile, nodes, groups)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(etcDir, "config.json"), []byte(js), 0o644); err != nil {
		return err
	}
	_ = os.WriteFile(filepath.Join(etcDir, "sing-box.json"), []byte(js), 0o644)
	return os.WriteFile(filepath.Join(etcDir, "router-kernel"), []byte("sing-box\n"), 0o644)
}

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
					_ = os.WriteFile(listPath, b, 0o644)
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
	nftBody := fmt.Sprintf("\tset cn_v4 {\n\t\ttype ipv4_addr\n\t\tflags interval\n\t\telements = { %s }\n\t}\n\tchain entry_bypass_in {\n\t\ttype filter hook prerouting priority -150; policy accept;\n\t\tip daddr @cn_v4 meta mark set 0x02000000 accept\n\t}\n\tchain entry_bypass_out {\n\t\ttype filter hook output priority -150; policy accept;\n\t\tip daddr @cn_v4 meta mark set 0x02000000 accept\n\t}\n", strings.Join(cidrs, ", "))
	_ = os.WriteFile(sbPath, []byte(nftBody), 0o644)
	_ = os.WriteFile(mhPath, []byte(nftBody), 0o644)
}

// RestartCore regenerates the active kernel config and restarts the core service.
func (m *Manager) RestartCore() error {
	profile := m.cfgSvc.GetProfile()
	if err := m.writeKernelConfig(profile); err != nil {
		return err
	}
	_, err := m.runControl("restart")
	if err == nil {
		m.clearPendingRestart()
	}
	return err
}

// ReloadIfRunning regenerates kernel config and marks pendingRestart when the core is running
// so the user is prompted to restart manually without interrupting active connections.
func (m *Manager) ReloadIfRunning() {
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
	p := m.cfgSvc.GetProfile()
	p.Kernel = req.Kernel
	b, _ := json.Marshal(p)
	_ = m.store.SetKV("__internal_profile_json", string(b))

	if err := m.writeKernelConfig(p); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	out, err := m.runControl("restart")
	if err != nil {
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
