// Package webapi exposes the J-Box desktop client as a local REST JSON API.
// The desktop frontend (served from the embedded dist bundle) talks to this
// API on 127.0.0.1; it never touches the store, controller or platform
// hooks directly.
package webapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"jbox/clients/core/configgen"
	"jbox/clients/core/store"
	"jbox/clients/core/updater"
	"jbox/clients/daemon/controller"
	"jbox/clients/daemon/platform"
	"jbox/internal/collector"
)

// DefaultLogLines is the number of kernel log lines returned by
// GET /api/logs.
const DefaultLogLines = 200

// TokenHeader is the request header that carries the per-launch session
// token on every /api call. Browsers only allow custom headers on
// cross-origin requests after a CORS preflight, and the API never answers
// preflights, so a foreign web page cannot forge an authenticated call.
const TokenHeader = "X-JBox-Token"

// tokenMetaName is the <meta> tag the session token is handed to the SPA
// in when index.html is served. Only same-origin scripts can read it.
const tokenMetaName = "jbox-token"

// Server serves the desktop REST API and (optionally) the embedded frontend.
// It is safe for concurrent use: every request is handled against the
// controller and store, which serialise their own state.
//
// Every launch generates a fresh sessionToken (32 bytes of crypto-random
// data, hex encoded). It is injected into index.html and must be echoed in
// TokenHeader on every /api request, which closes the CSRF path: a page on
// another origin can neither read the token nor send a simple form-encoded
// request, because the API guard rejects non-JSON write bodies.
type Server struct {
	ctrl       *controller.Controller
	st         *store.Store
	hooks      platform.SystemHooks
	appVersion string
	dist       fs.FS

	// OnElevate relaunches the desktop app with administrator privileges.
	// It is optional and must be wired before the HTTP server starts.
	OnElevate func() error

	sessionToken string

	// addrMu guards listenPort, the port the desktop server is bound to.
	// It is set once by SetListenAddr before the server starts.
	addrMu     sync.RWMutex
	listenPort string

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
		ctrl:         ctrl,
		st:           st,
		hooks:        hooks,
		appVersion:   appVersion,
		dist:         dist,
		sessionToken: newSessionToken(),
	}
}

// newSessionToken returns 32 bytes of cryptographic randomness as hex. The
// system CSPRNG never failing in practice, a failure is treated as fatal:
// running without an unpredictable token would silently reopen the API.
func newSessionToken() string {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		panic("webapi: cannot generate session token: " + err.Error())
	}
	return hex.EncodeToString(buf[:])
}

// SetListenAddr records the host:port the server is bound to so the request
// guard can match Origin headers against the real listening origin. Call it
// before serving; an empty or unparsable address leaves the port unconstrained
// (loopback origins on any port are then accepted).
func (s *Server) SetListenAddr(addr string) {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		port = ""
	}
	s.addrMu.Lock()
	s.listenPort = port
	s.addrMu.Unlock()
}

// versionedStatus keeps appVersion present on every status payload, including
// nested responses returned by connect/disconnect/switch operations.
type versionedStatus struct {
	controller.Snapshot
	AppVersion string `json:"appVersion"`
}

func (s *Server) currentStatus() versionedStatus {
	return versionedStatus{Snapshot: s.ctrl.Status(), AppVersion: s.appVersion}
}

