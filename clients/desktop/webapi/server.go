// Package webapi exposes the J-Box desktop client as a local REST JSON API.
// The desktop frontend (served from the embedded dist bundle) talks to this
// API on 127.0.0.1; it never touches the store, controller or platform
// hooks directly.
package webapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"jbox/clients/core/store"
	"jbox/clients/core/updater"
	"jbox/clients/daemon/controller"
	"jbox/clients/daemon/platform"
)

// DefaultLogLines is the number of kernel log lines returned by
// GET /api/logs.
const DefaultLogLines = 200

// Server serves the desktop REST API and (optionally) the embedded frontend.
// It is safe for concurrent use: every request is handled against the
// controller and store, which serialise their own state.
type Server struct {
	ctrl       *controller.Controller
	st         *store.Store
	hooks      platform.SystemHooks
	appVersion string
	dist       fs.FS

	// onQuit is invoked when the frontend asks the app to terminate. It is
	// optional (nil by default) and guarded by onQuitMu because the quit
	// handler fires it from a goroutine.
	onQuitMu sync.RWMutex
	onQuit   func()
}

// New creates a Server. dist may be nil, in which case non-API routes return
// a small JSON hint instead of the frontend.
func New(ctrl *controller.Controller, st *store.Store, hooks platform.SystemHooks, appVersion string, dist fs.FS) *Server {
	return &Server{
		ctrl:       ctrl,
		st:         st,
		hooks:      hooks,
		appVersion: appVersion,
		dist:       dist,
	}
}

// statusResponse embeds the controller snapshot inline so the JSON body is
// the snapshot plus two extra keys.
type statusResponse struct {
	controller.Snapshot
	Prefs      store.Preferences `json:"prefs"`
	AppVersion string            `json:"appVersion"`
}

// profileView is a ServerProfile safe to hand to the frontend: the pairing
// token is never transmitted, only its length.
type profileView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	ServerURL  string `json:"serverUrl"`
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	RouterID   string `json:"routerId"`
	RouterName string `json:"routerName"`
	Token      string `json:"token"`
	TokenSet   bool   `json:"tokenSet"`
	TokenLen   int    `json:"tokenLength"`
	LastSyncAt string `json:"lastSyncAt"`
	SyncError  string `json:"syncError"`
	Offline    bool   `json:"offline"`
}

// Handler returns the fully wired HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("POST /api/connect", s.handleConnect)
	mux.HandleFunc("POST /api/disconnect", s.handleDisconnect)
	mux.HandleFunc("POST /api/switch-kernel", s.handleSwitchKernel)
	mux.HandleFunc("POST /api/switch-mode", s.handleSwitchMode)

	mux.HandleFunc("GET /api/profiles", s.handleListProfiles)
	mux.HandleFunc("POST /api/profiles/pair", s.handlePairProfile)
	mux.HandleFunc("POST /api/profiles/import", s.handleImportProfile)
	mux.HandleFunc("POST /api/profiles/{id}/sync", s.handleSyncProfile)
	mux.HandleFunc("POST /api/profiles/{id}/activate", s.handleActivateProfile)
	mux.HandleFunc("DELETE /api/profiles/{id}", s.handleDeleteProfile)

	mux.HandleFunc("GET /api/prefs", s.handleGetPrefs)
	mux.HandleFunc("PUT /api/prefs", s.handlePutPrefs)

	mux.HandleFunc("GET /api/proxies", s.handleGetProxies)
	mux.HandleFunc("PUT /api/proxies/select", s.handleSelectProxy)
	mux.HandleFunc("POST /api/proxies/delay", s.handleProxyDelay)
	mux.HandleFunc("PUT /api/groups/mode", s.handleUpdateGroupMode)

	mux.HandleFunc("GET /api/dns", s.handleGetDNS)
	mux.HandleFunc("PUT /api/dns", s.handlePutDNS)

	mux.HandleFunc("GET /api/connections", s.handleGetConnections)
	mux.HandleFunc("DELETE /api/connections", s.handleCloseAllConnections)
	mux.HandleFunc("DELETE /api/connections/{id}", s.handleCloseConnection)

	mux.HandleFunc("GET /api/traffic", s.handleTraffic)
	mux.HandleFunc("GET /api/logs", s.handleLogs)

	mux.HandleFunc("GET /api/update/check", s.handleUpdateCheck)
	mux.HandleFunc("POST /api/update/install", s.handleUpdateInstall)

	mux.HandleFunc("POST /api/quit", s.handleQuit)

	mux.HandleFunc("/", s.handleFallback)
	return mux
}

