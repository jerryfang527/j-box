// Package ipc exposes the J-Box client controller over a small local HTTP
// API. The server binds to the loopback interface only and requires a
// bearer token on every request.
package ipc

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"jbox/clients/daemon/controller"
)

// DefaultListenAddr is the default loopback address the IPC server binds to.
const DefaultListenAddr = "127.0.0.1:17778"

// Server is the local HTTP IPC server exposing the client controller.
type Server struct {
	ctrl  *controller.Controller
	token string

	httpSrv *http.Server
	ln       net.Listener
}

// New creates an IPC server for the given controller. The token is
// required: every request must present "Authorization: Bearer <token>".
func New(ctrl *controller.Controller, token string) (*Server, error) {
	if ctrl == nil {
		return nil, errors.New("ipc: controller is required")
	}
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("ipc: token is required")
	}
	s := &Server{ctrl: ctrl, token: token}
	mux := http.NewServeMux()
	s.routes(mux)
	s.httpSrv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s, nil
}

// routes registers the API endpoints on mux.
func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/connect", s.handleConnect)
	mux.HandleFunc("/api/disconnect", s.handleDisconnect)
	mux.HandleFunc("/api/switch-kernel", s.handleSwitchKernel)
	mux.HandleFunc("/api/switch-mode", s.handleSwitchMode)
	mux.HandleFunc("/api/logs", s.handleLogs)
	mux.HandleFunc("/api/health", s.handleHealth)
}

// Start binds the listener and serves in the background.
func (s *Server) Start(addr string) error {
	if strings.TrimSpace(addr) == "" {
		addr = DefaultListenAddr
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("ipc: listen %s: %w", addr, err)
	}
	s.ln = ln
	go func() {
		_ = s.httpSrv.Serve(ln)
	}()
	return nil
}

// Addr returns the bound address (empty when not started).
func (s *Server) Addr() string {
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Shutdown stops the HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.httpSrv == nil {
		return nil
	}
	return s.httpSrv.Shutdown(ctx)
}

// --- handlers ---

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	writeJSON(w, http.StatusOK, s.ctrl.Status())
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if err := s.ctrl.Connect(context.Background()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.ctrl.Status())
}

func (s *Server) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if err := s.ctrl.Disconnect(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.ctrl.Status())
}

func (s *Server) handleSwitchKernel(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var body struct {
		Kernel string `json:"kernel"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if err := s.ctrl.SwitchKernel(context.Background(), body.Kernel); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.ctrl.Status())
}

func (s *Server) handleSwitchMode(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if err := s.ctrl.SwitchProxyMode(context.Background(), body.Mode); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.ctrl.Status())
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	limit := 200
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid limit"})
			return
		}
		limit = n
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": s.ctrl.Logs(limit)})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(w, r) {
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": s.ctrl.Status().State})
}

// authorize validates the request source (loopback only) and the bearer
// token (constant-time compare to defeat timing side-channels).
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) bool {
	if !isLoopbackRemote(r.RemoteAddr) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "forbidden: non-loopback source"})
		return false
	}
	const prefix = "Bearer "
	auth := r.Header.Get("Authorization")
	presented := strings.TrimSpace(strings.TrimPrefix(auth, prefix))
	if !strings.HasPrefix(auth, prefix) || !constantTimeTokenEqual(presented, s.token) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return false
	}
	return true
}

// constantTimeTokenEqual compares two bearer tokens in constant time.
func constantTimeTokenEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// isLoopbackRemote reports whether a RemoteAddr ("host:port" or "[::1]:port")
// belongs to the loopback interface.
func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return false
	}
	// Treat IPv4-mapped IPv6 (::ffff:a.b.c.d) as its IPv4 address so a
	// loopback-mapped remote is still recognised as loopback.
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return ip.IsLoopback()
}

// --- helpers ---

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func decodeJSON(r *http.Request, out any) error {
	if r.Body == nil {
		return errors.New("ipc: empty request body")
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("ipc: invalid JSON body: %w", err)
	}
	return nil
}

func methodNotAllowed(w http.ResponseWriter) {
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
}
