package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"jbox/internal/storage"
)

const (
	kvPasswordHash  = "__internal_auth_password_hash"
	kvPasswordPlain = "__internal_auth_password_plain"
	kvSessionKey    = "__internal_auth_session_key"
	cookieName      = "jbox_session"
)

// Manager handles panel authentication and session cookies.
type Manager struct {
	store     *storage.Store
	secretKey []byte
	mu        sync.RWMutex
}

// StatusResponse matches the JSON expected by the frontend /api/auth/status endpoint.
type StatusResponse struct {
	Enabled       bool `json:"enabled"`
	Authenticated bool `json:"authenticated"`
	PasswordSet   bool `json:"passwordSet"`
}

// NewManager creates an auth Manager backed by the SQLite store.
func NewManager(store *storage.Store) (*Manager, error) {
	secretHex, ok, err := store.GetKV(kvSessionKey)
	if err != nil {
		return nil, err
	}
	var secret []byte
	if !ok || len(secretHex) < 32 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
		if err := store.SetKV(kvSessionKey, hex.EncodeToString(secret)); err != nil {
			return nil, err
		}
	} else {
		secret, err = hex.DecodeString(secretHex)
		if err != nil {
			secret = []byte(secretHex)
		}
	}
	return &Manager{store: store, secretKey: secret}, nil
}

func (m *Manager) passwordHash() (string, bool) {
	val, ok, err := m.store.GetKV(kvPasswordHash)
	if err != nil || !ok || val == "" {
		return "", false
	}
	return val, true
}

func hashPassword(saltHex, password string) string {
	sum := sha256.Sum256([]byte(saltHex + ":" + password))
	return saltHex + "$" + hex.EncodeToString(sum[:])
}

func verifyPassword(stored, password string) bool {
	parts := strings.SplitN(stored, "$", 2)
	if len(parts) != 2 {
		return false
	}
	expected := hashPassword(parts[0], password)
	return subtle.ConstantTimeCompare([]byte(stored), []byte(expected)) == 1
}

func (m *Manager) signToken(expUnix int64) string {
	payload := time.Unix(expUnix, 0).UTC().Format(time.RFC3339)
	mac := hmac.New(sha256.New, m.secretKey)
	mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return payload + "|" + sig
}

func (m *Manager) verifyToken(token string) bool {
	parts := strings.SplitN(token, "|", 2)
	if len(parts) != 2 {
		return false
	}
	t, err := time.Parse(time.RFC3339, parts[0])
	if err != nil || time.Now().After(t) {
		return false
	}
	mac := hmac.New(sha256.New, m.secretKey)
	mac.Write([]byte(parts[0]))
	expectedSig := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(parts[1]), []byte(expectedSig)) == 1
}

// IsAuthenticated checks whether the incoming request has a valid session.
func (m *Manager) IsAuthenticated(r *http.Request) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, set := m.passwordHash(); !set {
		return false
	}
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	return m.verifyToken(c.Value)
}

// Middleware protects API routes unless password setup is pending or request is authenticated.
func (m *Manager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.IsAuthenticated(r) {
			next.ServeHTTP(w, r)
			return
		}
		_, set := m.passwordHash()
		code := "ACCESS_PASSWORD_INVALID"
		if !set {
			code = "PASSWORD_SETUP_REQUIRED"
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    code,
			"error":   code,
			"message": "Authentication required",
		})
	})
}

// HandleStatus serves GET /api/auth/status.
func (m *Manager) HandleStatus(w http.ResponseWriter, r *http.Request) {
	_, set := m.passwordHash()
	writeJSON(w, http.StatusOK, StatusResponse{
		Enabled:       set,
		Authenticated: !set || m.IsAuthenticated(r),
		PasswordSet:   set,
	})
}

