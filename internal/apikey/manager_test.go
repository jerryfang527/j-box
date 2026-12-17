package apikey

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jbox/internal/storage"
)

// ---------- helpers ----------

type env struct {
	t   *testing.T
	mgr *Manager
	mux *http.ServeMux
	kv  *storage.Store
}

func newEnv(t *testing.T) *env {
	t.Helper()
	kv, err := storage.Open(filepath.Join(t.TempDir(), "apikey.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = kv.Close() })
	mgr, err := NewManager(kv)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	mux := http.NewServeMux()
	mgr.RegisterRoutes(mux)
	return &env{t: t, mgr: mgr, mux: mux, kv: kv}
}

// do issues a JSON request against the registered mux.
func (e *env) do(method, path string, body any, hdr map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.doOn(e.mux, method, path, body, hdr)
}

func (e *env) doOn(h http.Handler, method, path string, body any, hdr map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var reader *strings.Reader
	switch v := body.(type) {
	case nil:
		reader = strings.NewReader("")
	case string:
		reader = strings.NewReader(v)
	default:
		buf, err := json.Marshal(v)
		if err != nil {
			e.t.Fatalf("marshal body: %v", err)
		}
		reader = strings.NewReader(string(buf))
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "192.0.2.10:54321"
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func (e *env) body(rec *httptest.ResponseRecorder) map[string]any {
	e.t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		e.t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return out
}

// createKey returns (id, secret).
func (e *env) createKey(body map[string]any) (string, string) {
	e.t.Helper()
	rec := e.do(http.MethodPost, "/api/jbox/api-keys", body, nil)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("create key = %d %s", rec.Code, rec.Body.String())
	}
	payload := e.body(rec)
	item, ok := payload["item"].(map[string]any)
	if !ok {
		e.t.Fatalf("create key: missing item: %s", rec.Body.String())
	}
	id, _ := item["id"].(string)
	secret, _ := payload["secret"].(string)
	if id == "" || secret == "" {
		e.t.Fatalf("create key: empty id/secret: %s", rec.Body.String())
	}
	return id, secret
}

func (e *env) createGroup(body map[string]any) string {
	e.t.Helper()
	rec := e.do(http.MethodPost, "/api/jbox/api-key-groups", body, nil)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("create group = %d %s", rec.Code, rec.Body.String())
	}
	item := e.body(rec)["item"].(map[string]any)
	id, _ := item["id"].(string)
	if id == "" {
		e.t.Fatalf("create group: empty id")
	}
	return id
}

// auth authenticates a raw token directly against the manager.
func (e *env) auth(secret string) (*Principal, error) {
	e.t.Helper()
	p, ok, err := e.mgr.AuthenticateRequest(mkReq(secret))
	if err != nil {
		return nil, err
	}
	if !ok {
		e.t.Fatalf("authenticate returned ok=false without error")
	}
	return p, nil
}

// mkReq builds a request carrying secret in X-API-Key.
func mkReq(secret string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/jbox/probe", nil)
	req.RemoteAddr = "192.0.2.10:54321"
	if secret != "" {
		req.Header.Set("X-API-Key", secret)
	}
	return req
}

func ctxWithPrincipal(p *Principal) context.Context {
	return context.WithValue(context.Background(), principalCtxKey{}, p)
}

func strPtr(s string) *string { return &s }

// ---------- key lifecycle ----------

func TestCreateKeySecretReturnedOnceAndNeverListed(t *testing.T) {
	e := newEnv(t)

	rec := e.do(http.MethodPost, "/api/jbox/api-keys", map[string]any{
		"name":   "ci-bot",
		"scopes": []string{"proxies:read"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	payload := e.body(rec)
	secret, _ := payload["secret"].(string)
	if !strings.HasPrefix(secret, TokenPrefix) {
		t.Fatalf("secret = %q, want %s prefix", secret, TokenPrefix)
	}
	if len(secret) != len(TokenPrefix)+TokenBytes*2 {
		t.Fatalf("secret length = %d, want %d", len(secret), len(TokenPrefix)+TokenBytes*2)
	}
	item := payload["item"].(map[string]any)
	if _, leaked := item["keyHash"]; leaked {
		t.Fatalf("create response leaked keyHash")
	}

	listRec := e.do(http.MethodGet, "/api/jbox/api-keys", nil, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", listRec.Code, listRec.Body.String())
	}
	raw := listRec.Body.String()
	if strings.Contains(raw, secret) {
		t.Fatalf("list response leaked the plaintext secret")
	}
	if strings.Contains(raw, "keyHash") {
		t.Fatalf("list response leaked keyHash field: %s", raw)
	}
	listed := e.body(listRec)
	if listed["maxKeys"] == nil {
		t.Fatalf("list response missing maxKeys")
	}
	list, _ := listed["list"].([]any)
	if len(list) != 1 {
		t.Fatalf("list length = %d, want 1", len(list))
	}
	first := list[0].(map[string]any)
	prefix, _ := first["prefix"].(string)
	if prefix == "" || prefix == secret {
		t.Fatalf("prefix = %q must be a non-secret truncation", prefix)
	}
	if !strings.HasPrefix(secret, prefix) {
		t.Fatalf("prefix %q is not a prefix of the secret", prefix)
	}
	if first["keyPrefix"] != prefix {
		t.Fatalf("keyPrefix = %v, want %q", first["keyPrefix"], prefix)
	}
}

func TestKeyStoreNeverPersistsPlaintext(t *testing.T) {
	e := newEnv(t)
	_, secret := e.createKey(map[string]any{"name": "plaintext-check"})

	raw, ok, err := e.kv.GetKV(KVKeyKeys)
	if err != nil || !ok {
		t.Fatalf("read keys kv: ok=%v err=%v", ok, err)
	}
	if strings.Contains(raw, secret) {
		t.Fatalf("kv storage contains the plaintext secret")
	}
	if !strings.Contains(raw, hashToken(secret)) {
		t.Fatalf("kv storage does not contain the sha256 hash")
	}
}

func TestCreateKeyValidation(t *testing.T) {
	e := newEnv(t)

	cases := []struct {
		name string
		body map[string]any
	}{
		{"empty name", map[string]any{"name": "   "}},
		{"bad scope action", map[string]any{"name": "x", "scopes": []string{"proxies:delete"}}},
		{"bad scope module", map[string]any{"name": "x", "scopes": []string{"nope:read"}}},
		{"bad expiry", map[string]any{"name": "x", "expiresAt": "tomorrow"}},
		{"past expiry", map[string]any{"name": "x", "expiresAt": "2000-01-01T00:00:00Z"}},
		{"unknown group", map[string]any{"name": "x", "groupId": "grp_missing"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := e.do(http.MethodPost, "/api/jbox/api-keys", tc.body, nil)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (%s)", rec.Code, rec.Body.String())
			}
		})
	}

	if rec := e.do(http.MethodPost, "/api/jbox/api-keys", "{not json", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed body status = %d, want 400", rec.Code)
	}

	e.createKey(map[string]any{"name": "dup"})
	dup := e.do(http.MethodPost, "/api/jbox/api-keys", map[string]any{"name": "DUP"}, nil)
	if dup.Code != http.StatusConflict {
		t.Fatalf("duplicate name status = %d, want 409 (%s)", dup.Code, dup.Body.String())
	}
}

func TestUpdateDisableRotateDeleteKey(t *testing.T) {
	e := newEnv(t)
	id, secret := e.createKey(map[string]any{"name": "ops", "scopes": []string{"proxies:read"}})

	patch := e.do(http.MethodPatch, "/api/jbox/api-keys/"+id, map[string]any{
		"name":            "ops-renamed",
		"scopes":          []string{"proxies:write"},
		"rateLimitPerMin": 5,
	}, nil)
	if patch.Code != http.StatusOK {
		t.Fatalf("patch = %d %s", patch.Code, patch.Body.String())
	}
	item := e.body(patch)["item"].(map[string]any)
	if item["name"] != "ops-renamed" {
		t.Fatalf("name = %v", item["name"])
	}
	if item["rateLimitPerMin"] != float64(5) {
		t.Fatalf("rateLimitPerMin = %v", item["rateLimitPerMin"])
	}

	put := e.do(http.MethodPut, "/api/jbox/api-keys/"+id, map[string]any{"name": "ops-put"}, nil)
	if put.Code != http.StatusOK {
		t.Fatalf("put = %d %s", put.Code, put.Body.String())
	}

	rot := e.do(http.MethodPost, "/api/jbox/api-keys/"+id+"/rotate", nil, nil)
	if rot.Code != http.StatusOK {
		t.Fatalf("rotate = %d %s", rot.Code, rot.Body.String())
	}
	newSecret, _ := e.body(rot)["secret"].(string)
	if newSecret == "" || newSecret == secret {
		t.Fatalf("rotate did not produce a new secret")
	}
	if _, err := e.auth(newSecret); err != nil {
		t.Fatalf("new secret rejected: %v", err)
	}
	if _, err := e.auth(secret); err == nil {
		t.Fatalf("old secret still accepted after rotate")
	}

	disabled := e.do(http.MethodPatch, "/api/jbox/api-keys/"+id, map[string]any{"enabled": false}, nil)
	if disabled.Code != http.StatusOK {
		t.Fatalf("disable = %d %s", disabled.Code, disabled.Body.String())
	}
	if _, err := e.auth(newSecret); err == nil {
		t.Fatalf("disabled key still authenticated")
	}

	if rec := e.do(http.MethodPatch, "/api/jbox/api-keys/"+id, map[string]any{"enabled": true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("re-enable = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := e.auth(newSecret); err != nil {
		t.Fatalf("re-enabled key rejected: %v", err)
	}

	del := e.do(http.MethodDelete, "/api/jbox/api-keys/"+id, nil, nil)
	if del.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", del.Code, del.Body.String())
	}
	if _, err := e.auth(newSecret); err == nil {
		t.Fatalf("deleted key still authenticated")
	}
	if rec := e.do(http.MethodGet, "/api/jbox/api-keys/"+id, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted key = %d, want 404", rec.Code)
	}
	if rec := e.do(http.MethodDelete, "/api/jbox/api-keys/"+id, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("double delete = %d, want 404", rec.Code)
	}
}

func TestDisableAllKeys(t *testing.T) {
	e := newEnv(t)
	_, s1 := e.createKey(map[string]any{"name": "a"})
	_, s2 := e.createKey(map[string]any{"name": "b"})

	rec := e.do(http.MethodPost, "/api/jbox/api-keys/disable-all", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable-all = %d %s", rec.Code, rec.Body.String())
	}
	if got := e.body(rec)["disabled"]; got != float64(2) {
		t.Fatalf("disable-all count = %v, want 2", got)
	}
	for _, secret := range []string{s1, s2} {
		if _, err := e.auth(secret); err == nil {
			t.Fatalf("key still valid after disable-all")
		}
	}
	again := e.do(http.MethodPost, "/api/jbox/api-keys/disable-all", nil, nil)
	if got := e.body(again)["disabled"]; got != float64(0) {
		t.Fatalf("second disable-all count = %v, want 0", got)
	}
}

// ---------- groups ----------

func TestGroupCRUD(t *testing.T) {
	e := newEnv(t)

	rec := e.do(http.MethodPost, "/api/jbox/api-key-groups", map[string]any{
		"name":        "read-only",
		"description": "read everything",
		"scopes":      []string{"proxies:read", "dns:read"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create group = %d %s", rec.Code, rec.Body.String())
	}
	gid := e.body(rec)["item"].(map[string]any)["id"].(string)

	listRec := e.do(http.MethodGet, "/api/jbox/api-key-groups", nil, nil)
	listed := e.body(listRec)
	if listed["maxGroups"] == nil {
		t.Fatalf("group list missing maxGroups")
	}
	if modules, _ := listed["modules"].([]any); len(modules) == 0 {
		t.Fatalf("group list missing modules")
	}

	upd := e.do(http.MethodPatch, "/api/jbox/api-key-groups/"+gid, map[string]any{
		"name":   "read-mostly",
		"scopes": []string{"proxies:read"},
	}, nil)
	if upd.Code != http.StatusOK {
		t.Fatalf("update group = %d %s", upd.Code, upd.Body.String())
	}
	if e.body(upd)["item"].(map[string]any)["name"] != "read-mostly" {
		t.Fatalf("group name not updated")
	}
	if rec := e.do(http.MethodPut, "/api/jbox/api-key-groups/"+gid, map[string]any{"description": "d"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("put group = %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.do(http.MethodGet, "/api/jbox/api-key-groups/"+gid, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("get group = %d %s", rec.Code, rec.Body.String())
	}

	keyID, secret := e.createKey(map[string]any{"name": "bound", "groupId": gid})
	p, err := e.auth(secret)
	if err != nil {
		t.Fatalf("authenticate bound key: %v", err)
	}
	if !HasScope(p, "proxies:read") {
		t.Fatalf("inherited group scope missing: %v", p.Scopes)
	}
	if p.GroupName != "read-mostly" {
		t.Fatalf("groupName = %q", p.GroupName)
	}

	del := e.do(http.MethodDelete, "/api/jbox/api-key-groups/"+gid, nil, nil)
	if del.Code != http.StatusOK {
		t.Fatalf("delete group = %d %s", del.Code, del.Body.String())
	}
	if got := e.body(del)["unboundKeys"]; got != float64(1) {
		t.Fatalf("unboundKeys = %v, want 1", got)
	}
	if _, err := e.mgr.store.GetKey(keyID, time.Now()); err != nil {
		t.Fatalf("key disappeared with group: %v", err)
	}
	if _, err := e.auth(secret); err != nil {
		t.Fatalf("key unbound from deleted group should still authenticate: %v", err)
	}
}

func TestGroupValidation(t *testing.T) {
	e := newEnv(t)
	rec := e.do(http.MethodPost, "/api/jbox/api-key-groups", map[string]any{
		"name":   "bad",
		"scopes": []string{"proxies:explode"},
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad scope status = %d, want 400", rec.Code)
	}
	if rec := e.do(http.MethodGet, "/api/jbox/api-key-groups/grp_nope", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing group status = %d, want 404", rec.Code)
	}
	if rec := e.do(http.MethodDelete, "/api/jbox/api-key-groups/grp_nope", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing group status = %d, want 404", rec.Code)
	}
	// Duplicate group name.
	e.createGroup(map[string]any{"name": "dup-group"})
	if rec := e.do(http.MethodPost, "/api/jbox/api-key-groups", map[string]any{"name": "DUP-GROUP"}, nil); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate group status = %d, want 409", rec.Code)
	}
}

// ---------- authentication ----------

func TestAuthenticateRequestValidKey(t *testing.T) {
	e := newEnv(t)
	_, secret := e.createKey(map[string]any{"name": "valid", "scopes": []string{"proxies:read"}})

	p, err := e.auth(secret)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if p.KeyName != "valid" || p.KeyID == "" || p.KeyPrefix == "" {
		t.Fatalf("principal = %+v", p)
	}
	if p.AccessMode != "read_only" {
		t.Fatalf("accessMode = %q", p.AccessMode)
	}
	if p.ClientIP != "192.0.2.10" {
		t.Fatalf("clientIp = %q", p.ClientIP)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/jbox/whoami", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	p2, ok, err := e.mgr.AuthenticateRequest(req)
	if err != nil || !ok || p2.KeyID != p.KeyID {
		t.Fatalf("bearer auth failed: %+v %v %v", p2, ok, err)
	}
}

func TestAuthenticateRequestRejections(t *testing.T) {
	e := newEnv(t)
	_, secret := e.createKey(map[string]any{"name": "reject-me"})

	if _, ok, err := e.mgr.AuthenticateRequest(httptest.NewRequest(http.MethodGet, "/x", nil)); ok || err == nil {
		t.Fatalf("missing credential accepted")
	} else if ae, isAuth := err.(*AuthError); !isAuth || ae.Reason != ReasonMissingKey {
		t.Fatalf("missing reason = %v", err)
	}

	if _, ok, err := e.mgr.AuthenticateRequest(mkReq(TokenPrefix + strings.Repeat("ab", TokenBytes))); ok || err == nil {
		t.Fatalf("wrong key accepted")
	} else if ae, isAuth := err.(*AuthError); !isAuth || ae.Reason != ReasonInvalidKey {
		t.Fatalf("wrong key reason = %v", err)
	}

	if _, ok, err := e.mgr.AuthenticateRequest(mkReq("sk-not-a-jbox-key")); ok || err == nil {
		t.Fatalf("foreign token accepted")
	} else if ae, isAuth := err.(*AuthError); !isAuth || ae.Reason != ReasonMalformedKey {
		t.Fatalf("malformed reason = %v", err)
	}

	// Disabled.
	list := e.body(e.do(http.MethodGet, "/api/jbox/api-keys", nil, nil))["list"].([]any)
	id := list[0].(map[string]any)["id"].(string)
	e.do(http.MethodPatch, "/api/jbox/api-keys/"+id, map[string]any{"enabled": false}, nil)
	if _, ok, err := e.mgr.AuthenticateRequest(mkReq(secret)); ok || err == nil {
		t.Fatalf("disabled key accepted")
	} else if ae, isAuth := err.(*AuthError); !isAuth || ae.Reason != ReasonDisabled {
		t.Fatalf("disabled reason = %v", err)
	}

	// Expired: create a 1-day key then advance the manager clock past it.
	_, shortSecret := e.createKey(map[string]any{"name": "short", "expiresInDays": 1})
	e.mgr.Now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	defer func() { e.mgr.Now = time.Now }()
	if _, ok, err := e.mgr.AuthenticateRequest(mkReq(shortSecret)); ok || err == nil {
		t.Fatalf("expired key accepted")
	} else if ae, isAuth := err.(*AuthError); !isAuth || ae.Reason != ReasonExpired {
		t.Fatalf("expired reason = %v", err)
	}
}

func TestScopeEnforcement(t *testing.T) {
	e := newEnv(t)
	_, readSecret := e.createKey(map[string]any{"name": "reader", "scopes": []string{"proxies:read"}})

	p, err := e.auth(readSecret)
	if err != nil {
		t.Fatalf("auth: %v", err)
	}
	ctx := ctxWithPrincipal(p)

	if err := RequireScopeInContext(ctx, "proxies:read"); err != nil {
		t.Fatalf("read scope denied: %v", err)
	}
	err = RequireScopeInContext(ctx, "proxies:write")
	if err == nil {
		t.Fatalf("write scope allowed by read-only key")
	}
	if ae, ok := err.(*AuthError); !ok || ae.Status != http.StatusForbidden {
		t.Fatalf("write denial = %v, want 403", err)
	}

	_, writeSecret := e.createKey(map[string]any{"name": "writer", "scopes": []string{"proxies:write"}})
	wp, err := e.auth(writeSecret)
	if err != nil {
		t.Fatalf("auth writer: %v", err)
	}
	if !HasScope(wp, "proxies:read") {
		t.Fatalf("write does not imply read")
	}
	if HasScope(wp, "dns:read") {
		t.Fatalf("write on proxies leaked to dns")
	}

	_, adminSecret := e.createKey(map[string]any{"name": "admin", "scopes": []string{"kernel:admin"}})
	ap, err := e.auth(adminSecret)
	if err != nil {
		t.Fatalf("auth admin: %v", err)
	}
	if !HasScope(ap, "kernel:write") || !HasScope(ap, "kernel:read") {
		t.Fatalf("admin does not imply write/read")
	}
	if HasScope(ap, "dns:read") {
		t.Fatalf("kernel:admin leaked to dns")
	}
	if !scopeSatisfies([]string{"admin"}, "backup:write") {
		t.Fatalf("global admin does not cover backup:write")
	}
	if err := RequireScopeInContext(context.Background(), "proxies:read"); err == nil {
		t.Fatalf("context without principal allowed")
	}
	if !HasAnyScope(ap, "dns:read", "kernel:read") {
		t.Fatalf("HasAnyScope failed")
	}
}

func TestGuardMiddlewareInjectsPrincipal(t *testing.T) {
	e := newEnv(t)
	_, secret := e.createKey(map[string]any{"name": "mw", "scopes": []string{"overview:read"}})

	var seen *Principal
	handler := e.mgr.GuardMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, _ = PrincipalFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/jbox/anything", nil)
	req.Header.Set("X-API-Key", secret)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("guarded request = %d %s", rec.Code, rec.Body.String())
	}
	if seen == nil || seen.KeyName != "mw" {
		t.Fatalf("principal not injected: %+v", seen)
	}

	// No credential: passes through for the cookie-session middleware.
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/jbox/anything", nil))
	if rec2.Code != http.StatusNoContent {
		t.Fatalf("unauthenticated pass-through = %d", rec2.Code)
	}

	// Bad credential: 401 + audit.
	badReq := httptest.NewRequest(http.MethodGet, "/api/jbox/anything", nil)
	badReq.Header.Set("X-API-Key", TokenPrefix+strings.Repeat("cd", TokenBytes))
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, badReq)
	if rec3.Code != http.StatusUnauthorized {
		t.Fatalf("bad key = %d, want 401", rec3.Code)
	}
	page, err := e.mgr.Audit().Query(AuditQuery{Source: AuditSourceRejections})
	if err != nil {
		t.Fatalf("audit query: %v", err)
	}
	if page.Total == 0 {
		t.Fatalf("rejection not audited")
	}
}

// ---------- rate limiting ----------

func TestPerKeyRateLimit(t *testing.T) {
	e := newEnv(t)
	_, secret := e.createKey(map[string]any{"name": "limited", "rateLimitPerMin": 3})

	handler := e.mgr.GuardMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	do := func(key string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/jbox/x", nil)
		req.Header.Set("X-API-Key", key)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := 0; i < 3; i++ {
		if code := do(secret); code != http.StatusOK {
			t.Fatalf("request %d = %d, want 200", i+1, code)
		}
	}
	if code := do(secret); code != http.StatusTooManyRequests {
		t.Fatalf("4th request = %d, want 429", code)
	}

	_, other := e.createKey(map[string]any{"name": "other", "rateLimitPerMin": 3})
	if code := do(other); code != http.StatusOK {
		t.Fatalf("other key = %d, want 200", code)
	}
}

func TestKeyRateLimiterWindowSlides(t *testing.T) {
	limiter := NewKeyRateLimiter()
	base := time.Now()
	now := base
	limiter.Now = func() time.Time { return now }

	if ok, _ := limiter.Allow("k", 2); !ok {
		t.Fatalf("1st hit denied")
	}
	if ok, _ := limiter.Allow("k", 2); !ok {
		t.Fatalf("2nd hit denied")
	}
	ok, retry := limiter.Allow("k", 2)
	if ok {
		t.Fatalf("3rd hit allowed")
	}
	if retry <= 0 || retry > time.Minute {
		t.Fatalf("retryAfter = %v", retry)
	}
	now = base.Add(61 * time.Second)
	if ok, _ := limiter.Allow("k", 2); !ok {
		t.Fatalf("hit after window denied")
	}
	limiter.ForgetKey("k")
	if ok, _ := limiter.Allow("k", 0); !ok {
		t.Fatalf("default limit rejected first hit")
	}
	limiter.Reset()
	if ok, _ := limiter.Allow("k", 1); !ok {
		t.Fatalf("reset did not clear state")
	}
}

func TestInvalidIPRateLimit(t *testing.T) {
	e := newEnv(t)
	handler := e.mgr.GuardMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	attempt := func(key, addr string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/jbox/x", nil)
		req.RemoteAddr = addr
		req.Header.Set("X-API-Key", key)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	badKey := TokenPrefix + strings.Repeat("ef", TokenBytes)
	for i := 0; i < InvalidKeyThreshold; i++ {
		if code := attempt(badKey, "198.51.100.7:40000").Code; code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i+1, code)
		}
	}

	_, good := e.createKey(map[string]any{"name": "good-ip-test"})
	throttled := attempt(good, "198.51.100.7:40001")
	if throttled.Code != http.StatusTooManyRequests {
		t.Fatalf("throttled IP = %d, want 429 (%s)", throttled.Code, throttled.Body.String())
	}
	if throttled.Header().Get("Retry-After") == "" {
		t.Fatalf("429 missing Retry-After header")
	}
	if code := attempt(good, "198.51.100.8:40002").Code; code != http.StatusOK {
		t.Fatalf("clean IP = %d, want 200", code)
	}
}

func TestInvalidIPLimiterBanExpires(t *testing.T) {
	limiter := NewInvalidIPLimiter()
	base := time.Now()
	now := base
	limiter.Now = func() time.Time { return now }

	for i := 0; i < InvalidKeyThreshold-1; i++ {
		if _, banned := limiter.RecordFailure("203.0.113.9"); banned {
			t.Fatalf("banned too early at attempt %d", i+1)
		}
	}
	if _, banned := limiter.RecordFailure("203.0.113.9"); !banned {
		t.Fatalf("not banned at threshold")
	}
	if d, blocked := limiter.BlockedFor("203.0.113.9"); !blocked || d <= 0 {
		t.Fatalf("BlockedFor = %v %v", d, blocked)
	}
	now = base.Add(InvalidKeyBanDuration + time.Second)
	if _, blocked := limiter.BlockedFor("203.0.113.9"); blocked {
		t.Fatalf("ban did not expire")
	}

	limiter.RecordFailure("203.0.113.10")
	limiter.Reset("203.0.113.10")
	for i := 0; i < InvalidKeyThreshold-1; i++ {
		if _, banned := limiter.RecordFailure("203.0.113.10"); banned {
			t.Fatalf("reset did not clear counter")
		}
	}
}

func TestExtractClientIP(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.1.2.3:1234"
	if ip := ExtractClientIP(req); ip != "10.1.2.3" {
		t.Fatalf("remote addr ip = %q", ip)
	}
	req.Header.Set("X-Real-IP", "203.0.113.5")
	if ip := ExtractClientIP(req); ip != "203.0.113.5" {
		t.Fatalf("x-real-ip = %q", ip)
	}
	req.Header.Set("X-Forwarded-For", "198.51.100.1, 203.0.113.5")
	if ip := ExtractClientIP(req); ip != "198.51.100.1" {
		t.Fatalf("xff = %q", ip)
	}
	if got := NormalizeBucketIP("2001:db8:1:2:3:4:5:6"); got != "2001:db8:1:2::" {
		t.Fatalf("ipv6 bucket = %q", got)
	}
}

// ---------- audit ----------

func TestAuditLifecycleAndQuery(t *testing.T) {
	e := newEnv(t)
	id, _ := e.createKey(map[string]any{"name": "audited"})
	e.do(http.MethodPatch, "/api/jbox/api-keys/"+id, map[string]any{"name": "audited2"}, nil)
	e.do(http.MethodPost, "/api/jbox/api-keys/"+id+"/rotate", nil, nil)

	page, err := e.mgr.Audit().Query(AuditQuery{Source: AuditSourcePersistent})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if page.Total < 3 {
		t.Fatalf("audit total = %d, want >= 3", page.Total)
	}
	events := map[string]bool{}
	for _, entry := range page.Items {
		events[entry.Event] = true
	}
	for _, want := range []string{EventKeyCreated, EventKeyUpdated, EventKeyRotated} {
		if !events[want] {
			t.Fatalf("missing audit event %q (have %v)", want, events)
		}
	}
	if len(page.Items) > 1 && page.Items[0].ID <= page.Items[1].ID {
		t.Fatalf("audit not ordered newest-first")
	}

	byKey, err := e.mgr.Audit().Query(AuditQuery{Source: AuditSourcePersistent, KeyID: id})
	if err != nil {
		t.Fatalf("query by key: %v", err)
	}
	if byKey.Total == 0 {
		t.Fatalf("keyId filter returned nothing")
	}
	for _, entry := range byKey.Items {
		if entry.KeyID != id {
			t.Fatalf("keyId filter leaked %q", entry.KeyID)
		}
	}

	byEvent, err := e.mgr.Audit().Query(AuditQuery{Source: AuditSourcePersistent, Event: EventKeyRotated})
	if err != nil {
		t.Fatalf("query by event: %v", err)
	}
	if byEvent.Total != 1 {
		t.Fatalf("event filter total = %d, want 1", byEvent.Total)
	}

	paged, err := e.mgr.Audit().Query(AuditQuery{Source: AuditSourcePersistent, Page: 1, PageSize: 1})
	if err != nil {
		t.Fatalf("paged query: %v", err)
	}
	if len(paged.Items) != 1 {
		t.Fatalf("page size not honoured: %d", len(paged.Items))
	}

	if _, err := e.mgr.Audit().Query(AuditQuery{Source: "bogus"}); err == nil {
		t.Fatalf("bogus source accepted")
	}

	rec := e.do(http.MethodGet, "/api/jbox/api-keys/audit?keyId="+id+"&limit=5", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("audit endpoint = %d %s", rec.Code, rec.Body.String())
	}
	payload := e.body(rec)
	if payload["pageSize"] != float64(5) {
		t.Fatalf("limit alias not applied: %v", payload["pageSize"])
	}
	for _, field := range []string{"total", "items", "rejections", "entries"} {
		if payload[field] == nil {
			t.Fatalf("audit payload missing %q: %s", field, rec.Body.String())
		}
	}
	if bad := e.do(http.MethodGet, "/api/jbox/api-keys/audit?source=bogus", nil, nil); bad.Code != http.StatusBadRequest {
		t.Fatalf("bad source endpoint = %d, want 400", bad.Code)
	}

	// status filter: seed real rejections (401 and 403) then filter on 401.
	handler := e.mgr.GuardMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	// 401: unknown key.
	badReq := httptest.NewRequest(http.MethodGet, "/api/jbox/x", nil)
	badReq.RemoteAddr = "198.51.100.30:1111"
	badReq.Header.Set("X-API-Key", TokenPrefix+strings.Repeat("12", TokenBytes))
	handler.ServeHTTP(httptest.NewRecorder(), badReq)
	// 403: disabled key.
	disabledID, disabledSecret := e.createKey(map[string]any{"name": "for-status"})
	e.do(http.MethodPatch, "/api/jbox/api-keys/"+disabledID, map[string]any{"enabled": false}, nil)
	disReq := httptest.NewRequest(http.MethodGet, "/api/jbox/x", nil)
	disReq.RemoteAddr = "198.51.100.31:1111"
	disReq.Header.Set("X-API-Key", disabledSecret)
	handler.ServeHTTP(httptest.NewRecorder(), disReq)

	rec401 := e.do(http.MethodGet, "/api/jbox/api-keys/audit?source=rejections&status=401", nil, nil)
	if rec401.Code != http.StatusOK {
		t.Fatalf("status filter endpoint = %d %s", rec401.Code, rec401.Body.String())
	}
	rejections := e.body(rec401)["rejections"].([]any)
	if len(rejections) == 0 {
		t.Fatalf("status filter returned no rejections (expected the 401 record)")
	}
	for _, raw := range rejections {
		if raw.(map[string]any)["status"] != float64(401) {
			t.Fatalf("status filter leaked %v", raw.(map[string]any)["status"])
		}
	}
	rec403 := e.do(http.MethodGet, "/api/jbox/api-keys/audit?source=rejections&status=403", nil, nil)
	if got := e.body(rec403)["total"]; got != float64(1) {
		t.Fatalf("403 filter total = %v, want 1", got)
	}
}

func TestAuditRingBufferCap(t *testing.T) {
	kv, err := storage.Open(filepath.Join(t.TempDir(), "audit.sqlite"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = kv.Close() })
	log := NewAuditLog(kv)
	for i := 0; i < AuditMaxEntries+50; i++ {
		log.Record(AuditEntry{Event: EventAPIWrite, KeyID: "k1", Status: http.StatusOK})
	}
	if n := log.Len(); n != AuditMaxEntries {
		t.Fatalf("ring buffer len = %d, want %d", n, AuditMaxEntries)
	}
	page, err := log.Query(AuditQuery{Source: AuditSourcePersistent, PageSize: 5})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if page.Total != AuditMaxEntries {
		t.Fatalf("total = %d, want %d", page.Total, AuditMaxEntries)
	}

	reloaded := NewAuditLog(kv)
	if n := reloaded.Len(); n != AuditMaxEntries {
		t.Fatalf("reloaded len = %d, want %d", n, AuditMaxEntries)
	}
}

func TestAuditConcurrentAccess(t *testing.T) {
	kv, err := storage.Open(filepath.Join(t.TempDir(), "audit-race.sqlite"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = kv.Close() })
	log := NewAuditLog(kv)

	const writers = 8
	const perWriter = 40
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				log.Record(AuditEntry{
					Event:    EventAPIWrite,
					KeyID:    "concurrent",
					ClientIP: "192.0.2.1",
					Path:     "/api/jbox/x",
					Status:   http.StatusOK,
				})
				_, _ = log.Query(AuditQuery{Source: AuditSourcePersistent, PageSize: 5})
				_ = log.Len()
			}
		}()
	}
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				_, _ = log.Query(AuditQuery{Source: AuditSourceRejections})
			}
		}()
	}
	wg.Wait()

	if n := log.Len(); n != writers*perWriter {
		t.Fatalf("concurrent records = %d, want %d", n, writers*perWriter)
	}
}

func TestConcurrentAuthenticateAndMutate(t *testing.T) {
	e := newEnv(t)
	_, secret := e.createKey(map[string]any{"name": "race", "rateLimitPerMin": 100000})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 30; j++ {
				_, _, _ = e.mgr.AuthenticateRequest(mkReq(secret))
				_ = e.mgr.store.ListKeys(time.Now())
				_ = e.mgr.store.ListGroups()
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 8; j++ {
				g, err := e.mgr.store.CreateGroup(GroupInput{Name: "g-" + itoa(worker) + "-" + itoa(j)}, time.Now())
				if err != nil {
					continue
				}
				_, _ = e.mgr.store.UpdateGroup(g.ID, GroupPatch{Description: strPtr("x")}, time.Now())
				_, _ = e.mgr.store.DeleteGroup(g.ID, time.Now())
			}
		}(i)
	}
	wg.Wait()
}

// ---------- whoami ----------

func TestWhoami(t *testing.T) {
	e := newEnv(t)
	_, secret := e.createKey(map[string]any{"name": "who", "scopes": []string{"proxies:read"}})
	handler := e.mgr.GuardMiddleware(e.mux)

	req := httptest.NewRequest(http.MethodGet, "/api/jbox/api-keys/whoami", nil)
	req.Header.Set("X-API-Key", secret)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("whoami = %d %s", rec.Code, rec.Body.String())
	}
	payload := e.body(rec)
	if payload["kind"] != "api_key" || payload["keyName"] != "who" {
		t.Fatalf("whoami payload = %s", rec.Body.String())
	}
	if payload["accessMode"] != "read_only" {
		t.Fatalf("accessMode = %v", payload["accessMode"])
	}
	scopes, _ := payload["scopes"].([]any)
	if len(scopes) != 1 || scopes[0] != "proxies:read" {
		t.Fatalf("scopes = %v", scopes)
	}
	if _, leaked := payload["keyHash"]; leaked {
		t.Fatalf("whoami leaked keyHash")
	}

	sessRec := e.do(http.MethodGet, "/api/jbox/api-keys/whoami", nil, nil)
	if sessRec.Code != http.StatusOK {
		t.Fatalf("session whoami = %d %s", sessRec.Code, sessRec.Body.String())
	}
	if e.body(sessRec)["kind"] != "session" {
		t.Fatalf("session kind = %v", e.body(sessRec)["kind"])
	}
}