// statusResponse embeds the controller snapshot inline so the JSON body is
// the snapshot plus preferences and appVersion.
type statusResponse struct {
	versionedStatus
	Prefs store.Preferences `json:"prefs"`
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
	mux.HandleFunc("POST /api/elevate", s.handleElevate)

	mux.HandleFunc("GET /api/profiles", s.handleListProfiles)
	mux.HandleFunc("POST /api/profiles/pair", s.handlePairProfile)
	mux.HandleFunc("POST /api/profiles/import", s.handleImportProfile)
	mux.HandleFunc("POST /api/profiles/import-subscription", s.handleImportSubscription)
	mux.HandleFunc("GET /api/profiles/{id}/subscriptions", s.handleListSubscriptions)
	mux.HandleFunc("POST /api/profiles/{id}/subscriptions/refresh", s.handleRefreshSubscriptions)
	mux.HandleFunc("PUT /api/profiles/{id}/subscriptions/{subId}", s.handleToggleSubscription)
	mux.HandleFunc("POST /api/profiles/{id}/sync", s.handleSyncProfile)
	mux.HandleFunc("POST /api/profiles/{id}/activate", s.handleActivateProfile)
	mux.HandleFunc("DELETE /api/profiles/{id}", s.handleDeleteProfile)

	mux.HandleFunc("GET /api/prefs", s.handleGetPrefs)
	mux.HandleFunc("PUT /api/prefs", s.handlePutPrefs)

	mux.HandleFunc("GET /api/unlock-snapshots", s.handleUnlockSnapshots)

	mux.HandleFunc("GET /api/proxies", s.handleGetProxies)
	mux.HandleFunc("PUT /api/proxies/select", s.handleSelectProxy)
	mux.HandleFunc("POST /api/proxies/delay", s.handleProxyDelay)
	mux.HandleFunc("PUT /api/groups/mode", s.handleUpdateGroupMode)

	mux.HandleFunc("GET /api/dns", s.handleGetDNS)
	mux.HandleFunc("PUT /api/dns", s.handlePutDNS)

	mux.HandleFunc("GET /api/apps", s.handleGetApps)
	mux.HandleFunc("POST /api/diagnose/route", s.handleDiagnoseRoute)

	mux.HandleFunc("GET /api/connections", s.handleGetConnections)
	mux.HandleFunc("DELETE /api/connections", s.handleCloseAllConnections)
	mux.HandleFunc("DELETE /api/connections/{id}", s.handleCloseConnection)

	mux.HandleFunc("GET /api/traffic", s.handleTraffic)
	mux.HandleFunc("GET /api/logs", s.handleLogs)

	mux.HandleFunc("GET /api/update/check", s.handleUpdateCheck)
	mux.HandleFunc("GET /api/update/releases", s.handleUpdateReleases)
	mux.HandleFunc("POST /api/update/install", s.handleUpdateInstall)

	mux.HandleFunc("POST /api/quit", s.handleQuit)

	mux.HandleFunc("/", s.handleFallback)
	return s.guard(mux)
}

// --- request guard (CSRF / unauthorized access) ---

// guard wraps the whole handler tree:
//
//   - every request must carry a loopback Host header, which defeats DNS
//     rebinding (a page on evil.example that resolves to 127.0.0.1 would
//     otherwise be able to read index.html and its token);
//   - every /api request must present the session token in TokenHeader,
//     compared in constant time;
//   - an /api request that carries an Origin must be same-origin with the
//     listening server;
//   - /api write requests must be JSON, so a cross-origin HTML form or
//     fetch(..., {mode: 'no-cors'}) cannot reach the handlers.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(hostOnly(r.Host)) {
			reject(w, http.StatusForbidden, "request rejected: Host is not loopback")
			return
		}
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get(TokenHeader)), []byte(s.sessionToken)) != 1 {
				reject(w, http.StatusUnauthorized, "request rejected: missing or invalid "+TokenHeader)
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" && !s.originAllowed(origin) {
				reject(w, http.StatusForbidden, "request rejected: cross-origin request")
				return
			}
			if isWriteMethod(r.Method) && !isJSONContentType(r.Header.Get("Content-Type")) {
				reject(w, http.StatusForbidden, "request rejected: write requests require Content-Type: application/json")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackHost reports whether host is the localhost name or a loopback
// IP literal (127.0.0.0/8, ::1).
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// hostOnly strips the port from a Host header value.
func hostOnly(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}

// originAllowed reports whether an Origin header value denotes the desktop
// server itself: a plain http origin on a loopback host, on the port the
// server listens on when that port is known.
func (s *Server) originAllowed(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	if !isLoopbackHost(u.Hostname()) {
		return false
	}
	s.addrMu.RLock()
	port := s.listenPort
	s.addrMu.RUnlock()
	return port == "" || u.Port() == port
}

// isWriteMethod reports whether method mutates state and therefore must
// carry a JSON body (or none at all).
func isWriteMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// isJSONContentType accepts an absent content type (body-less writes such as
// POST /api/connect) or any application/json media type. It deliberately
// rejects text/plain, application/x-www-form-urlencoded and multipart/form-data,
// the types a browser sends without a CORS preflight.
func isJSONContentType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	return ct == "" || strings.HasPrefix(ct, "application/json")
}

