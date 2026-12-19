package webapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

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
	srv := New(ctrl, st, hooks, "test-version", nil)
	srv.SetListenAddr("127.0.0.1:17779")
	return srv, st, hooks
}

// testHost is the loopback Host every legitimate desktop request carries.
const testHost = "127.0.0.1:17779"

// do issues an authenticated request against srv and returns the recorder
// plus a decoded JSON body.
func do(t *testing.T, srv *Server, method, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Host = testHost
	req.Header.Set(TokenHeader, srv.sessionToken)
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

// rawDo issues a request with caller-controlled Host and headers, so the
// guard can be exercised with hostile inputs.
func rawDo(srv *Server, method, path, host, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = host
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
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

func TestNestedStatusAlwaysIncludesVersion(t *testing.T) {
	srv, _, _ := newTestServer(t)
	for _, tc := range []struct {
		path string
		body string
		want int
	}{
		{path: "/api/disconnect", want: 200},
		{path: "/api/connect", want: 500}, // no active profile
		{path: "/api/switch-kernel", body: `{"kernel":"invalid"}`, want: 400},
		{path: "/api/switch-mode", body: `{"mode":"invalid"}`, want: 400},
	} {
		rec, body := do(t, srv, "POST", tc.path, tc.body)
		if rec.Code != tc.want {
			t.Errorf("POST %s: got %d, want %d", tc.path, rec.Code, tc.want)
			continue
		}
		snap, ok := body["status"].(map[string]any)
		if !ok || snap["appVersion"] != "test-version" {
			t.Errorf("POST %s status appVersion = %v", tc.path, body["status"])
		}
	}
}

func TestElevate(t *testing.T) {
	srv, _, _ := newTestServer(t)
	if rec := rawDo(srv, "POST", "/api/elevate", testHost, "", nil); rec.Code != 401 {
		t.Fatalf("elevate without token: got %d, want 401", rec.Code)
	}

	rec, body := do(t, srv, "POST", "/api/elevate", "")
	if rec.Code != 503 {
		t.Fatalf("elevate without callback: got %d, want 503", rec.Code)
	}

	calls := 0
	srv.OnElevate = func() error {
		calls++
		return nil
	}
	rec, body = do(t, srv, "POST", "/api/elevate", "")
	if rec.Code != 200 || body["ok"] != true || calls != 1 {
		t.Fatalf("elevate: code=%d body=%v calls=%d", rec.Code, body, calls)
	}

	srv.OnElevate = func() error { return errors.New("当前平台不支持 UAC 提权重启") }
	rec, body = do(t, srv, "POST", "/api/elevate", "")
	if rec.Code != 500 || body["error"] != "当前平台不支持 UAC 提权重启" {
		t.Fatalf("elevate error: code=%d body=%v", rec.Code, body)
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

func TestSessionTokenIsRandomPerLaunch(t *testing.T) {
	a, _, _ := newTestServer(t)
	b, _, _ := newTestServer(t)
	if len(a.sessionToken) != 64 || len(b.sessionToken) != 64 {
		t.Fatalf("token length = %d / %d, want 64 hex chars", len(a.sessionToken), len(b.sessionToken))
	}
	for _, c := range a.sessionToken {
		if !strings.ContainsRune("0123456789abcdef", c) {
			t.Fatalf("token %q is not lowercase hex", a.sessionToken)
		}
	}
	if a.sessionToken == b.sessionToken {
		t.Fatal("two servers share a session token")
	}
}

// TestGuardBlocksUnauthenticated covers the CSRF / unauthorized-access
// matrix: every row must be answered with the listed status and must never
// reach a handler.
func TestGuardBlocksUnauthenticated(t *testing.T) {
	srv, st, _ := newTestServer(t)
	token := srv.sessionToken
	with := func(extra map[string]string) map[string]string {
		h := map[string]string{TokenHeader: token}
		for k, v := range extra {
			h[k] = v
		}
		return h
	}

	cases := []struct {
		name    string
		method  string
		path    string
		host    string
		body    string
		headers map[string]string
		want    int
	}{
		// --- token ---
		{"no token", "GET", "/api/status", testHost, "", nil, 401},
		{"wrong token", "GET", "/api/status", testHost, "", map[string]string{TokenHeader: strings.Repeat("0", 64)}, 401},
		{"token of another launch", "GET", "/api/status", testHost, "", map[string]string{TokenHeader: strings.Repeat("f", 64)}, 401},
		{"token only in query string", "GET", "/api/status?token=" + token, testHost, "", nil, 401},
		{"truncated token", "GET", "/api/status", testHost, "", map[string]string{TokenHeader: token[:63]}, 401},

		// --- Origin ---
		{"external Origin", "POST", "/api/connect", testHost, "", with(map[string]string{"Origin": "https://evil.example"}), 403},
		{"Origin null", "POST", "/api/connect", testHost, "", with(map[string]string{"Origin": "null"}), 403},
		{"Origin on another loopback port", "POST", "/api/connect", testHost, "", with(map[string]string{"Origin": "http://127.0.0.1:5183"}), 403},
		{"Origin on LAN address", "POST", "/api/connect", testHost, "", with(map[string]string{"Origin": "http://192.168.1.5:17779"}), 403},
		{"Origin with credentials", "POST", "/api/connect", testHost, "", with(map[string]string{"Origin": "http://user@127.0.0.1:17779"}), 403},

		// --- Host (DNS rebinding) ---
		{"Host of a foreign site", "GET", "/api/status", "evil.example:17779", "", with(nil), 403},
		{"Host that merely contains 127.0.0.1", "GET", "/api/status", "127.0.0.1.evil.example", "", with(nil), 403},
		{"LAN Host", "GET", "/", "192.168.1.5:17779", "", nil, 403},

		// --- simple-request content types on writes ---
		{"text/plain write", "POST", "/api/connect", testHost, "{}", with(map[string]string{"Content-Type": "text/plain"}), 403},
		{"form-urlencoded write", "POST", "/api/connect", testHost, "a=b", with(map[string]string{"Content-Type": "application/x-www-form-urlencoded"}), 403},
		{"multipart write", "POST", "/api/connect", testHost, "--x", with(map[string]string{"Content-Type": "multipart/form-data; boundary=x"}), 403},
		{"text/plain PUT", "PUT", "/api/prefs", testHost, `{"theme":"dark"}`, with(map[string]string{"Content-Type": "text/plain"}), 403},

		// --- legitimate requests pass (DELETE /api/connections is a no-op
		// write while the kernel is down, so a 200 proves the handler ran) ---
		{"same-origin 127.0.0.1", "DELETE", "/api/connections", testHost, "", with(map[string]string{"Origin": "http://127.0.0.1:17779"}), 200},
		{"same-origin localhost", "DELETE", "/api/connections", "localhost:17779", "", with(map[string]string{"Origin": "http://localhost:17779"}), 200},
		{"same-origin [::1]", "DELETE", "/api/connections", "[::1]:17779", "", with(map[string]string{"Origin": "http://[::1]:17779"}), 200},
		{"write without content type", "DELETE", "/api/connections", testHost, "", with(nil), 200},
		{"write with JSON + charset", "PUT", "/api/prefs", testHost, `{"mixedPort":7893}`, with(map[string]string{"Content-Type": "application/json; charset=utf-8"}), 200},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := st.GetPrefs()
			rec := rawDo(srv, tc.method, tc.path, tc.host, tc.body, tc.headers)
			if rec.Code != tc.want {
				t.Fatalf("got %d, want %d (body %s)", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want >= 400 {
				// A rejected request must not leak the token nor mutate prefs.
				if strings.Contains(rec.Body.String(), token) {
					t.Error("rejected response leaks the session token")
				}
				if got := st.GetPrefs(); got.MixedPort != before.MixedPort || got.Theme != before.Theme {
					t.Errorf("rejected request mutated prefs: %+v", got)
				}
			}
		})
	}
}

// TestGuardRejectsBeforeRouting makes sure unknown API paths and wrong
// methods are also behind the guard (no 404/405 oracle for unauthenticated
// callers).
func TestGuardRejectsBeforeRouting(t *testing.T) {
	srv, _, _ := newTestServer(t)
	for _, path := range []string{"/api", "/api/does-not-exist", "/api/"} {
		if rec := rawDo(srv, "GET", path, testHost, "", nil); rec.Code != 401 {
			t.Errorf("GET %s without token: got %d, want 401", path, rec.Code)
		}
	}
	if rec := rawDo(srv, "PATCH", "/api/status", testHost, "", map[string]string{TokenHeader: srv.sessionToken, "Content-Type": "text/plain"}); rec.Code != 403 {
		t.Errorf("PATCH text/plain: got %d, want 403", rec.Code)
	}
}

func TestIndexInjectsSessionToken(t *testing.T) {
	srv, _, _ := newTestServer(t)
	srv.dist = fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte(`<!doctype html><html lang="zh-CN"><head><meta charset="UTF-8" /><title>J-Box</title></head><body><header>J-Box</header><div id="app"></div></body></html>`)},
		"assets/app.js": &fstest.MapFile{Data: []byte(`console.log("app")`)},
	}
	meta := `<meta name="` + tokenMetaName + `" content="` + srv.sessionToken + `">`

	for _, path := range []string{"/", "/index.html", "/settings", "/proxies/nodes"} {
		rec := rawDo(srv, "GET", path, testHost, "", nil)
		if rec.Code != 200 {
			t.Fatalf("GET %s: got %d", path, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, meta) {
			t.Errorf("GET %s: session token meta tag missing", path)
		}
		// The tag must land inside <head>, ahead of any script that reads it.
		head := strings.Index(body, "<head>")
		title := strings.Index(body, "<title>")
		at := strings.Index(body, meta)
		if head < 0 || title < 0 || at < head || at > title {
			t.Errorf("GET %s: meta tag at %d is not inside <head> (head %d, title %d)", path, at, head, title)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("GET %s: Cache-Control = %q, want no-store", path, got)
		}
		if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("GET %s: X-Frame-Options = %q, want DENY", path, got)
		}
	}

	// Static assets are served verbatim: the token only ever lives in the
	// HTML document.
	rec := rawDo(srv, "GET", "/assets/app.js", testHost, "", nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), srv.sessionToken) {
		t.Errorf("asset response carries the token: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Count(rec.Header().Get("Content-Type"), "javascript") != 1 {
		t.Errorf("asset content type = %q", rec.Header().Get("Content-Type"))
	}
}

func TestInjectSessionTokenPlacement(t *testing.T) {
	const meta = `<meta name="jbox-token" content="tok">`
	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"after head", "<html><head><title>t</title></head><body></body></html>", "<html><head>\n" + meta + "<title>t</title></head><body></body></html>"},
		{"uppercase tag", "<HTML><HEAD ><meta charset=\"utf-8\"></HEAD></HTML>", "<HTML><HEAD >\n" + meta + "<meta charset=\"utf-8\"></HEAD></HTML>"},
		{"header must not match", "<html><body><header>h</header></body></html>", "<html>\n" + meta + "<body><header>h</header></body></html>"},
		{"no html tag", "<!doctype html><body></body>", meta + "\n<!doctype html><body></body>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(injectSessionToken([]byte(tc.doc), "tok")); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPrefsSwitchFields(t *testing.T) {
	srv, st, _ := newTestServer(t)

	// Current controller semantics pre-validate a rendered config for every
	// kernel/mode switch, including while disconnected. Start with a valid
	// active profile and TUN, then switch to Mihomo + system proxy without
	// requiring root on the non-Windows test host.
	backup := `{"format":"jbox-backup","version":1,"profile":{"kernel":"sing-box"},"subscriptions":[{"id":"s1","name":"Sub"}],"nodes":[{"id":"n1","subId":"s1","name":"HK-01","tag":"HK-01","protocol":"ss","server":"hk.example.com","port":443,"extra":{"cipher":"aes-256-gcm","password":"secret"}}],"groups":[{"id":"g1","name":"Proxy","type":"selector","members":["HK-01"]}]}`
	rec, body := do(t, srv, "POST", "/api/profiles/import", backup)
	if rec.Code != 200 {
		t.Fatalf("import switch fixture: got %d body %s", rec.Code, rec.Body.String())
	}
	initial := st.GetPrefs()
	initial.ProxyMode = store.ProxyModeTUN
	if err := st.SavePrefs(initial); err != nil {
		t.Fatalf("seed proxy mode: %v", err)
	}

	// kernel / proxyMode are persisted instead of being dropped, alongside
	// the plain fields in the same request.
	rec, body = do(t, srv, "PUT", "/api/prefs", `{"kernel":"mihomo","proxyMode":"sysproxy","theme":"dark"}`)
	if rec.Code != 200 {
		t.Fatalf("PUT kernel/proxyMode: got %d body %s", rec.Code, rec.Body.String())
	}
	prefs := body["prefs"].(map[string]any)
	if prefs["kernel"] != "mihomo" || prefs["proxyMode"] != "sysproxy" || prefs["theme"] != "dark" {
		t.Errorf("response prefs = %v", prefs)
	}
	if saved := st.GetPrefs(); saved.Kernel != "mihomo" || saved.ProxyMode != "sysproxy" || saved.Theme != "dark" {
		t.Errorf("not persisted: %+v", saved)
	}

	// Partial updates must leave the switch fields alone.
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"mixedPort":7893}`)
	if rec.Code != 200 {
		t.Fatalf("partial PUT: got %d", rec.Code)
	}
	if saved := st.GetPrefs(); saved.Kernel != "mihomo" || saved.ProxyMode != "sysproxy" {
		t.Errorf("partial update changed switch fields: %+v", saved)
	}

	// Echoing the stored values is a no-op that still reports success.
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"kernel":"mihomo","proxyMode":"sysproxy"}`)
	if rec.Code != 200 {
		t.Errorf("echo PUT: got %d, want 200", rec.Code)
	}

	// Invalid values are rejected before anything in the body is persisted.
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"kernel":"clash","language":"en-US"}`)
	if rec.Code != 400 {
		t.Errorf("invalid kernel: got %d, want 400", rec.Code)
	}
	if saved := st.GetPrefs(); saved.Kernel != "mihomo" || saved.Language == "en-US" {
		t.Errorf("invalid kernel request persisted changes: %+v", saved)
	}
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"proxyMode":"socks","theme":"light"}`)
	if rec.Code != 400 {
		t.Errorf("invalid proxy mode: got %d, want 400", rec.Code)
	}
	if saved := st.GetPrefs(); saved.ProxyMode != "sysproxy" || saved.Theme == "light" {
		t.Errorf("invalid proxy mode request persisted changes: %+v", saved)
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

func TestLogLimit(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{raw: "", want: 200},
		{raw: "1", want: 1},
		{raw: "1000", want: 1000},
		{raw: "1001", want: 1000},
		{raw: "0", want: 200},
		{raw: "-1", want: 200},
		{raw: "bad", want: 200},
	} {
		if got := logLimit(tc.raw); got != tc.want {
			t.Errorf("logLimit(%q) = %d, want %d", tc.raw, got, tc.want)
		}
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

func TestPrefsFirstTierFields(t *testing.T) {
	srv, st, _ := newTestServer(t)

	putBody := `{"ipv6":true,"allTraffic":true,"directBypass":true,"connectOnStartup":true,` +
		`"speedtestUrl":"https://www.gstatic.com/generate_204","speedtestTimeoutMs":3000,` +
		`"latencyLowMs":100,"latencyMedMs":300,"updateSource":"github"}`
	rec, body := do(t, srv, "PUT", "/api/prefs", putBody)
	if rec.Code != 200 {
		t.Fatalf("prefs PUT first-tier: got %d body %s", rec.Code, rec.Body.String())
	}
	prefs := body["prefs"].(map[string]any)
	if prefs["ipv6"] != true || prefs["allTraffic"] != true || prefs["directBypass"] != true || prefs["connectOnStartup"] != true {
		t.Errorf("toggle fields = %v", prefs)
	}
	if prefs["speedtestUrl"] != "https://www.gstatic.com/generate_204" || prefs["speedtestTimeoutMs"].(float64) != 3000 {
		t.Errorf("speedtest fields = %v", prefs)
	}
	if prefs["latencyLowMs"].(float64) != 100 || prefs["latencyMedMs"].(float64) != 300 {
		t.Errorf("latency fields = %v", prefs)
	}
	if prefs["updateSource"] != "github" {
		t.Errorf("updateSource = %v", prefs["updateSource"])
	}

	saved := st.GetPrefs()
	if !saved.IPv6 || !saved.AllTraffic || !saved.DirectBypass || !saved.ConnectOnStartup ||
		saved.SpeedtestURL != "https://www.gstatic.com/generate_204" || saved.SpeedtestTimeoutMs != 3000 ||
		saved.LatencyLowMs != 100 || saved.LatencyMedMs != 300 || saved.UpdateSource != "github" {
		t.Errorf("first-tier prefs not persisted: %+v", saved)
	}

	// latencyMedMs must stay above latencyLowMs.
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"latencyLowMs":500,"latencyMedMs":300}`)
	if rec.Code != 400 {
		t.Errorf("latencyMedMs <= latencyLowMs: got %d, want 400", rec.Code)
	}

	// Speedtest timeout must be positive.
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"speedtestTimeoutMs":0}`)
	if rec.Code != 400 {
		t.Errorf("speedtestTimeoutMs=0: got %d, want 400", rec.Code)
	}

	// Blank updateSource is rejected.
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"updateSource":"  "}`)
	if rec.Code != 400 {
		t.Errorf("blank updateSource: got %d, want 400", rec.Code)
	}
}

func TestCustomRuleValidation(t *testing.T) {
	srv, st, _ := newTestServer(t)

	valid := `{"customRules":[` +
		`{"type":"domain_suffix","value":"google.com","action":"proxy","remark":"Google 走代理"},` +
		`{"type":"ip_cidr","value":"192.168.0.0/16","action":"direct"}]}`
	rec, body := do(t, srv, "PUT", "/api/prefs", valid)
	if rec.Code != 200 {
		t.Fatalf("valid customRules: got %d body %s", rec.Code, rec.Body.String())
	}
	prefs := body["prefs"].(map[string]any)
	rules := prefs["customRules"].([]any)
	if len(rules) != 2 {
		t.Fatalf("customRules len = %d, want 2", len(rules))
	}
	first := rules[0].(map[string]any)
	if first["type"] != "domain_suffix" || first["action"] != "proxy" || first["value"] != "google.com" {
		t.Errorf("rule[0] = %v", first)
	}
	// Backend must assign IDs to rules that arrive without one.
	if first["id"] == "" || first["id"] == nil {
		t.Errorf("rule[0].id not assigned: %v", first)
	}
	if got := st.GetPrefs().CustomRules; len(got) != 2 || got[0].ID == "" {
		t.Errorf("customRules not persisted with IDs: %+v", got)
	}

	// Unsupported type, action and empty value are each rejected and must
	// not clobber the previously saved list.
	bad := []string{
		`{"customRules":[{"type":"regex","value":"x","action":"proxy"}]}`,
		`{"customRules":[{"type":"domain","value":"x","action":"reject"}]}`,
		`{"customRules":[{"type":"domain","value":"  ","action":"direct"}]}`,
	}
	for _, b := range bad {
		rec, _ = do(t, srv, "PUT", "/api/prefs", b)
		if rec.Code != 400 {
			t.Errorf("bad rule %s: got %d, want 400", b, rec.Code)
		}
	}
	if got := st.GetPrefs().CustomRules; len(got) != 2 {
		t.Errorf("bad rule mutated stored list: %+v", got)
	}
}

func TestUpdateReleases(t *testing.T) {
	srv, _, _ := newTestServer(t)

	// Serve a fake GitHub release list from a local server and point the
	// ?source= query at it. The updater appends the release-list path after
	// the source prefix, so any path yields the same payload here.
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"tag_name":"client-v0.5.0","name":"v0.5.0","body":"first notes","html_url":"https://github.com/jerryfang527/j-box/releases/tag/client-v0.5.0","draft":false,"prerelease":true,"published_at":"2026-12-18T00:00:00Z","assets":[]},
			{"tag_name":"client-v0.4.9","name":"v0.4.9","body":"second notes","html_url":"https://github.com/jerryfang527/j-box/releases/tag/client-v0.4.9","draft":false,"prerelease":true,"published_at":"2026-12-17T00:00:00Z","assets":[]},
			{"tag_name":"router-v1.0.0","name":"router","body":"not a client","html_url":"https://github.com/jerryfang527/j-box/releases/tag/router-v1.0.0","draft":false,"prerelease":false,"published_at":"2026-12-16T00:00:00Z","assets":[]}
		]`))
	}))
	defer fake.Close()

	rec, body := do(t, srv, "GET", "/api/update/releases?source="+fake.URL, "")
	if rec.Code != 200 {
		t.Fatalf("update releases: got %d body %s", rec.Code, rec.Body.String())
	}
	list, ok := body["releases"].([]any)
	if !ok {
		t.Fatalf("releases not an array: %v", body)
	}
	// router-v* is filtered out; only client-v* remain, newest first.
	if len(list) != 2 {
		t.Fatalf("releases len = %d, want 2 (%v)", len(list), body)
	}
	first := list[0].(map[string]any)
	if first["version"] != "0.5.0" || first["tagName"] != "client-v0.5.0" {
		t.Errorf("releases[0] = %v", first)
	}
}

