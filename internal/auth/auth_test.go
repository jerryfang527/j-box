package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jbox/internal/storage"
)

func newTestManager(t *testing.T) (*Manager, *storage.Store) {
	t.Helper()
	dir := t.TempDir()
	store, err := storage.Open(filepath.Join(dir, "test.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	mgr, err := NewManager(store)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	return mgr, store
}

func postJSON(t *testing.T, h http.HandlerFunc, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == nil {
		reader = strings.NewReader("")
	} else {
		b, _ := json.Marshal(body)
		reader = strings.NewReader(string(b))
	}
	req := httptest.NewRequest(http.MethodPost, path, reader)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func setupPassword(t *testing.T, m *Manager, pw string) *httptest.ResponseRecorder {
	t.Helper()
	return postJSON(t, m.HandleSetup, "/api/auth/setup", map[string]string{"password": pw})
}

func sessionCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == cookieName && c.Value != "" {
			return c
		}
	}
	t.Fatal("no session cookie in response")
	return nil
}

func TestNoPlainTextPasswordStored(t *testing.T) {
	m, store := newTestManager(t)
	rec := setupPassword(t, m, "secret-pass-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("setup status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if _, ok, _ := store.GetKV(kvPasswordPlain); ok {
		t.Fatal("kvPasswordPlain present after setup, must be removed")
	}
	// Change password must not reintroduce it either.
	cookie := sessionCookie(t, rec)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/change-password",
		strings.NewReader(`{"currentPassword":"secret-pass-1","newPassword":"new-pass-2"}`))
	req.AddCookie(cookie)
	rec2 := httptest.NewRecorder()
	m.HandleChangePassword(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("change-password status = %d", rec2.Code)
	}
	if _, ok, _ := store.GetKV(kvPasswordPlain); ok {
		t.Fatal("kvPasswordPlain present after change-password")
	}
	// ResetPassword must not store plaintext.
	if err := m.ResetPassword("reset-pass-3"); err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	if _, ok, _ := store.GetKV(kvPasswordPlain); ok {
		t.Fatal("kvPasswordPlain present after ResetPassword")
	}
	// Startup cleanup: pre-existing plaintext key is deleted.
	if err := store.SetKV(kvPasswordPlain, "legacy-leak"); err != nil {
		t.Fatalf("seed legacy plain: %v", err)
	}
	m2, err := NewManager(store)
	if err != nil {
		t.Fatalf("NewManager again: %v", err)
	}
	_ = m2
	if _, ok, _ := store.GetKV(kvPasswordPlain); ok {
		t.Fatal("kvPasswordPlain not removed on startup")
	}
}

func TestLegacySHA256AutoUpgrade(t *testing.T) {
	m, store := newTestManager(t)
	legacy := hashPasswordLegacy("aabbccdd", "old-password")
	if err := store.SetKV(kvPasswordHash, legacy); err != nil {
		t.Fatalf("seed legacy hash: %v", err)
	}
	rec := postJSON(t, m.HandleLogin, "/api/auth/login", map[string]string{"password": "old-password"})
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy login status = %d", rec.Code)
	}
	stored, ok, _ := store.GetKV(kvPasswordHash)
	if !ok {
		t.Fatal("password hash missing after upgrade")
	}
	if !strings.HasPrefix(stored, hashPrefixV2) {
		t.Fatalf("stored hash not upgraded to v2: %q", stored)
	}
	if ok2, isLegacy := verifyPassword(stored, "old-password"); !ok2 || isLegacy {
		t.Fatal("upgraded hash does not verify as v2")
	}
	// Wrong password must not upgrade.
	if err := store.SetKV(kvPasswordHash, legacy); err != nil {
		t.Fatal(err)
	}
	rec2 := postJSON(t, m.HandleLogin, "/api/auth/login", map[string]string{"password": "wrong"})
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("wrong-password status = %d", rec2.Code)
	}
	stored2, _, _ := store.GetKV(kvPasswordHash)
	if strings.HasPrefix(stored2, hashPrefixV2) {
		t.Fatal("hash upgraded despite failed login")
	}
}

func TestLogoutRevokesSession(t *testing.T) {
	m, _ := newTestManager(t)
	rec := setupPassword(t, m, "password-1")
	cookie := sessionCookie(t, rec)

	req := httptest.NewRequest(http.MethodGet, "/api/jbox/profile", nil)
	req.AddCookie(cookie)
	if !m.IsAuthenticated(req) {
		t.Fatal("session invalid right after setup")
	}

	logout := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	logout.AddCookie(cookie)
	recLogout := httptest.NewRecorder()
	m.HandleLogout(recLogout, logout)
	if recLogout.Code != http.StatusOK {
		t.Fatalf("logout status = %d", recLogout.Code)
	}
	if m.IsAuthenticated(req) {
		t.Fatal("token still valid after server-side logout")
	}
}