func reject(w http.ResponseWriter, code int, msg string) {
	log.Printf("webapi: %s", msg)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, code, map[string]any{"error": msg})
}

// --- status / lifecycle ---

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, statusResponse{
		versionedStatus: s.currentStatus(),
		Prefs:           s.st.GetPrefs(),
	})
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.Connect(context.Background()); err != nil {
		snap := s.currentStatus()
		snap.LastError = err.Error()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "status": snap})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": s.currentStatus()})
}

func (s *Server) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	if err := s.ctrl.Disconnect(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "status": s.currentStatus()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": s.currentStatus()})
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
		writeJSON(w, code, map[string]any{"error": err.Error(), "status": s.currentStatus()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": s.currentStatus()})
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
		writeJSON(w, code, map[string]any{"error": err.Error(), "status": s.currentStatus()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": s.currentStatus()})
}

// handleElevate asks the platform launcher to display UAC and relaunch the
// app. The callback only returns nil after the elevated process was launched.
func (s *Server) handleElevate(w http.ResponseWriter, r *http.Request) {
	if s.OnElevate == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "当前环境未配置提权重启"})
		return
	}
	if err := s.OnElevate(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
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

const connectedConfigChangeError = "请先断开连接后再修改或切换配置"

func (s *Server) rejectConnectedConfigChange(w http.ResponseWriter) bool {
	if s.ctrl.Status().State != controller.StateConnected {
		return false
	}
	writeJSON(w, http.StatusConflict, map[string]any{"error": connectedConfigChangeError})
	return true
}

func (s *Server) handlePairProfile(w http.ResponseWriter, r *http.Request) {
	if s.rejectConnectedConfigChange(w) {
		return
	}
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
	if s.rejectConnectedConfigChange(w) {
		return
	}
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

// importSubscriptionRequest carries either a subscription URL or pasted node
// content (share links / Base64 / Clash YAML / sing-box JSON). Exactly one of
// url / raw must be non-empty; url wins when both are set.
type importSubscriptionRequest struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Raw  string `json:"raw"`
}

func (s *Server) handleImportSubscription(w http.ResponseWriter, r *http.Request) {
	if s.rejectConnectedConfigChange(w) {
		return
	}
	var req importSubscriptionRequest
	if !readJSONLimit(w, r, &req, maxImportBytes) {
		return
	}
	name := strings.TrimSpace(req.Name)
	url := strings.TrimSpace(req.URL)
	raw := req.Raw

	var (
		profile store.ServerProfile
		err     error
	)
	switch {
	case url != "":
		profile, err = s.ctrl.ImportSubscriptionURL(r.Context(), name, url)
	case strings.TrimSpace(raw) != "":
		profile, err = s.ctrl.ImportRawNodes(name, raw)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "订阅链接或节点内容至少填一项"})
		return
	}
	if err != nil {
		code := http.StatusBadRequest
		if strings.Contains(err.Error(), "已连接") {
			code = http.StatusConflict
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"profile": viewOf(profile)})
}

func (s *Server) handleListSubscriptions(w http.ResponseWriter, r *http.Request) {
	items, err := s.ctrl.ListSubscriptions(r.PathValue("id"))
	if err != nil {
		writeJSON(w, subscriptionErrorCode(err), map[string]any{"error": err.Error()})
		return
	}
	if items == nil {
		items = []controller.SubscriptionItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscriptions": items})
}

type refreshSubscriptionsRequest struct {
	SubID string `json:"subId"`
}

func (s *Server) handleRefreshSubscriptions(w http.ResponseWriter, r *http.Request) {
	var req refreshSubscriptionsRequest
	if !readJSON(w, r, &req) {
		return
	}
	report, err := s.ctrl.RefreshLocalSubscriptions(r.Context(), r.PathValue("id"), strings.TrimSpace(req.SubID))
	if err != nil {
		writeJSON(w, subscriptionErrorCode(err), map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"report": report})
}

type toggleSubscriptionRequest struct {
	Enabled bool `json:"enabled"`
}

func (s *Server) handleToggleSubscription(w http.ResponseWriter, r *http.Request) {
	var req toggleSubscriptionRequest
	if !readJSON(w, r, &req) {
		return
	}
	err := s.ctrl.ToggleSubscription(r.PathValue("id"), r.PathValue("subId"), req.Enabled)
	if err != nil {
		writeJSON(w, subscriptionErrorCode(err), map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// subscriptionErrorCode maps controller errors from the subscription handlers
// onto a client-meaningful status. "no bundle" stays a 409-style conflict so
// the UI can prompt a sync instead of showing a generic failure.
func subscriptionErrorCode(err error) int {
	switch {
	case errors.Is(err, controller.ErrNoActiveProfile):
		return http.StatusNotFound
	case strings.Contains(err.Error(), "unknown profile"):
		return http.StatusNotFound
	case strings.Contains(err.Error(), "not found"):
		return http.StatusNotFound
	case strings.Contains(err.Error(), "no bundle"):
		return http.StatusConflict
	case strings.Contains(err.Error(), "已连接"):
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

func (s *Server) handleGetApps(w http.ResponseWriter, r *http.Request) {
	apps := s.ctrl.InstalledDesktopApps()
	if apps == nil {
		apps = []platform.InstalledApp{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": apps})
}

type diagnoseRouteRequest struct {
	Target string `json:"target"`
}

func (s *Server) handleDiagnoseRoute(w http.ResponseWriter, r *http.Request) {
	var req diagnoseRouteRequest
	if !readJSON(w, r, &req) {
		return
	}
	target := strings.TrimSpace(req.Target)
	if target == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请输入要诊断的域名或 IP"})
		return
	}
	result, err := s.ctrl.DiagnoseRoute(target)
	if err != nil {
		if errors.Is(err, controller.ErrNoActiveProfile) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": result})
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
	if s.rejectConnectedConfigChange(w) {
		return
	}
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
	writeJSON(w, http.StatusOK, map[string]any{"status": s.currentStatus()})
}

func (s *Server) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	if s.rejectConnectedConfigChange(w) {
		return
	}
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

// handleUnlockSnapshots returns the node unlock ledger keyed by node tag,
// sourced from the active profile's sync bundle via the controller. An empty
// (nil) ledger is returned as an empty object rather than null.
func (s *Server) handleUnlockSnapshots(w http.ResponseWriter, r *http.Request) {
	snaps := s.ctrl.UnlockSnapshots()
	if snaps == nil {
		snaps = map[string][]collector.NodeUnlockBadge{}
	}
	writeJSON(w, http.StatusOK, snaps)
}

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
	// Kernel and ProxyMode are applied through the controller switch flow
	// (validate, persist, hot-swap a running kernel) instead of being
	// silently dropped. They are only acted on when they differ from the
	// stored value, so a client echoing a full Preferences object is a
	// no-op for them.
	Kernel    *string `json:"kernel"`
	ProxyMode *string `json:"proxyMode"`
	// v0.1.518 first-tier parity fields. Each is additive and optional: a
	// partial PUT that omits them leaves the stored value untouched.
	IPv6               *bool               `json:"ipv6"`
	AllTraffic         *bool               `json:"allTraffic"`
	DirectBypass       *bool               `json:"directBypass"`
	ConnectOnStartup   *bool               `json:"connectOnStartup"`
	CustomRules        *[]store.CustomRule `json:"customRules"`
	SpeedtestUrl       *string             `json:"speedtestUrl"`
	SpeedtestTimeoutMs *int                `json:"speedtestTimeoutMs"`
	LatencyLowMs       *int                `json:"latencyLowMs"`
	LatencyMedMs       *int                `json:"latencyMedMs"`
	UpdateSource       *string             `json:"updateSource"`
	// v0.1.518 second-tier parity fields. Each is additive and optional: a
	// partial PUT that omits them leaves the stored value untouched.
	AutoRefreshHours *int      `json:"autoRefreshHours"`
	GoogleCnRewrite  *bool     `json:"googleCnRewrite"`
	AppsMode         *string   `json:"appsMode"`
	AppsList         *[]string `json:"appsList"`
	// v0.1.518 Wave B (third tier): proxy chaining.
	ChainProxies *[]store.ChainProxy `json:"chainProxies"`
}

const autoStartName = "JBoxClient"

// validKernel and validProxyMode mirror the controller's accepted values so
// an invalid switch is rejected before anything is persisted.
func validKernel(kernel string) bool {
	return kernel == store.KernelSingBox || kernel == store.KernelMihomo
}

func validProxyMode(mode string) bool {
	return mode == store.ProxyModeSysProxy || mode == store.ProxyModeTUN
}

// validAppsMode mirrors the configgen app-split modes accepted by the kernel.
func validAppsMode(mode string) bool {
	return mode == "all" || mode == "include" || mode == "exclude"
}

// validCustomRuleType / validCustomRuleAction gate the routing rule editor so
// the generated config never receives an unsupported matcher or action.
var validCustomRuleTypes = map[string]bool{
	"domain_suffix": true, "domain": true, "domain_keyword": true, "ip_cidr": true,
}

var validCustomRuleActions = map[string]bool{
	"proxy": true, "direct": true, "block": true,
}

// validateCustomRules trims and validates an incoming rule list in place,
// assigning a stable ID to any rule that lacks one.
func validateCustomRules(rules []store.CustomRule) error {
	for i := range rules {
		r := &rules[i]
		r.Type = strings.TrimSpace(r.Type)
		r.Value = strings.TrimSpace(r.Value)
		r.Action = strings.TrimSpace(r.Action)
		r.Remark = strings.TrimSpace(r.Remark)
		if !validCustomRuleTypes[r.Type] {
			return fmt.Errorf("customRules[%d]: unsupported type %q", i, r.Type)
		}
		if !validCustomRuleActions[r.Action] {
			return fmt.Errorf("customRules[%d]: unsupported action %q", i, r.Action)
		}
		if r.Value == "" {
			return fmt.Errorf("customRules[%d]: value is required", i)
		}
		if r.ID == "" {
			r.ID = newRuleID()
		}
	}
	return nil
}

// newRuleID returns a short hex identifier for a routing rule.
func newRuleID() string {
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(buf[:])
}

// validateChainProxies trims and assigns a stable ID to any chain entry that
// lacks one, then delegates the structural check (empty fields, self-loop,
// cycle) to configgen.ValidateChainProxies. The returned slice is a copy so
// the caller never aliases the request body.
func validateChainProxies(chains []store.ChainProxy) ([]store.ChainProxy, error) {
	out := append([]store.ChainProxy(nil), chains...)
	for i := range out {
		c := &out[i]
		c.ID = strings.TrimSpace(c.ID)
		c.Name = strings.TrimSpace(c.Name)
		c.FrontTag = strings.TrimSpace(c.FrontTag)
		c.LandingTag = strings.TrimSpace(c.LandingTag)
		if c.ID == "" {
			c.ID = "chain-" + newRuleID()
		}
	}
	if err := configgen.ValidateChainProxies(out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) handlePutPrefs(w http.ResponseWriter, r *http.Request) {
	var patch prefsPatch
	if !readJSON(w, r, &patch) {
		return
	}
	if patch.Kernel != nil && !validKernel(strings.TrimSpace(*patch.Kernel)) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported kernel " + *patch.Kernel})
		return
	}
	if patch.ProxyMode != nil && !validProxyMode(strings.TrimSpace(*patch.ProxyMode)) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported proxy mode " + *patch.ProxyMode})
		return
	}
	if patch.AppsMode != nil && !validAppsMode(strings.TrimSpace(*patch.AppsMode)) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported apps mode " + *patch.AppsMode})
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
		if *patch.MixedPort != prefs.MixedPort && s.ctrl.Status().State == controller.StateConnected {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "请先断开连接后再修改本地混合代理端口"})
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

	// v0.1.518 first-tier parity: core toggles and routing rules.
	if patch.IPv6 != nil {
		prefs.IPv6 = *patch.IPv6
	}
	if patch.AllTraffic != nil {
		prefs.AllTraffic = *patch.AllTraffic
	}
	if patch.DirectBypass != nil {
		prefs.DirectBypass = *patch.DirectBypass
	}
	if patch.ConnectOnStartup != nil {
		prefs.ConnectOnStartup = *patch.ConnectOnStartup
	}
	if patch.CustomRules != nil {
		rules := append([]store.CustomRule(nil), (*patch.CustomRules)...)
		if err := validateCustomRules(rules); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		prefs.CustomRules = rules
	}
	if patch.SpeedtestUrl != nil {
		prefs.SpeedtestURL = strings.TrimSpace(*patch.SpeedtestUrl)
	}
	if patch.SpeedtestTimeoutMs != nil {
		if *patch.SpeedtestTimeoutMs < 1 || *patch.SpeedtestTimeoutMs > 120000 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "speedtestTimeoutMs out of range (1..120000)"})
			return
		}
		prefs.SpeedtestTimeoutMs = *patch.SpeedtestTimeoutMs
	}
	if patch.LatencyLowMs != nil {
		if *patch.LatencyLowMs < 1 || *patch.LatencyLowMs > 100000 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "latencyLowMs out of range (1..100000)"})
			return
		}
		prefs.LatencyLowMs = *patch.LatencyLowMs
	}
	if patch.LatencyMedMs != nil {
		if *patch.LatencyMedMs < 1 || *patch.LatencyMedMs > 100000 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "latencyMedMs out of range (1..100000)"})
			return
		}
		prefs.LatencyMedMs = *patch.LatencyMedMs
	}
	if (patch.LatencyLowMs != nil || patch.LatencyMedMs != nil) && prefs.LatencyMedMs <= prefs.LatencyLowMs {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "latencyMedMs 必须大于 latencyLowMs"})
		return
	}
	if patch.UpdateSource != nil {
		src := strings.TrimSpace(*patch.UpdateSource)
		if src == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "updateSource must not be empty"})
			return
		}
		prefs.UpdateSource = src
	}

	// v0.1.518 second-tier parity: app split + Google CN rewrite + auto
	// refresh tunables.
	if patch.AutoRefreshHours != nil {
		if *patch.AutoRefreshHours < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "autoRefreshHours must be >= 0"})
			return
		}
		prefs.AutoRefreshHours = *patch.AutoRefreshHours
	}
	if patch.GoogleCnRewrite != nil {
		prefs.GoogleCnRewrite = *patch.GoogleCnRewrite
	}
	if patch.AppsMode != nil {
		prefs.AppsMode = strings.TrimSpace(*patch.AppsMode)
	}
	if patch.AppsList != nil {
		seen := make(map[string]bool, len(*patch.AppsList))
		list := make([]string, 0, len(*patch.AppsList))
		for _, app := range *patch.AppsList {
			name := strings.TrimSpace(app)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			list = append(list, name)
		}
		prefs.AppsList = list
	}
	if patch.ChainProxies != nil {
		chains, err := validateChainProxies(*patch.ChainProxies)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		prefs.ChainProxies = chains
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

	// Persist the plain fields first: the switch calls below re-read the
	// store, so a hot-swapped kernel is regenerated with these new values.
	if err := s.st.SavePrefs(prefs); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if patch.SingBoxPath != nil || patch.MihomoPath != nil {
		s.ctrl.SetBinaryPaths(prefs.SingBoxPath, prefs.MihomoPath)
	}

	if patch.Kernel != nil {
		kernel := strings.TrimSpace(*patch.Kernel)
		if kernel != prefs.Kernel {
			if err := s.ctrl.SwitchKernel(r.Context(), kernel); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "status": s.currentStatus()})
				return
			}
		}
	}
	if patch.ProxyMode != nil {
		mode := strings.TrimSpace(*patch.ProxyMode)
		if mode != prefs.ProxyMode {
			if err := s.ctrl.SwitchProxyMode(r.Context(), mode); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "status": s.currentStatus()})
				return
			}
		}
	}

	prefs = s.st.GetPrefs()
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
	prefs := s.st.GetPrefs()
	if req.URL == "" {
		req.URL = prefs.SpeedtestURL
		if req.URL == "" {
			req.URL = store.DefaultSpeedtestURL
		}
	}
	if req.Timeout <= 0 {
		req.Timeout = prefs.SpeedtestTimeoutMs
		if req.Timeout <= 0 {
			req.Timeout = store.DefaultSpeedtestTimeoutMs
		}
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

func logLimit(raw string) int {
	limit := DefaultLogLines
	if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
		limit = parsed
	}
	if limit > 1000 {
		limit = 1000
	}
	return limit
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"logs": s.ctrl.Logs(logLimit(r.URL.Query().Get("limit")))})
}