// --- status / lifecycle ---

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, statusResponse{
		Snapshot:   s.ctrl.Status(),
		Prefs:      s.st.GetPrefs(),
		AppVersion: s.appVersion,
	})
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.Connect(context.Background()); err != nil {
		snap := s.ctrl.Status()
		snap.LastError = err.Error()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "status": snap})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": s.ctrl.Status()})
}

func (s *Server) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.Disconnect(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "status": s.ctrl.Status()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": s.ctrl.Status()})
}

type switchRequest struct {
	Kernel string `json:"kernel"`
	Mode   string `json:"mode"`
}

func (s *Server) handleSwitchKernel(w http.ResponseWriter, r *http.Request) {
	var req switchRequest
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.ctrl.SwitchKernel(context.Background(), req.Kernel); err != nil {
		code := http.StatusInternalServerError
		if strings.Contains(err.Error(), "unsupported kernel") {
			code = http.StatusBadRequest
		}
		writeJSON(w, code, map[string]any{"error": err.Error(), "status": s.ctrl.Status()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": s.ctrl.Status()})
}

func (s *Server) handleSwitchMode(w http.ResponseWriter, r *http.Request) {
	var req switchRequest
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.ctrl.SwitchProxyMode(context.Background(), req.Mode); err != nil {
		code := http.StatusInternalServerError
		if strings.Contains(err.Error(), "unsupported proxy mode") {
			code = http.StatusBadRequest
		}
		writeJSON(w, code, map[string]any{"error": err.Error(), "status": s.ctrl.Status()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": s.ctrl.Status()})
}

// SetOnQuit registers the callback fired by POST /api/quit. Passing nil
// clears the callback (the default state).
func (s *Server) SetOnQuit(fn func()) {
	s.onQuitMu.Lock()
	s.onQuit = fn
	s.onQuitMu.Unlock()
}

// quitCallback returns the registered quit callback, or nil.
func (s *Server) quitCallback() func() {
	s.onQuitMu.RLock()
	defer s.onQuitMu.RUnlock()
	return s.onQuit
}

// handleQuit acknowledges the request immediately and then triggers the
// quit callback asynchronously: the frontend closes its window right after
// the response arrives, and the callback tears the process down.
func (s *Server) handleQuit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	if fn := s.quitCallback(); fn != nil {
		go func() {
			time.Sleep(150 * time.Millisecond)
			fn()
		}()
	}
}

// --- profiles ---

func viewOf(p store.ServerProfile) profileView {
	return profileView{
		ID:         p.ID,
		Name:       p.Name,
		ServerURL:  p.ServerURL,
		DeviceID:   p.DeviceID,
		DeviceName: p.DeviceName,
		RouterID:   p.RouterID,
		RouterName: p.RouterName,
		Token:      "",
		TokenSet:   p.Token != "",
		TokenLen:   len(p.Token),
		LastSyncAt: p.LastSyncAt,
		SyncError:  p.SyncError,
		Offline:    strings.TrimSpace(p.ServerURL) == "",
	}
}

func (s *Server) handleListProfiles(w http.ResponseWriter, r *http.Request) {
	profiles := s.st.ListProfiles()
	out := make([]profileView, len(profiles))
	for i, p := range profiles {
		out[i] = viewOf(p)
	}
	writeJSON(w, http.StatusOK, map[string]any{"profiles": out})
}

type pairRequest struct {
	Link        string `json:"link"`
	PairingCode string `json:"pairingCode"`
	DeviceName  string `json:"deviceName"`
}

func (s *Server) handlePairProfile(w http.ResponseWriter, r *http.Request) {
	var req pairRequest
	if !readJSON(w, r, &req) {
		return
	}
	profile, err := s.ctrl.PairAndSync(r.Context(), req.Link, req.PairingCode, req.DeviceName, s.appVersion)
	if err != nil {
		code := http.StatusInternalServerError
		if strings.Contains(err.Error(), "parse") || strings.Contains(err.Error(), "link") {
			code = http.StatusBadRequest
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"profile": viewOf(*profile)})
}

const maxImportBytes = 32 << 20 // 32 MiB, matching server backup import limit

func (s *Server) handleImportProfile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxImportBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "读取配置文件失败: " + err.Error()})
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	profile, err := s.ctrl.ImportBackup(data, name)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	nodeCount := 0
	groupCount := 0
	if profile.Bundle != nil {
		nodeCount = len(profile.Bundle.Nodes)
		groupCount = len(profile.Bundle.Groups)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"profile":    viewOf(*profile),
		"nodeCount":  nodeCount,
		"groupCount": groupCount,
	})
}

func (s *Server) handleSyncProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	profile, err := s.ctrl.SyncProfile(r.Context(), id)
	if err != nil {
		if errors.Is(err, controller.ErrConnectedCannotSync) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
			return
		}
		if errors.Is(err, controller.ErrOfflineProfileCannotSync) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "离线导入的配置未绑定路由器，请重新导入备份文件以更新"})
			return
		}
		code := http.StatusInternalServerError
		if strings.Contains(err.Error(), "unknown profile") {
			code = http.StatusNotFound
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"profile": viewOf(*profile)})
}