func TestUpdateSourceResolution(t *testing.T) {
	srv, st, _ := newTestServer(t)
	p := st.GetPrefs()
	p.UpdateSource = "github"
	if err := st.SavePrefs(p); err != nil {
		t.Fatalf("seed update source: %v", err)
	}

	if got := srv.updateSource(httptest.NewRequest("GET", "/api/update/check", nil)); got != "github" {
		t.Errorf("updateSource() default = %q, want github", got)
	}
	req := httptest.NewRequest("GET", "/api/update/check?source=mirror.example", nil)
	if got := srv.updateSource(req); got != "mirror.example" {
		t.Errorf("updateSource(query) = %q, want mirror.example", got)
	}
	blank := httptest.NewRequest("GET", "/api/update/check?source=%20%20", nil)
	if got := srv.updateSource(blank); got != "github" {
		t.Errorf("updateSource(blank) = %q, want github", got)
	}
}

func TestPrefsSecondTierFields(t *testing.T) {
	srv, st, _ := newTestServer(t)

	putBody := `{"autoRefreshHours":24,"googleCnRewrite":true,"appsMode":"include","appsList":["chrome.exe","  ","chrome.exe","wechat.exe"]}`
	rec, body := do(t, srv, "PUT", "/api/prefs", putBody)
	if rec.Code != 200 {
		t.Fatalf("prefs PUT second-tier: got %d body %s", rec.Code, rec.Body.String())
	}
	prefs := body["prefs"].(map[string]any)
	if prefs["autoRefreshHours"].(float64) != 24 || prefs["googleCnRewrite"] != true || prefs["appsMode"] != "include" {
		t.Errorf("second-tier fields = %v", prefs)
	}
	apps := prefs["appsList"].([]any)
	if len(apps) != 2 {
		t.Fatalf("appsList = %v, want 2 entries after trim+dedupe", apps)
	}

	saved := st.GetPrefs()
	if saved.AutoRefreshHours != 24 || !saved.GoogleCnRewrite || saved.AppsMode != "include" || len(saved.AppsList) != 2 {
		t.Errorf("second-tier prefs not persisted: %+v", saved)
	}

	// Invalid apps mode is rejected before anything is persisted.
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"appsMode":"bogus"}`)
	if rec.Code != 400 {
		t.Errorf("invalid appsMode: got %d, want 400", rec.Code)
	}
	if got := st.GetPrefs().AppsMode; got != "include" {
		t.Errorf("invalid appsMode mutated stored value: %q", got)
	}

	// Negative auto refresh interval is rejected.
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"autoRefreshHours":-1}`)
	if rec.Code != 400 {
		t.Errorf("negative autoRefreshHours: got %d, want 400", rec.Code)
	}
}