func TestChangePasswordRevokesOldSessions(t *testing.T) {
	m, _ := newTestManager(t)
	rec := setupPassword(t, m, "password-1")
	cookie := sessionCookie(t, rec)

	req := httptest.NewRequest(http.MethodPost, "/api/auth/change-password",
		strings.NewReader(`{"currentPassword":"password-1","newPassword":"password-2"}`))
	req.AddCookie(cookie)
	rec2 := httptest.NewRecorder()
	m.HandleChangePassword(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("change-password status = %d, body=%s", rec2.Code, rec2.Body.String())
	}
	if m.IsAuthenticated(req) {
		t.Fatal("old session still valid after password change")
	}

	// The new cookie from change-password must work.
	newCookie := sessionCookie(t, rec2)
	req2 := httptest.NewRequest(http.MethodGet, "/api/jbox/profile", nil)
	req2.AddCookie(newCookie)
	if !m.IsAuthenticated(req2) {
		t.Fatal("new session after password change is invalid")
	}

	// ResetPassword also revokes all sessions.
	if err := m.ResetPassword("password-3"); err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	if m.IsAuthenticated(req2) {
		t.Fatal("session still valid after ResetPassword")
	}
}

func TestLoginRateLimit429(t *testing.T) {
	m, _ := newTestManager(t)
	if rec := setupPassword(t, m, "password-1"); rec.Code != http.StatusOK {
		t.Fatalf("setup failed: %d", rec.Code)
	}
	for i := 0; i < 5; i++ {
		rec := postJSON(t, m.HandleLogin, "/api/auth/login", map[string]string{"password": "wrong-"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, rec.Code)
		}
	}
	rec := postJSON(t, m.HandleLogin, "/api/auth/login", map[string]string{"password": "password-1"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("locked login status = %d, want 429", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("429 body not JSON: %v", err)
	}
	if body["error"] == nil {
		t.Fatal("429 body missing error field")
	}
	retry, ok := body["retryAfterMs"].(float64)
	if !ok || retry <= 0 {
		t.Fatalf("429 body missing/invalid retryAfterMs: %v", body["retryAfterMs"])
	}
	// Successful login clears the lock.
	m.clearFailures(clientKey(httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)))
	rec2 := postJSON(t, m.HandleLogin, "/api/auth/login", map[string]string{"password": "password-1"})
	if rec2.Code != http.StatusOK {
		t.Fatalf("login after lock clear status = %d", rec2.Code)
	}
}

func TestOversizedBodyRejected(t *testing.T) {
	m, _ := newTestManager(t)
	recSetup := setupPassword(t, m, "password-1")
	if recSetup.Code != http.StatusOK {
		t.Fatalf("setup failed: %d", recSetup.Code)
	}
	cookie := sessionCookie(t, recSetup)

	huge := `{"password":"` + strings.Repeat("a", maxRequestBody+1024) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(huge))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	m.HandleLogin(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("oversized body accepted, status = %d", rec.Code)
	}
	if rec.Code < 400 {
		t.Fatalf("oversized body status = %d, want 4xx", rec.Code)
	}

	// Same for change-password with a valid session.
	hugeChange := `{"currentPassword":"password-1","newPassword":"` + strings.Repeat("b", maxRequestBody+1024) + `"}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/auth/change-password", strings.NewReader(hugeChange))
	req2.AddCookie(cookie)
	rec2 := httptest.NewRecorder()
	m.HandleChangePassword(rec2, req2)
	if rec2.Code == http.StatusOK {
		t.Fatal("oversized change-password body accepted")
	}
}

func TestMiddlewarePathNormalization(t *testing.T) {
	m, _ := newTestManager(t)
	if rec := setupPassword(t, m, "password-1"); rec.Code != http.StatusOK {
		t.Fatalf("setup failed: %d", rec.Code)
	}
	handler := m.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	// Whitelisted (cleaned) path passes without auth.
	req := httptest.NewRequest(http.MethodGet, "/api/jbox/../auth/status", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code == http.StatusUnauthorized {
		t.Fatal("cleaned whitelisted path was blocked by middleware")
	}
	// Non-whitelisted path without auth must be rejected.
	req2 := httptest.NewRequest(http.MethodGet, "/api/jbox/profile", nil)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated protected path status = %d, want 401", rec2.Code)
	}
	// Cache-Control no-store on auth responses.
	if cc := rec2.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
}

func TestSessionCapEvictsOldest(t *testing.T) {
	m, store := newTestManager(t)
	if rec := setupPassword(t, m, "password-1"); rec.Code != http.StatusOK {
		t.Fatalf("setup failed: %d", rec.Code)
	}
	// Fill to cap: setup already issued 1 session; log in to capture the
	// oldest still-alive session token.
	var firstToken string
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"password":"password-1"}`))
	rec := httptest.NewRecorder()
	m.HandleLogin(rec, req)
	firstToken = sessionCookie(t, rec).Value
	for i := 0; i < maxActiveSessions; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"password":"password-1"}`))
		rec := httptest.NewRecorder()
		m.HandleLogin(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("bulk login %d failed: %d", i, rec.Code)
		}
	}
	nActive, err := store.CountActiveAuthSessions(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if nActive > maxActiveSessions {
		t.Fatalf("active sessions = %d, cap %d exceeded", nActive, maxActiveSessions)
	}
	// Oldest session (firstToken) must have been evicted.
	evictedReq := httptest.NewRequest(http.MethodGet, "/x", nil)
	evictedReq.AddCookie(&http.Cookie{Name: cookieName, Value: firstToken})
	if m.IsAuthenticated(evictedReq) {
		t.Fatal("oldest session survived cap eviction")
	}
}