// --- online update ---

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	res, err := updater.CheckWithSource(r.Context(), s.updateSource(r), s.appVersion)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleUpdateReleases lists recent client releases from the resolved update
// source for the version-picker UI.
func (s *Server) handleUpdateReleases(w http.ResponseWriter, r *http.Request) {
	releases, err := updater.ListReleases(r.Context(), s.updateSource(r), 10)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"releases": releases})
}

// updateSource resolves the update source for a request: an explicit
// ?source= query parameter wins over the stored preference.
func (s *Server) updateSource(r *http.Request) string {
	if q := strings.TrimSpace(r.URL.Query().Get("source")); q != "" {
		return q
	}
	return s.st.GetPrefs().UpdateSource
}

func (s *Server) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	res, err := updater.CheckWithSource(r.Context(), s.updateSource(r), s.appVersion)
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
	// index.html (also reached as "/" and as the SPA fallback) is the only
	// document that gets the session token; every other file is served as is.
	if name == "" || name == "index.html" {
		s.serveIndex(w)
		return
	}
	if f, err := s.dist.Open(name); err == nil {
		f.Close()
		http.FileServerFS(s.dist).ServeHTTP(w, r)
		return
	}
	s.serveIndex(w)
}

// serveIndex answers with index.html plus the session token meta tag. The
// document is per-launch and must never be cached or framed.
func (s *Server) serveIndex(w http.ResponseWriter) {
	data, err := fs.ReadFile(s.dist, "index.html")
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "frontend bundle has no index.html"})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// The token is readable by any script running inside this document, so
	// the document itself must not be embeddable by another site.
	w.Header().Set("X-Frame-Options", "DENY")
	_, _ = w.Write(injectSessionToken(data, s.sessionToken))
}