func TestAppsEndpoint(t *testing.T) {
	srv, _, _ := newTestServer(t)
	rec, body := do(t, srv, "GET", "/api/apps", "")
	if rec.Code != 200 {
		t.Fatalf("apps: got %d", rec.Code)
	}
	apps, ok := body["apps"].([]any)
	if !ok {
		t.Fatalf("apps not an array: %v", body)
	}
	// The in-memory stub hooks return no apps on non-Windows, but the field
	// must always be present (and an empty list, never null).
	if apps == nil {
		t.Error("apps is nil, want []")
	}
}

// nodeLinks is a minimal pasted-node payload ImportRawNodes accepts without
// any network access.
func nodeLinks() string {
	ss := "ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:secret")) + "@1.2.3.4:8388#SS-01\n"
	return "trojan://pw@tk.example.com:443?security=tls&sni=tk.example.com#TK-01\n" + ss
}

func TestImportSubscriptionAndList(t *testing.T) {
	srv, _, _ := newTestServer(t)

	// Empty body is rejected.
	rec, _ := do(t, srv, "POST", "/api/profiles/import-subscription", `{"name":"x"}`)
	if rec.Code != 400 {
		t.Errorf("empty import: got %d, want 400", rec.Code)
	}

	rec, body := do(t, srv, "POST", "/api/profiles/import-subscription",
		`{"name":"My Nodes","raw":`+jsonQuote(nodeLinks())+`}`)
	if rec.Code != 200 {
		t.Fatalf("import subscription raw: got %d body %s", rec.Code, rec.Body.String())
	}
	prof := body["profile"].(map[string]any)
	id, _ := prof["id"].(string)
	if id == "" {
		t.Fatalf("imported profile has no id: %v", body)
	}

	rec, body = do(t, srv, "GET", "/api/profiles/"+id+"/subscriptions", "")
	if rec.Code != 200 {
		t.Fatalf("list subscriptions: got %d body %s", rec.Code, rec.Body.String())
	}
	subs := body["subscriptions"].([]any)
	if len(subs) == 0 {
		t.Fatalf("expected at least one subscription, got %v", body)
	}
	first := subs[0].(map[string]any)
	if first["id"] == "" || first["nodeCount"].(float64) <= 0 {
		t.Errorf("subscription view = %v", first)
	}

	// Unknown profile -> 404.
	rec, _ = do(t, srv, "GET", "/api/profiles/nope/subscriptions", "")
	if rec.Code != 404 {
		t.Errorf("unknown profile subscriptions: got %d, want 404", rec.Code)
	}
}