// HandleSetup serves POST /api/auth/setup.
func (m *Manager) HandleSetup(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, set := m.passwordHash(); set {
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":    "PASSWORD_ALREADY_SET",
			"error":   "PASSWORD_ALREADY_SET",
			"message": "Password is already configured",
		})
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "BAD_REQUEST", "message": err.Error()})
		return
	}
	if len(req.Password) < 4 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "PASSWORD_TOO_SHORT",
			"error":   "PASSWORD_TOO_SHORT",
			"message": "Password must be at least 4 characters",
		})
		return
	}
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	if err := m.store.SetKV(kvPasswordHash, hashPassword(hex.EncodeToString(salt), req.Password)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "INTERNAL_ERROR", "message": err.Error()})
		return
	}
	_ = m.store.SetKV(kvPasswordPlain, req.Password)
	m.setSessionCookie(w)
	writeJSON(w, http.StatusOK, StatusResponse{Enabled: true, Authenticated: true, PasswordSet: true})
}

// HandleLogin serves POST /api/auth/login.
func (m *Manager) HandleLogin(w http.ResponseWriter, r *http.Request) {
	m.mu.RLock()
	stored, set := m.passwordHash()
	m.mu.RUnlock()
	if !set {
		writeJSON(w, http.StatusPreconditionRequired, map[string]any{
			"code":    "PASSWORD_SETUP_REQUIRED",
			"error":   "PASSWORD_SETUP_REQUIRED",
			"message": "Initial password setup required",
		})
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "BAD_REQUEST", "message": err.Error()})
		return
	}
	if !verifyPassword(stored, req.Password) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "ACCESS_PASSWORD_INVALID",
			"error":   "ACCESS_PASSWORD_INVALID",
			"message": "Invalid access password",
		})
		return
	}
	if _, ok, _ := m.store.GetKV(kvPasswordPlain); !ok {
		_ = m.store.SetKV(kvPasswordPlain, req.Password)
	}
	m.setSessionCookie(w)
	writeJSON(w, http.StatusOK, StatusResponse{Enabled: true, Authenticated: true, PasswordSet: true})
}

// HandleLogout serves POST /api/auth/logout.
func (m *Manager) HandleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// HandleChangePassword serves POST /api/auth/change-password.
func (m *Manager) HandleChangePassword(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, set := m.passwordHash()
	if !set {
		writeJSON(w, http.StatusPreconditionRequired, map[string]any{"code": "PASSWORD_SETUP_REQUIRED"})
		return
	}
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "BAD_REQUEST", "message": err.Error()})
		return
	}
	if !verifyPassword(stored, req.CurrentPassword) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"code": "ACCESS_PASSWORD_INVALID"})
		return
	}
	if len(req.NewPassword) < 4 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "PASSWORD_TOO_SHORT"})
		return
	}
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	if err := m.store.SetKV(kvPasswordHash, hashPassword(hex.EncodeToString(salt), req.NewPassword)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "INTERNAL_ERROR", "message": err.Error()})
		return
	}
	_ = m.store.SetKV(kvPasswordPlain, req.NewPassword)
	m.setSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// GetPlainPassword returns the locally stored panel password for root CLI recovery.
func (m *Manager) GetPlainPassword() (string, bool) {
	if _, set := m.passwordHash(); !set {
		return "", false
	}
	val, ok, err := m.store.GetKV(kvPasswordPlain)
	if err != nil || !ok || val == "" {
		return "(已设置，需在面板登录一次后可明文查看)", true
	}
	return val, true
}

// ResetPassword resets or clears the panel password.
func (m *Manager) ResetPassword(newPassword string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if newPassword == "" {
		_ = m.store.DeleteKV(kvPasswordHash)
		_ = m.store.DeleteKV(kvPasswordPlain)
		return nil
	}
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	if err := m.store.SetKV(kvPasswordHash, hashPassword(hex.EncodeToString(salt), newPassword)); err != nil {
		return err
	}
	return m.store.SetKV(kvPasswordPlain, newPassword)
}

func (m *Manager) setSessionCookie(w http.ResponseWriter) {
	exp := time.Now().Add(7 * 24 * time.Hour)
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    m.signToken(exp.Unix()),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Expires:  exp,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