func (s *Server) handleActivateProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.st.GetProfile(id); !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "unknown profile " + id})
		return
	}
	prefs := s.st.GetPrefs()
	prefs.ActiveProfileID = id
	if err := s.st.SavePrefs(prefs); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.ctrl.ClearKernelCaches()
	writeJSON(w, http.StatusOK, map[string]any{"status": s.ctrl.Status()})
}

func (s *Server) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.st.GetProfile(id); !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "unknown profile " + id})
		return
	}
	if err := s.st.DeleteProfile(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	// Drop the active reference if it pointed at the deleted profile.
	prefs := s.st.GetPrefs()
	if prefs.ActiveProfileID == id {
		prefs.ActiveProfileID = ""
		if err := s.st.SavePrefs(prefs); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- preferences ---

func (s *Server) handleGetPrefs(w http.ResponseWriter, r *http.Request) {
	prefs := s.st.GetPrefs()
	// Do not leak the controller secret to the frontend.
	if prefs.ControllerSecret != "" {
		prefs.ControllerSecret = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{"prefs": prefs})
}

// prefsPatch carries optional fields; only fields present in the JSON body
// are applied, so a partial update never clobbers other settings.
type prefsPatch struct {
	Theme          *string   `json:"theme"`
	Language       *string   `json:"language"`
	DirectDNSMode  *string   `json:"directDnsMode"`
	MixedPort      *int      `json:"mixedPort"`
	SingBoxPath    *string   `json:"singBoxPath"`
	MihomoPath     *string   `json:"mihomoPath"`
	AutoStart      *bool     `json:"autoStart"`
	PauseWiFiSsids *[]string `json:"pauseWifiSsids"`
}

const autoStartName = "JBoxClient"

func (s *Server) handlePutPrefs(w http.ResponseWriter, r *http.Request) {
	var patch prefsPatch
	if !readJSON(w, r, &patch) {
		return
	}

	prefs := s.st.GetPrefs()
	if patch.Theme != nil {
		prefs.Theme = strings.TrimSpace(*patch.Theme)
	}
	if patch.Language != nil {
		prefs.Language = strings.TrimSpace(*patch.Language)
	}
	if patch.DirectDNSMode != nil {
		prefs.DirectDNSMode = strings.TrimSpace(*patch.DirectDNSMode)
	}
	if patch.MixedPort != nil {
		if *patch.MixedPort <= 0 || *patch.MixedPort > 65535 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "mixedPort out of range"})
			return
		}
		prefs.MixedPort = *patch.MixedPort
	}
	if patch.SingBoxPath != nil {
		prefs.SingBoxPath = strings.TrimSpace(*patch.SingBoxPath)
	}
	if patch.MihomoPath != nil {
		prefs.MihomoPath = strings.TrimSpace(*patch.MihomoPath)
	}
	if patch.PauseWiFiSsids != nil {
		ssids := make([]string, 0, len(*patch.PauseWiFiSsids))
		for _, ssid := range *patch.PauseWiFiSsids {
			if trimmed := strings.TrimSpace(ssid); trimmed != "" {
				ssids = append(ssids, trimmed)
			}
		}
		prefs.PauseWiFiSSIDs = ssids
	}

	if patch.AutoStart != nil && *patch.AutoStart != prefs.AutoStart {
		exePath := ""
		if exe, err := os.Executable(); err == nil {
			exePath = exe
		}
		if err := s.hooks.SetAutoStart(autoStartName, exePath, *patch.AutoStart); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "set auto-start: " + err.Error()})
			return
		}
		prefs.AutoStart = *patch.AutoStart
	}

	if err := s.st.SavePrefs(prefs); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	prefs.ControllerSecret = ""
	writeJSON(w, http.StatusOK, map[string]any{"prefs": prefs})
}

