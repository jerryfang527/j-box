package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"jbox/internal/storage"
)

const (
	kvPasswordHash  = "__internal_auth_password_hash"
	kvPasswordPlain = "__internal_auth_password_plain" // legacy; always deleted on sight
	kvSessionKey    = "__internal_auth_session_key"
	cookieName      = "jbox_session"

	// v2 password hashing: PBKDF2-HMAC-SHA256, random 16-byte salt.
	pbkdf2Iterations = 100000
	pbkdf2KeyLen     = 32
	hashPrefixV2     = "v2$"

	sessionTTL        = 7 * 24 * time.Hour
	maxActiveSessions = 32
	maxRequestBody    = 64 << 10
	maxTrackedIPs     = 1000
	lockFailureCount  = 5
	baseLockMs        = 5000   // 5s
	maxLockMs         = 600000 // 600s
)

// authWhitelist lists paths that pass through Middleware without a session;
// paths are matched after path.Clean normalization.
var authWhitelist = map[string]bool{
	"/api/auth/status": true,
	"/api/auth/setup":  true,
	"/api/auth/login":  true,
	"/api/auth/logout": true,
	"/api/health":      true,
}

// Manager handles panel authentication and session cookies.
type Manager struct {
	store *storage.Store
	mu    sync.RWMutex

	// per-IP failure tracking for brute-force lockout (bounded LRU-ish FIFO)
	failMu   sync.Mutex
	failures map[string]*ipFailureState
	ipFIFO   []string
}

type ipFailureState struct {
	count       int
	lockedUntil time.Time
}

// StatusResponse matches the JSON expected by the frontend /api/auth/status endpoint.
type StatusResponse struct {
	Enabled       bool `json:"enabled"`
	Authenticated bool `json:"authenticated"`
	PasswordSet   bool `json:"passwordSet"`
}

// NewManager creates an auth Manager backed by the SQLite store.
func NewManager(store *storage.Store) (*Manager, error) {
	// Keep the session key material available for legacy integrations.
	secretHex, ok, err := store.GetKV(kvSessionKey)
	if err != nil {
		return nil, err
	}
	if !ok || len(secretHex) < 32 {
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
		if err := store.SetKV(kvSessionKey, hex.EncodeToString(secret)); err != nil {
			return nil, err
		}
	}
	m := &Manager{
		store:    store,
		failures: map[string]*ipFailureState{},
	}
	// Startup cleanup: plaintext passwords must never persist in the DB.
	_ = store.DeleteKV(kvPasswordPlain)
	return m, nil
}

// ---------- password hashing ----------

