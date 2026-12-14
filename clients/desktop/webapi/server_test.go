package webapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"jbox/clients/core/runtime"
	"jbox/clients/core/store"
	"jbox/clients/daemon/controller"
	"jbox/clients/daemon/platform"
)

// newTestServer wires a Server against a temp-dir store, a real runtime
// manager (no kernel binaries) and the in-memory platform stub.
func newTestServer(t *testing.T) (*Server, *store.Store, platform.SystemHooks) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	rt := runtime.New(dir, nil)
	hooks := platform.DefaultHooks()
	ctrl := controller.New(dir, st, rt, hooks)
	return New(ctrl, st, hooks, "test-version", nil), st, hooks
}

// do issues a request against srv and returns the recorder plus a decoded
// JSON body.
func do(t *testing.T, srv *Server, method, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	out := map[string]any{}
	if strings.TrimSpace(rec.Body.String()) != "" {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode response %q: %v", rec.Body.String(), err)
		}
	}
	return rec, out
}

func TestStatus(t *testing.T) {
	srv, _, _ := newTestServer(t)
	rec, body := do(t, srv, "GET", "/api/status", "")
	if rec.Code != 200 {
		t.Fatalf("status: got %d, want 200", rec.Code)
	}
	if body["appVersion"] != "test-version" {
		t.Errorf("appVersion = %v", body["appVersion"])
	}
	snap, _ := body["state"].(string)
	if snap != controller.StateDisconnected {
		t.Errorf("state = %q, want %q", snap, controller.StateDisconnected)
	}
	prefs, _ := body["prefs"].(map[string]any)
	if prefs == nil {
		t.Fatal("missing prefs in status response")
	}
	if prefs["kernel"] != store.KernelSingBox {
		t.Errorf("prefs.kernel = %v", prefs["kernel"])
	}
}

func TestPrefsGetPut(t *testing.T) {
	srv, st, hooks := newTestServer(t)

	rec, _ := do(t, srv, "GET", "/api/prefs", "")
	if rec.Code != 200 {
		t.Fatalf("prefs GET: got %d", rec.Code)
	}

	putBody := `{"theme":"dark","language":"en-US","directDnsMode":"fakeip","mixedPort":7891,` +
		`"singBoxPath":"/usr/local/bin/sing-box","mihomoPath":"/usr/local/bin/mihomo",` +
		`"pauseWifiSsids":["Home","Office ",""],"autoStart":true}`
	rec, body := do(t, srv, "PUT", "/api/prefs", putBody)
	if rec.Code != 200 {
		t.Fatalf("prefs PUT: got %d body %s", rec.Code, rec.Body.String())
	}
	prefs := body["prefs"].(map[string]any)
	if prefs["theme"] != "dark" {
		t.Errorf("theme = %v", prefs["theme"])
	}
	if prefs["mixedPort"].(float64) != 7891 {
		t.Errorf("mixedPort = %v", prefs["mixedPort"])
	}
	ssids, _ := prefs["pauseWifiSsids"].([]any)
	if len(ssids) != 2 {
		t.Errorf("pauseWifiSsids = %v, want 2 entries after trim", prefs["pauseWifiSsids"])
	}

	// Persisted?
	saved := st.GetPrefs()
	if saved.Theme != "dark" || saved.MixedPort != 7891 {
		t.Errorf("prefs not persisted: %+v", saved)
	}
	// autoStart=true must have registered with the hooks.
	enabled, err := hooks.IsAutoStartEnabled(autoStartName)
	if err != nil {
		t.Fatalf("IsAutoStartEnabled: %v", err)
	}
	if !enabled {
		t.Error("auto-start not registered after PUT autoStart=true")
	}

	// Partial update must not clobber other fields.
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"mixedPort":7892}`)
	if rec.Code != 200 {
		t.Fatalf("prefs partial PUT: got %d", rec.Code)
	}
	saved = st.GetPrefs()
	if saved.Theme != "dark" || saved.MixedPort != 7892 {
		t.Errorf("partial update changed wrong fields: %+v", saved)
	}

	// Invalid port is rejected.
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"mixedPort":0}`)
	if rec.Code != 400 {
		t.Errorf("mixedPort=0: got %d, want 400", rec.Code)
	}

	// Garbage body is rejected.
	rec, _ = do(t, srv, "PUT", "/api/prefs", "not json")
	if rec.Code != 400 {
		t.Errorf("garbage body: got %d, want 400", rec.Code)
	}
}