// injectSessionToken inserts the token meta tag right after the opening
// <head> tag of the SPA document. index.html always has one; if it does
// not, the tag goes after <html>, and as a last resort at the very top.
func injectSessionToken(doc []byte, token string) []byte {
	meta := `<meta name="` + tokenMetaName + `" content="` + token + `">`
	for _, tag := range []string{"head", "html"} {
		if at := openTagEnd(doc, tag); at >= 0 {
			out := make([]byte, 0, len(doc)+len(meta)+2)
			out = append(out, doc[:at]...)
			out = append(out, '\n')
			out = append(out, meta...)
			out = append(out, doc[at:]...)
			return out
		}
	}
	return append([]byte(meta+"\n"), doc...)
}

// openTagEnd returns the index just past the opening <tag ...> in doc, or
// -1. The tag name must end at a delimiter, so "head" does not match
// <header>. Comparison is ASCII case-insensitive like the HTML parser.
func openTagEnd(doc []byte, tag string) int {
	needle := "<" + tag
	lower := strings.ToLower(string(doc))
	for from := 0; ; {
		i := strings.Index(lower[from:], needle)
		if i < 0 {
			return -1
		}
		i += from
		rest := lower[i+len(needle):]
		if rest != "" && rest[0] != '>' && rest[0] != '/' && rest[0] != ' ' && rest[0] != '	' && rest[0] != '\n' && rest[0] != '\r' {
			from = i + len(needle)
			continue
		}
		end := strings.IndexByte(rest, '>')
		if end < 0 {
			return -1
		}
		return i + len(needle) + end + 1
	}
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
	return readJSONLimit(w, r, out, 1<<20)
}

// readJSONLimit is readJSON with a caller-controlled body cap, used by the
// subscription import path whose pasted node content can exceed the default
// 1 MiB JSON budget.
func readJSONLimit(w http.ResponseWriter, r *http.Request, out any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(out); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body: " + err.Error()})
		return false
	}
	return true
}