// pbkdf2SHA256 implements PBKDF2 (RFC 2898) with HMAC-SHA256 using only stdlib.
func pbkdf2SHA256(password, salt []byte, iterations, keyLen int) []byte {
	mac := func(key, data []byte) []byte {
		h := hmac.New(sha256.New, key)
		h.Write(data)
		return h.Sum(nil)
	}
	hashLen := sha256.Size
	numBlocks := (keyLen + hashLen - 1) / hashLen
	dk := make([]byte, 0, numBlocks*hashLen)
	var counter [4]byte
	for block := uint32(1); int(block) <= numBlocks; block++ {
		binary.BigEndian.PutUint32(counter[:], block)
		u := mac(password, append(append([]byte{}, salt...), counter[:]...))
		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iterations; i++ {
			u = mac(password, u)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

func hashPasswordV2(password string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	dk := pbkdf2SHA256([]byte(password), salt, pbkdf2Iterations, pbkdf2KeyLen)
	return hashPrefixV2 + hex.EncodeToString(salt) + "$" + hex.EncodeToString(dk)
}

// legacy hash format: <saltHex>$<sha256(saltHex + ":" + password)>
func hashPasswordLegacy(saltHex, password string) string {
	sum := sha256.Sum256([]byte(saltHex + ":" + password))
	return saltHex + "$" + hex.EncodeToString(sum[:])
}

// verifyPassword validates stored against password. It reports whether the
// stored hash was the legacy single-round SHA-256 format so callers can
// transparently upgrade it to v2 after a successful login.
func verifyPassword(stored, password string) (ok bool, isLegacy bool) {
	if strings.HasPrefix(stored, hashPrefixV2) {
		parts := strings.SplitN(strings.TrimPrefix(stored, hashPrefixV2), "$", 2)
		if len(parts) != 2 {
			return false, false
		}
		salt, err := hex.DecodeString(parts[0])
		if err != nil || len(salt) == 0 {
			return false, false
		}
		expected, err := hex.DecodeString(parts[1])
		if err != nil || len(expected) == 0 {
			return false, false
		}
		dk := pbkdf2SHA256([]byte(password), salt, pbkdf2Iterations, len(expected))
		return subtle.ConstantTimeCompare(dk, expected) == 1, false
	}
	parts := strings.SplitN(stored, "$", 2)
	if len(parts) != 2 {
		return false, false
	}
	expected := hashPasswordLegacy(parts[0], password)
	return subtle.ConstantTimeCompare([]byte(stored), []byte(expected)) == 1, true
}

func (m *Manager) passwordHash() (string, bool) {
	val, ok, err := m.store.GetKV(kvPasswordHash)
	if err != nil || !ok || val == "" {
		return "", false
	}
	return val, true
}

// passwordTag is a short fingerprint of the current password hash; sessions
// issued for a different tag are immediately invalid.
func (m *Manager) passwordTag() string {
	hash, ok := m.passwordHash()
	if !ok {
		return ""
	}
	sum := sha256.Sum256([]byte(hash))
	return hex.EncodeToString(sum[:8])
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ---------- sessions ----------

// issueSession creates a server-side session row and sets the cookie.
// Callers must NOT hold m.mu; internal lock covers session-store consistency.
func (m *Manager) issueSession(w http.ResponseWriter) {
	m.mu.Lock()
	m.issueSessionLocked(w)
	m.mu.Unlock()
}

// issueSessionLocked is issueSession for callers already holding m.mu (write).
func (m *Manager) issueSessionLocked(w http.ResponseWriter) {
	now := time.Now()
	_, _ = m.store.PruneExpiredAuthSessions(now)
	if n, err := m.store.CountActiveAuthSessions(now); err == nil && n >= maxActiveSessions {
		_ = m.store.DeleteOldestAuthSession(now)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return
	}
	token := hex.EncodeToString(raw)
	_ = m.store.InsertAuthSession(
		sha256Hex(token),
		m.passwordTag(),
		now.UTC().Format(time.RFC3339),
		now.Add(sessionTTL).UTC().Format(time.RFC3339),
	)
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Expires:  now.Add(sessionTTL),
	})
}

// verifyToken checks HMAC format, server-side session existence, expiry and
// password_tag match.
func (m *Manager) verifyToken(token string) bool {
	if token == "" {
		return false
	}
	sess, ok, err := m.store.GetAuthSessionByTokenHash(sha256Hex(token))
	if err != nil || !ok {
		return false
	}
	exp, err := time.Parse(time.RFC3339, sess.ExpiresAt)
	if err != nil || time.Now().After(exp) {
		return false
	}
	tag := m.passwordTag()
	if tag == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(sess.PasswordTag), []byte(tag)) == 1
}

// ---------- brute-force lockout ----------

func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return host
}

// lockedForMs reports whether ip is currently locked out and for how long.
func (m *Manager) lockedForMs(ip string) (int64, bool) {
	m.failMu.Lock()
	defer m.failMu.Unlock()
	st, ok := m.failures[ip]
	if !ok {
		return 0, false
	}
	if st.lockedUntil.After(time.Now()) {
		return time.Until(st.lockedUntil).Milliseconds(), true
	}
	return 0, false
}

// noteFailure increments the failure counter for ip and starts exponential
// backoff lockout once the threshold is reached (5s, 10s, 20s, ... max 600s).
func (m *Manager) noteFailure(ip string) {
	m.failMu.Lock()
	defer m.failMu.Unlock()
	st, ok := m.failures[ip]
	if !ok {
		st = &ipFailureState{}
		m.failures[ip] = st
		m.ipFIFO = append(m.ipFIFO, ip)
		for len(m.ipFIFO) > maxTrackedIPs {
			oldest := m.ipFIFO[0]
			m.ipFIFO = m.ipFIFO[1:]
			delete(m.failures, oldest)
		}
	}
	st.count++
	if st.count >= lockFailureCount {
		lockMs := baseLockMs << (st.count - lockFailureCount)
		if lockMs > maxLockMs {
			lockMs = maxLockMs
		}
		st.lockedUntil = time.Now().Add(time.Duration(lockMs) * time.Millisecond)
	}
}