// --- DNS settings ---

func (s *Server) handleGetDNS(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.ctrl.DNSSettings())
}

// updateDNSRequest is the payload of PUT /api/dns.
type updateDNSRequest struct {
	DirectDNSMode string `json:"directDnsMode"`
	DirectDNS     string `json:"directDns"`
	ProxyDNS      string `json:"proxyDns"`
	FakeIP        bool   `json:"fakeIp"`
}

func (s *Server) handlePutDNS(w http.ResponseWriter, r *http.Request) {
	var req updateDNSRequest
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.ctrl.UpdateDNSSettings(context.Background(), req.DirectDNSMode, req.DirectDNS, req.ProxyDNS, req.FakeIP); err != nil {
		code := http.StatusInternalServerError
		if strings.Contains(err.Error(), "unsupported direct dns mode") {
			code = http.StatusBadRequest
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.ctrl.DNSSettings())
}

// --- Clash API passthroughs ---

// kernelRunning reports whether the kernel is believed to be up. Traffic and
// proxies endpoints fall back to safe empty answers when it is not.
func (s *Server) kernelRunning() bool {
	return s.ctrl.Status().State == controller.StateConnected
}

func (s *Server) handleGetProxies(w http.ResponseWriter, r *http.Request) {
	groupModes := s.ctrl.GroupModes()
	if !s.kernelRunning() {
		writeJSON(w, http.StatusOK, map[string]any{"running": false, "proxies": map[string]any{}, "groupModes": groupModes})
		return
	}
	proxies, err := s.ctrl.ClashClient().GetProxies(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"running": true, "proxies": proxies, "groupModes": groupModes})
}

// updateGroupModeRequest is the payload of PUT /api/groups/mode.
type updateGroupModeRequest struct {
	Name string `json:"name"`
	Mode string `json:"mode"`
}

// handleUpdateGroupMode persists the policy type of one group in the active
// profile and hot-restarts the kernel when it is running.
func (s *Server) handleUpdateGroupMode(w http.ResponseWriter, r *http.Request) {
	var req updateGroupModeRequest
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.ctrl.UpdateGroupMode(context.Background(), req.Name, req.Mode); err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, controller.ErrNoActiveProfile):
			status = http.StatusConflict
		case strings.Contains(err.Error(), "kernel"), strings.Contains(err.Error(), "start kernel"):
			status = http.StatusBadGateway
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"name":       req.Name,
		"mode":       req.Mode,
		"groupModes": s.ctrl.GroupModes(),
	})
}

type selectProxyRequest struct {
	Group string `json:"group"`
	Name  string `json:"name"`
}