func TestProfiles(t *testing.T) {
	srv, st, _ := newTestServer(t)

	// Empty list initially.
	rec, body := do(t, srv, "GET", "/api/profiles", "")
	if rec.Code != 200 {
		t.Fatalf("profiles GET: got %d", rec.Code)
	}
	if n := len(body["profiles"].([]any)); n != 0 {
		t.Errorf("expected empty profile list, got %d", n)
	}

	// Insert a profile with a secret token: the API must never echo it.
	if err := st.UpsertProfile(store.ServerProfile{
		ID:        "dev-1",
		Name:      "Home Router",
		ServerURL: "https://jbox.example.com",
		Token:     "super-secret-token",
	}); err != nil {
		t.Fatalf("upsert profile: %v", err)
	}

	rec, body = do(t, srv, "GET", "/api/profiles", "")
	if rec.Code != 200 {
		t.Fatalf("profiles GET: got %d", rec.Code)
	}
	raw := rec.Body.String()
	if strings.Contains(raw, "super-secret-token") {
		t.Error("profile list leaks the pairing token")
	}
	list := body["profiles"].([]any)
	first := list[0].(map[string]any)
	if first["id"] != "dev-1" || first["tokenSet"] != true {
		t.Errorf("profile view = %v", first)
	}
	if tokenLen, _ := first["tokenLength"].(float64); int(tokenLen) != len("super-secret-token") {
		t.Errorf("tokenLength = %v", first["tokenLength"])
	}

	// Activate unknown profile -> 404.
	rec, _ = do(t, srv, "POST", "/api/profiles/nope/activate", "")
	if rec.Code != 404 {
		t.Errorf("activate unknown: got %d, want 404", rec.Code)
	}

	// Activate known profile flips Prefs.ActiveProfileID.
	rec, _ = do(t, srv, "POST", "/api/profiles/dev-1/activate", "")
	if rec.Code != 200 {
		t.Fatalf("activate: got %d", rec.Code)
	}
	if st.GetPrefs().ActiveProfileID != "dev-1" {
		t.Errorf("ActiveProfileID = %q", st.GetPrefs().ActiveProfileID)
	}

	// Sync unknown profile -> 404.
	rec, _ = do(t, srv, "POST", "/api/profiles/nope/sync", "")
	if rec.Code != 404 {
		t.Errorf("sync unknown: got %d, want 404", rec.Code)
	}

	// Delete unknown profile -> 404; delete known -> ok and clears active ref.
	rec, _ = do(t, srv, "DELETE", "/api/profiles/nope", "")
	if rec.Code != 404 {
		t.Errorf("delete unknown: got %d, want 404", rec.Code)
	}
	rec, _ = do(t, srv, "DELETE", "/api/profiles/dev-1", "")
	if rec.Code != 200 {
		t.Fatalf("delete: got %d", rec.Code)
	}
	if st.GetPrefs().ActiveProfileID != "" {
		t.Errorf("active ref not cleared: %q", st.GetPrefs().ActiveProfileID)
	}
}