// ---------- persistence ----------

func TestStorePersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restart.sqlite")
	kv, err := storage.Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	mgr, err := NewManager(kv)
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	mux := http.NewServeMux()
	mgr.RegisterRoutes(mux)
	e := &env{t: t, mgr: mgr, mux: mux, kv: kv}
	id, secret := e.createKey(map[string]any{"name": "persisted", "scopes": []string{"dns:read"}})
	gid := e.createGroup(map[string]any{"name": "g"})
	if err := kv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	kv2, err := storage.Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = kv2.Close() })
	mgr2, err := NewManager(kv2)
	if err != nil {
		t.Fatalf("manager2: %v", err)
	}
	if n := mgr2.store.CountKeys(); n != 1 {
		t.Fatalf("reloaded keys = %d, want 1", n)
	}
	if n := mgr2.store.CountGroups(); n != 1 {
		t.Fatalf("reloaded groups = %d, want 1", n)
	}
	if _, ok := mgr2.store.GroupByID(gid); !ok {
		t.Fatalf("group id not preserved")
	}
	p, ok, err := mgr2.AuthenticateRequest(mkReq(secret))
	if err != nil || !ok {
		t.Fatalf("reloaded key does not authenticate: %v", err)
	}
	if p.KeyID != id || !HasScope(p, "dns:read") {
		t.Fatalf("reloaded principal = %+v", p)
	}
}

func TestStoreLimits(t *testing.T) {
	kv, err := storage.Open(filepath.Join(t.TempDir(), "limits.sqlite"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = kv.Close() })
	store, err := NewStore(kv)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	for i := 0; i < MaxGroups; i++ {
		if _, err := store.CreateGroup(GroupInput{Name: "g" + itoa(i)}, time.Now()); err != nil {
			t.Fatalf("create group %d: %v", i, err)
		}
	}
	if _, err := store.CreateGroup(GroupInput{Name: "overflow"}, time.Now()); err == nil {
		t.Fatalf("group cap not enforced")
	}
	for i := 0; i < MaxKeys; i++ {
		if _, _, err := store.CreateKey(CreateKeyInput{Name: "k" + itoa(i)}, time.Now()); err != nil {
			t.Fatalf("create key %d: %v", i, err)
		}
	}
	if _, _, err := store.CreateKey(CreateKeyInput{Name: "overflow"}, time.Now()); err == nil {
		t.Fatalf("key cap not enforced")
	}
}