func (s *Server) handleSelectProxy(w http.ResponseWriter, r *http.Request) {
	var req selectProxyRequest
	if !readJSON(w, r, &req) {
		return
	}
	if !s.kernelRunning() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "kernel is not running"})
		return
	}
	if err := s.ctrl.ClashClient().SelectProxy(r.Context(), req.Group, req.Name); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type delayRequest struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Timeout int    `json:"timeout"`
}

func (s *Server) handleProxyDelay(w http.ResponseWriter, r *http.Request) {
	var req delayRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.URL == "" {
		req.URL = "https://www.gstatic.com/generate_204"
	}
	if req.Timeout <= 0 {
		req.Timeout = 5000
	}
	if !s.kernelRunning() {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "kernel is not running"})
		return
	}
	delay, err := s.ctrl.ClashClient().TestDelay(r.Context(), req.Name, req.URL, req.Timeout)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"delay": delay})
}

func (s *Server) handleGetConnections(w http.ResponseWriter, r *http.Request) {
	if !s.kernelRunning() {
		writeJSON(w, http.StatusOK, map[string]any{"snapshot": map[string]any{}})
		return
	}
	snap, err := s.ctrl.ClashClient().GetConnections(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshot": snap})
}

func (s *Server) handleCloseAllConnections(w http.ResponseWriter, r *http.Request) {
	if !s.kernelRunning() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if err := s.ctrl.ClashClient().CloseAllConnections(r.Context()); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCloseConnection(w http.ResponseWriter, r *http.Request) {
	if !s.kernelRunning() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if err := s.ctrl.ClashClient().CloseConnection(r.Context(), r.PathValue("id")); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleTraffic(w http.ResponseWriter, r *http.Request) {
	if !s.kernelRunning() {
		writeJSON(w, http.StatusOK, map[string]any{"up": 0, "down": 0})
		return
	}
	up, down, err := s.ctrl.ClashClient().ReadTrafficOnce(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"up": up, "down": down})
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"logs": s.ctrl.Logs(DefaultLogLines)})
}

// --- online update ---

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	res, err := updater.Check(r.Context(), s.appVersion)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	res, err := updater.Check(r.Context(), s.appVersion)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	if !res.HasUpdate {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "当前已是最新版本 v" + res.CurrentVersion})
		return
	}
	if res.DownloadURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "新版本尚未发布 Windows 安装包，请稍后重试或前往 Releases 下载"})
		return
	}
	updateDir := filepath.Join(os.TempDir(), "jbox-updates")
	installerPath, err := updater.DownloadAndVerify(r.Context(), res.DownloadURL, res.SHA256URL, res.AssetName, updateDir)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	if err := updater.LaunchInstaller(installerPath); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"version":       res.LatestVersion,
		"installerPath": installerPath,
	})
	// Exit cleanly after launching the elevated installer so files are unlocked
	// and the system proxy is restored before the new version starts.
	if fn := s.quitCallback(); fn != nil {
		go func() {
			time.Sleep(300 * time.Millisecond)
			fn()
		}()
	}
}

// --- static frontend / SPA fallback ---

// handleFallback serves files from the embedded dist bundle and routes
// unknown paths to index.html so the SPA router owns the URL space.
func (s *Server) handleFallback(w http.ResponseWriter, r *http.Request) {
	if s.dist == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"app":        "jbox-desktop",
			"appVersion": s.appVersion,
			"api":        []string{"/api/status", "/api/prefs", "/api/profiles", "/api/proxies", "/api/connections", "/api/traffic", "/api/logs"},
			"hint":       "frontend bundle not embedded; build the UI into clients/desktop/dist",
		})
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	if f, err := s.dist.Open(name); err == nil {
		f.Close()
		http.FileServerFS(s.dist).ServeHTTP(w, r)
		return
	}
	data, err := fs.ReadFile(s.dist, "index.html")
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "frontend bundle has no index.html"})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

// --- helpers ---

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("webapi: encode response: %v", err)
	}
}

// readJSON decodes a bounded JSON body into out; it writes the error response
// and returns false on failure.
func readJSON(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(out); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body: " + err.Error()})
		return false
	}
	return true
}