func TestProxiesAndTrafficNotRunning(t *testing.T) {
	srv, _, _ := newTestServer(t)

	rec, body := do(t, srv, "GET", "/api/proxies", "")
	if rec.Code != 200 {
		t.Fatalf("proxies: got %d", rec.Code)
	}
	if body["running"] != false {
		t.Errorf("running = %v, want false", body["running"])
	}
	if _, ok := body["proxies"].(map[string]any); !ok {
		t.Errorf("proxies not an object: %v", body["proxies"])
	}

	rec, body = do(t, srv, "GET", "/api/traffic", "")
	if rec.Code != 200 {
		t.Fatalf("traffic: got %d", rec.Code)
	}
	if body["up"].(float64) != 0 || body["down"].(float64) != 0 {
		t.Errorf("traffic = %v, want zeros", body)
	}

	rec, body = do(t, srv, "GET", "/api/connections", "")
	if rec.Code != 200 {
		t.Fatalf("connections: got %d", rec.Code)
	}
	if _, ok := body["snapshot"]; !ok {
		t.Error("connections response missing snapshot")
	}

	// Mutations while not running are rejected with 409.
	rec, _ = do(t, srv, "PUT", "/api/proxies/select", `{"group":"G","name":"n"}`)
	if rec.Code != 409 {
		t.Errorf("select not running: got %d, want 409", rec.Code)
	}
	rec, _ = do(t, srv, "POST", "/api/proxies/delay", `{"name":"n"}`)
	if rec.Code != 409 {
		t.Errorf("delay not running: got %d, want 409", rec.Code)
	}

	// Deleting connections while not running is a harmless no-op.
	rec, _ = do(t, srv, "DELETE", "/api/connections", "")
	if rec.Code != 200 {
		t.Errorf("delete all connections: got %d", rec.Code)
	}
}

func TestLogs(t *testing.T) {
	srv, _, _ := newTestServer(t)
	rec, body := do(t, srv, "GET", "/api/logs", "")
	if rec.Code != 200 {
		t.Fatalf("logs: got %d", rec.Code)
	}
	if _, ok := body["logs"].([]any); !ok {
		t.Errorf("logs not an array: %v", body["logs"])
	}
}

func TestFallbackNoDist(t *testing.T) {
	srv, _, _ := newTestServer(t)
	rec, body := do(t, srv, "GET", "/some/spa/route", "")
	if rec.Code != 200 {
		t.Fatalf("fallback: got %d", rec.Code)
	}
	if body["app"] != "jbox-desktop" {
		t.Errorf("fallback body = %v", body)
	}
}

func TestImportProfile(t *testing.T) {
	srv, st, _ := newTestServer(t)

	// Valid jbox-backup payload from router panel export.
	backup := `{
		"format": "jbox-backup",
		"version": 1,
		"exportedAt": "2026-12-14T11:40:00Z",
		"profile": {"kernel": "sing-box", "controllerSecret": "router-secret"},
		"subscriptions": [{"id": "s1", "name": "Sub"}],
		"nodes": [{"id": "n1", "subId": "s1", "name": "HK-01", "protocol": "ss", "server": "hk.example.com", "port": 443}],
		"groups": [{"id": "g1", "name": "Proxy", "type": "selector", "members": ["HK-01"]}]
	}`
	rec, body := do(t, srv, "POST", "/api/profiles/import?name=home-247.json", backup)
	if rec.Code != 200 {
		t.Fatalf("import: got %d body=%s", rec.Code, rec.Body.String())
	}
	if body["nodeCount"].(float64) != 1 || body["groupCount"].(float64) != 1 {
		t.Errorf("counts = %v / %v, want 1 / 1", body["nodeCount"], body["groupCount"])
	}
	profView := body["profile"].(map[string]any)
	if profView["name"] != "home-247" {
		t.Errorf("name = %v, want home-247", profView["name"])
	}
	if profView["offline"] != true {
		t.Errorf("offline = %v, want true", profView["offline"])
	}
	id := profView["id"].(string)
	if st.GetPrefs().ActiveProfileID != id {
		t.Errorf("ActiveProfileID = %q, want %q", st.GetPrefs().ActiveProfileID, id)
	}

	// Syncing an offline profile should fail cleanly with 400.
	rec, _ = do(t, srv, "POST", "/api/profiles/"+id+"/sync", "")
	if rec.Code != 400 {
		t.Errorf("sync offline profile: got %d, want 400", rec.Code)
	}

	// Backup without nodes should return 400.
	emptyNodes := `{"format":"jbox-backup","version":1,"profile":{},"nodes":[],"groups":[]}`
	rec, _ = do(t, srv, "POST", "/api/profiles/import", emptyNodes)
	if rec.Code != 400 {
		t.Errorf("import without nodes: got %d, want 400", rec.Code)
	}
}