func TestDiagnoseRouteEndpoint(t *testing.T) {
	srv, _, _ := newTestServer(t)

	// No active profile yet -> 404.
	rec, _ := do(t, srv, "POST", "/api/diagnose/route", `{"target":"google.cn"}`)
	if rec.Code != 404 {
		t.Errorf("diagnose without profile: got %d, want 404", rec.Code)
	}

	// Empty target -> 400.
	rec, _ = do(t, srv, "POST", "/api/diagnose/route", `{"target":"  "}`)
	if rec.Code != 400 {
		t.Errorf("diagnose empty target: got %d, want 400", rec.Code)
	}

	// Import a standalone bundle so there is an active profile, then enable
	// Google CN rewrite and confirm the target is routed to the proxy.
	rec, body := do(t, srv, "POST", "/api/profiles/import-subscription",
		`{"name":"Nodes","raw":`+jsonQuote(nodeLinks())+`}`)
	if rec.Code != 200 {
		t.Fatalf("seed diagnose profile: got %d body %s", rec.Code, rec.Body.String())
	}
	_ = body
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"googleCnRewrite":true}`)
	if rec.Code != 200 {
		t.Fatalf("enable googleCnRewrite: got %d body %s", rec.Code, rec.Body.String())
	}

	rec, body = do(t, srv, "POST", "/api/diagnose/route", `{"target":"google.cn"}`)
	if rec.Code != 200 {
		t.Fatalf("diagnose google.cn: got %d body %s", rec.Code, rec.Body.String())
	}
	result := body["result"].(map[string]any)
	if result["action"] != "proxy" {
		t.Errorf("diagnose google.cn action = %v, want proxy (detail %v)", result["action"], result["detail"])
	}
	if !strings.Contains(asTestString(result["matchedRule"]), "Google CN") {
		t.Errorf("diagnose matchedRule = %v, want Google CN rewrite rule", result["matchedRule"])
	}
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func asTestString(v any) string {
	s, _ := v.(string)
	return s
}

func TestUnlockSnapshots(t *testing.T) {
	srv, _, _ := newTestServer(t)

	// Without an active profile the endpoint answers an empty object, never null.
	rec, body := do(t, srv, "GET", "/api/unlock-snapshots", "")
	if rec.Code != 200 {
		t.Fatalf("unlock-snapshots: got %d", rec.Code)
	}
	if len(body) != 0 {
		t.Errorf("expected empty object, got %v", body)
	}

	// Import a backup carrying unlock snapshots, then confirm they surface
	// keyed by node tag.
	backup := `{
		"format":"jbox-backup","version":1,
		"profile":{"kernel":"sing-box"},
		"subscriptions":[{"id":"s1","name":"Sub"}],
		"nodes":[{"id":"n1","subId":"s1","name":"HK-01","tag":"HK-01","protocol":"ss","server":"hk.example.com","port":443}],
		"groups":[{"id":"g1","name":"Proxy","type":"selector","members":["HK-01"]}],
		"unlockSnapshots":{"HK-01":[{"platform":"netflix","status":"unlocked","region":"US","checkedAt":"2026-12-19T00:00:00Z"}]}
	}`
	rec, _ = do(t, srv, "POST", "/api/profiles/import", backup)
	if rec.Code != 200 {
		t.Fatalf("import unlock fixture: got %d body %s", rec.Code, rec.Body.String())
	}

	rec, body = do(t, srv, "GET", "/api/unlock-snapshots", "")
	if rec.Code != 200 {
		t.Fatalf("unlock-snapshots after import: got %d", rec.Code)
	}
	hk, ok := body["HK-01"].([]any)
	if !ok || len(hk) != 1 {
		t.Fatalf("unlock-snapshots HK-01 = %v", body)
	}
	badge := hk[0].(map[string]any)
	if badge["platform"] != "netflix" || badge["status"] != "unlocked" || badge["region"] != "US" {
		t.Errorf("badge = %v", badge)
	}
}

func TestChainProxyPrefs(t *testing.T) {
	srv, st, _ := newTestServer(t)

	// A valid chain is persisted with an assigned ID.
	putBody := `{"chainProxies":[{"name":"HK→US","frontTag":"HK-01","landingTag":"US-01","enabled":true}]}`
	rec, body := do(t, srv, "PUT", "/api/prefs", putBody)
	if rec.Code != 200 {
		t.Fatalf("chainProxies PUT: got %d body %s", rec.Code, rec.Body.String())
	}
	prefs := body["prefs"].(map[string]any)
	chains, ok := prefs["chainProxies"].([]any)
	if !ok || len(chains) != 1 {
		t.Fatalf("chainProxies = %v, want 1 entry", prefs["chainProxies"])
	}
	first := chains[0].(map[string]any)
	if first["frontTag"] != "HK-01" || first["landingTag"] != "US-01" || first["enabled"] != true {
		t.Errorf("chain[0] = %v", first)
	}
	if id, _ := first["id"].(string); id == "" {
		t.Errorf("chain[0].id not assigned: %v", first)
	}
	if got := st.GetPrefs().ChainProxies; len(got) != 1 || got[0].ID == "" {
		t.Errorf("chainProxies not persisted with IDs: %+v", got)
	}

	// Self-loop (front == landing) is rejected with 400.
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"chainProxies":[{"frontTag":"A","landingTag":"A","enabled":true}]}`)
	if rec.Code != 400 {
		t.Errorf("self-loop: got %d, want 400", rec.Code)
	}

	// A cycle (A→B→A) is rejected with 400.
	rec, _ = do(t, srv, "PUT", "/api/prefs",
		`{"chainProxies":[{"frontTag":"A","landingTag":"B","enabled":true},{"frontTag":"B","landingTag":"A","enabled":true}]}`)
	if rec.Code != 400 {
		t.Errorf("cycle: got %d, want 400", rec.Code)
	}

	// Empty frontTag on an enabled chain is rejected with 400.
	rec, _ = do(t, srv, "PUT", "/api/prefs", `{"chainProxies":[{"frontTag":"","landingTag":"A","enabled":true}]}`)
	if rec.Code != 400 {
		t.Errorf("empty frontTag: got %d, want 400", rec.Code)
	}

	// A rejected request must not clobber the previously saved chain list.
	if got := st.GetPrefs().ChainProxies; len(got) != 1 || got[0].FrontTag != "HK-01" {
		t.Errorf("rejected chain request mutated stored list: %+v", got)
	}
}