// clearFailures resets failure tracking for ip after a successful login.
func (m *Manager) clearFailures(ip string) {
	m.failMu.Lock()
	defer m.failMu.Unlock()
	delete(m.failures, ip)
	for i, k := range m.ipFIFO {
		if k == ip {
			m.ipFIFO = append(m.ipFIFO[:i], m.ipFIFO[i+1:]...)
			break
		}
	}
}

// ---------- middleware & handlers ----------

// IsAuthenticated checks whether the incoming request has a valid session.
func (m *Manager) IsAuthenticated(r *http.Request) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, set := m.passwordHash(); !set {
		return false
	}
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return false
	}
	return m.verifyToken(c.Value)
}

// Middleware protects API routes unless the cleaned path is whitelisted or
// the request is authenticated.
func (m *Manager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authWhitelist[path.Clean(r.URL.Path)] {
			next.ServeHTTP(w, r)
			return
		}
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
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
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
	if err := m.store.SetKV(kvPasswordHash, hashPasswordV2(req.Password)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "INTERNAL_ERROR", "message": err.Error()})
		return
	}
	// Purge any legacy plaintext entry.
	_ = m.store.DeleteKV(kvPasswordPlain)
	m.issueSessionLocked(w)
	writeJSON(w, http.StatusOK, StatusResponse{Enabled: true, Authenticated: true, PasswordSet: true})
}

// HandleLogin serves POST /api/auth/login.
func (m *Manager) HandleLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientKey(r)
	if retryMs, locked := m.lockedForMs(ip); locked {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":        "TOO_MANY_ATTEMPTS",
			"code":         "TOO_MANY_ATTEMPTS",
			"message":      "Too many failed login attempts, try again later",
			"retryAfterMs": retryMs,
		})
		return
	}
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
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "BAD_REQUEST", "message": err.Error()})
		return
	}
	ok, isLegacy := verifyPassword(stored, req.Password)
	if !ok {
		m.noteFailure(ip)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "ACCESS_PASSWORD_INVALID",
			"error":   "ACCESS_PASSWORD_INVALID",
			"message": "Invalid access password",
		})
		return
	}
	m.clearFailures(ip)
	if isLegacy {
		// Transparent upgrade from legacy single-round SHA-256 to PBKDF2 v2.
		m.mu.Lock()
		_ = m.store.SetKV(kvPasswordHash, hashPasswordV2(req.Password))
		m.mu.Unlock()
	}
	_ = m.store.DeleteKV(kvPasswordPlain)
	m.issueSession(w)
	writeJSON(w, http.StatusOK, StatusResponse{Enabled: true, Authenticated: true, PasswordSet: true})
}

// HandleLogout serves POST /api/auth/logout and revokes the session server-side.
func (m *Manager) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil && c.Value != "" {
		_ = m.store.DeleteAuthSessionByTokenHash(sha256Hex(c.Value))
	}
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
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "BAD_REQUEST", "message": err.Error()})
		return
	}
	if ok, _ := verifyPassword(stored, req.CurrentPassword); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"code": "ACCESS_PASSWORD_INVALID"})
		return
	}
	if len(req.NewPassword) < 4 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "PASSWORD_TOO_SHORT"})
		return
	}
	if err := m.store.SetKV(kvPasswordHash, hashPasswordV2(req.NewPassword)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"code": "INTERNAL_ERROR", "message": err.Error()})
		return
	}
	_ = m.store.DeleteKV(kvPasswordPlain)
	// Revoke every session issued for the old password.
	_ = m.store.DeleteAllAuthSessions()
	m.issueSessionLocked(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// GetPlainPassword returns a placeholder for the CLI: the panel password is
// no longer stored in plaintext anywhere.
func (m *Manager) GetPlainPassword() (string, bool) {
	if _, set := m.passwordHash(); !set {
		return "", false
	}
	return "(已设置；密码已改为哈希存储，不可明文查看)", true
}

// ResetPassword resets or clears the panel password and revokes all sessions.
func (m *Manager) ResetPassword(newPassword string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if newPassword == "" {
		_ = m.store.DeleteKV(kvPasswordHash)
		_ = m.store.DeleteKV(kvPasswordPlain)
		return m.store.DeleteAllAuthSessions()
	}
	if err := m.store.SetKV(kvPasswordHash, hashPasswordV2(newPassword)); err != nil {
		return err
	}
	_ = m.store.DeleteKV(kvPasswordPlain)
	return m.store.DeleteAllAuthSessions()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
