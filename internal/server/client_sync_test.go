package server_test

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"jbox/internal/auth"
	"jbox/internal/server"
	"jbox/internal/storage"
)

// client_sync_test.go — J-Box M1 客户端同步集成测试。
//
// 走 server.New 真 mux + httptest.NewRequest/Recorder + 临时 SQLite，
// 通过 auth.NewManager + /api/auth/setup 取 session Cookie 访问管理端点；
// 公开的 pair/bundle 请求绝不携带该 Cookie。
//
// KV 契约（与生产实现对齐）：
//   - __internal_client_pairing_code —— 4 位数字配对码
//   - __internal_client_token        —— 客户端同步访问 token
//   - __internal_client_enabled      —— "false" 表示禁用
//   - __internal_router_id           —— 路由器 ID
//   - __internal_paired_clients      —— 已配对客户端 JSON 数组

type clientSyncEnv struct {
	t       *testing.T
	tmp     string
	handler http.Handler
	store   *storage.Store
	cookie  *http.Cookie
}

func newClientSyncEnv(t *testing.T) *clientSyncEnv {
	t.Helper()
	tmp := t.TempDir()
	distDir := filepath.Join(tmp, "panel", "dist")
	if err := os.MkdirAll(distDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "index.html"), []byte("<title>Jbox</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(filepath.Join(tmp, "data", "jbox.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	authMgr, err := auth.NewManager(store)
	if err != nil {
		t.Fatal(err)
	}
	h := server.New(server.Dependencies{
		RootDir:  tmp,
		Platform: "systemd",
		Store:    store,
		Auth:     authMgr,
	})
	env := &clientSyncEnv{t: t, tmp: tmp, handler: h, store: store}
	env.cookie = env.setupAuth("client-sync-pass-" + randHex(t, 6))
	return env
}

func (e *clientSyncEnv) setupAuth(password string) *http.Cookie {
	e.t.Helper()
	rec := httptest.NewRecorder()
	body, _ := json.Marshal(map[string]string{"password": password})
	e.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/setup", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		e.t.Fatalf("auth setup = %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		e.t.Fatal("expected session cookie after setup")
	}
	return cookies[0]
}

// do issues a request through the real mux. useCookie=false for public endpoints.
func (e *clientSyncEnv) do(method, path string, body []byte, useCookie bool, hdr map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if useCookie {
		req.AddCookie(e.cookie)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

// doRemote is do() with an explicit RemoteAddr (IP extraction must not trust XFF).
func (e *clientSyncEnv) doRemote(method, path string, body []byte, remoteAddr string, hdr map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.RemoteAddr = remoteAddr
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

// pairRaw POSTs a pair request with an explicit code (no fatal, no cookie).
func (e *clientSyncEnv) pairRaw(code, deviceID, name, platform, ver string, hdr map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	body, _ := json.Marshal(map[string]string{
		"pairingCode": code, "deviceId": deviceID, "deviceName": name,
		"platform": platform, "appVersion": ver,
	})
	return e.do(http.MethodPost, "/api/jbox/client-sync/pair", body, false, hdr)
}

// bundle issues a GET bundle request with the given auth header/query (no cookie).
func (e *clientSyncEnv) bundle(hdr map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(http.MethodGet, "/api/jbox/client-sync/bundle", nil, false, hdr)
}

func (e *clientSyncEnv) clients() map[string]any {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/jbox/clients", nil, true, nil)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("GET /api/jbox/clients = %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		e.t.Fatalf("clients json: %v (%s)", err, rec.Body.String())
	}
	return out
}

// clientList returns the clients array, failing if it is absent or null.
func (e *clientSyncEnv) clientList() []any {
	e.t.Helper()
	list, ok := e.clients()["clients"].([]any)
	if !ok {
		e.t.Fatalf("clients must be a JSON array (never null), got %T", e.clients()["clients"])
	}
	return list
}

func (e *clientSyncEnv) clientConfig() map[string]any {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/jbox/client-config", nil, true, nil)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("GET /api/jbox/client-config = %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		e.t.Fatalf("client-config json: %v (%s)", err, rec.Body.String())
	}
	return out
}

func (e *clientSyncEnv) patchEnabled(enabled bool) {
	e.t.Helper()
	body, _ := json.Marshal(map[string]bool{"enabled": enabled})
	rec := e.do(http.MethodPatch, "/api/jbox/client-config/enabled", body, true, nil)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("PATCH client-config/enabled = %d %s", rec.Code, rec.Body.String())
	}
}

func (e *clientSyncEnv) pairingCode() string {
	e.t.Helper()
	code, _ := e.clientConfig()["pairingCode"].(string)
	return code
}

func (e *clientSyncEnv) setPairingCode(code string) {
	e.t.Helper()
	// Force token+code initialization first: pair/bundle call
	// ensureClientTokenAndCode(false), which regenerates BOTH token and code
	// whenever the token is still empty — that would clobber a code we set
	// directly. A config read materializes the token without rotating.
	_ = e.clientConfig()
	if err := e.store.SetKV("__internal_client_pairing_code", code); err != nil {
		e.t.Fatal(err)
	}
}

func (e *clientSyncEnv) findClient(deviceID string) map[string]any {
	e.t.Helper()
	for _, c := range e.clientList() {
		if m, ok := c.(map[string]any); ok {
			if id, _ := m["deviceId"].(string); id == deviceID {
				return m
			}
		}
	}
	e.t.Fatalf("client %q not found in %v", deviceID, e.clientList())
	return nil
}

// setClientLastSync pre-seeds an old lastSyncAt for a paired client directly in
// the KV store, so a later bundle with ?deviceId= can be observed updating it.
func (e *clientSyncEnv) setClientLastSync(deviceID, ts string) {
	e.t.Helper()
	raw, ok, _ := e.store.GetKV("__internal_paired_clients")
	var clients []map[string]any
	if ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &clients)
	}
	for i := range clients {
		if clients[i]["deviceId"] == deviceID {
			clients[i]["lastSyncAt"] = ts
		}
	}
	b, _ := json.Marshal(clients)
	if err := e.store.SetKV("__internal_paired_clients", string(b)); err != nil {
		e.t.Fatal(err)
	}
}

func randHex(t *testing.T, n int) string {
	t.Helper()
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(buf)
}

// randomPairingCode returns a random 4-digit code (0000..9999).
func randomPairingCode(t *testing.T) string {
	t.Helper()
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%04d", n.Int64())
}

func assertErr(t *testing.T, rec *httptest.ResponseRecorder, status int, msg string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d (%s)", rec.Code, status, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("error json: %v (%s)", err, rec.Body.String())
	}
	if got, _ := out["error"].(string); got != msg {
		t.Fatalf("error = %q, want %q", got, msg)
	}
}

func decodeBundle(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("bundle = %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("bundle json: %v (%s)", err, rec.Body.String())
	}
	return out
}

// ---------------------------------------------------------------------------
// Seeding
// ---------------------------------------------------------------------------

type seedFixture struct {
	enabledSub  storage.Subscription
	disabledSub storage.Subscription
	group       storage.Group
	creds       []string
}

func (e *clientSyncEnv) seed() seedFixture {
	e.t.Helper()
	f := seedFixture{}
	f.enabledSub = storage.Subscription{ID: "sub-on-" + randHex(e.t, 4), Name: "Seed-Enabled", URL: "https://example.com/on", Enabled: true}
	f.disabledSub = storage.Subscription{ID: "sub-off-" + randHex(e.t, 4), Name: "Seed-Disabled", URL: "https://example.com/off", Enabled: false}
	for _, s := range []storage.Subscription{f.enabledSub, f.disabledSub} {
		if err := e.store.UpsertSubscription(s); err != nil {
			e.t.Fatal(err)
		}
	}
	pw1 := "seed-pw-" + randHex(e.t, 4)
	pw2 := "seed-pw-" + randHex(e.t, 4)
	uuid3 := "6ba7b810-9dad-11d1-80b4-00c04fd430c8"
	perSub := map[string][]storage.Node{
		f.enabledSub.ID: {
			{ID: "n1-" + randHex(e.t, 3), Tag: "HK-01", Protocol: "ss", Server: "1.1.1.1", Port: 443, Extra: map[string]any{"password": pw1, "cipher": "aes-128-gcm"}},
			{ID: "n2-" + randHex(e.t, 3), Tag: "JP-02", Protocol: "trojan", Server: "1.0.0.2", Port: 80, Extra: map[string]any{"password": pw2}},
		},
		f.disabledSub.ID: {
			{ID: "n3-" + randHex(e.t, 3), Tag: "US-03", Protocol: "vless", Server: "1.0.0.3", Port: 443, Extra: map[string]any{"uuid": uuid3, "flow": "xtls-rprx-vision"}},
		},
	}
	for subID, ns := range perSub {
		if err := e.store.ReplaceSubNodes(subID, ns); err != nil {
			e.t.Fatal(err)
		}
	}
	f.group = storage.Group{ID: "grp-" + randHex(e.t, 3), Name: "Seed-Group", Type: "selector", Mode: "static", Enabled: true, Members: []string{"HK-01", "JP-02"}, Outbounds: []string{"HK-01", "JP-02"}}
	groups, err := e.store.ListGroups()
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.store.ReplaceGroups(append(groups, f.group)); err != nil {
		e.t.Fatal(err)
	}
	f.creds = []string{pw1, pw2, uuid3}
	return f
}

// ---------------------------------------------------------------------------
// 1. client-config：pairingCode / token / pairLink / 稳定性 / 前导 0
// ---------------------------------------------------------------------------

func TestClientSyncConfig(t *testing.T) {
	env := newClientSyncEnv(t)
	cfg := env.clientConfig()

	code, _ := cfg["pairingCode"].(string)
	if !regexp.MustCompile(`^[0-9]{4}$`).MatchString(code) {
		t.Fatalf("pairingCode = %q, want 4 digits", code)
	}
	if tok, _ := cfg["token"].(string); tok == "" {
		t.Fatal("client-config token is empty")
	}

	port, _ := cfg["panelPort"].(float64)
	routerID, _ := cfg["routerId"].(string)
	if port <= 0 || routerID == "" {
		t.Fatalf("panelPort/routerId invalid: %v %q", port, routerID)
	}

	lan, _ := cfg["lanAddresses"].([]any)
	wantLink := ""
	if len(lan) > 0 {
		first, _ := lan[0].(string)
		wantLink = fmt.Sprintf("jbox://pair?host=%s&port=%d&routerId=%s", first, int(port), routerID)
	}
	if got, _ := cfg["pairLink"].(string); got != wantLink {
		t.Fatalf("pairLink = %q, want %q", got, wantLink)
	}

	// 字段稳定且持久化。
	cfg2 := env.clientConfig()
	for _, k := range []string{"pairingCode", "token", "routerId", "routerName", "panelPort"} {
		if fmt.Sprint(cfg[k]) != fmt.Sprint(cfg2[k]) {
			t.Fatalf("%s not stable: %v vs %v", k, cfg[k], cfg2[k])
		}
	}
	if _, ok := cfg["lanAddresses"].([]any); !ok {
		t.Fatalf("lanAddresses should be an array, got %T", cfg["lanAddresses"])
	}

	// 前导 0 必须保留（0000 是合法码）。
	env.setPairingCode("0000")
	if got := env.pairingCode(); got != "0000" {
		t.Fatalf("seeded pairingCode 0000 read back as %q", got)
	}
}

// ---------------------------------------------------------------------------
// 2. pair：错码 / 正确 / 空 deviceId / upsert / RemoteAddr 去 port（不信任 XFF）
// ---------------------------------------------------------------------------

func TestClientSyncPair(t *testing.T) {
	env := newClientSyncEnv(t)
	code := randomPairingCode(t)
	wrong := randomPairingCode(t)
	for wrong == code {
		wrong = randomPairingCode(t)
	}
	env.setPairingCode(code)

	// 初始 clients 为空数组（非 null）。
	if list := env.clientList(); list == nil || len(list) != 0 {
		t.Fatalf("initial clients = %v, want empty non-null array", list)
	}

	// 错码 → 401，且不注册任何客户端。
	rec := env.pairRaw(wrong, "dev-bad", "Bad", "windows", "0.0.1", nil)
	assertErr(t, rec, http.StatusUnauthorized, "invalid pairing code")
	if n := len(env.clientList()); n != 0 {
		t.Fatalf("failed pair must not register a client, got %d", n)
	}

	// 正确码 → 200，响应含 token/routerId/routerName/deviceId/schemaVersion。
	rec = env.pairRaw(code, "dev-alpha", "Alpha", "windows", "1.0.0", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair = %d %s", rec.Code, rec.Body.String())
	}
	var res map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("pair json: %v (%s)", err, rec.Body.String())
	}
	for _, k := range []string{"token", "routerId", "routerName", "deviceId"} {
		if s, _ := res[k].(string); s == "" {
			t.Fatalf("pair response %q empty: %s", k, rec.Body.String())
		}
	}
	if sv, _ := res["schemaVersion"].(float64); sv != 1 {
		t.Fatalf("pair schemaVersion = %v, want 1", res["schemaVersion"])
	}
	if res["deviceId"] != "dev-alpha" {
		t.Fatalf("pair deviceId = %v, want dev-alpha", res["deviceId"])
	}

	// 客户端出现在管理列表，字段齐全。
	c := env.findClient("dev-alpha")
	for _, k := range []string{"deviceId", "deviceName", "platform", "appVersion", "pairedAt", "lastSyncAt", "lastIP"} {
		if _, ok := c[k]; !ok {
			t.Fatalf("clients entry missing %q: %v", k, c)
		}
	}
	for _, k := range []string{"deviceName", "platform", "appVersion"} {
		if c[k] == "" {
			t.Fatalf("clients entry %s is empty", k)
		}
	}

	// 空 deviceId → 自动 hex（16 字节 = 32 hex 字符）。
	rec = env.pairRaw(code, "", "", "", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair empty deviceId = %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if autoID, _ := res["deviceId"].(string); !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(autoID) {
		t.Fatalf("auto deviceId = %q, want 32 hex chars", autoID)
	}

	// 重复 deviceId 是 upsert，不增加数量。
	before := len(env.clientList())
	rec = env.pairRaw(code, "dev-alpha", "Alpha-2", "windows", "1.0.1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-pair = %d %s", rec.Code, rec.Body.String())
	}
	if after := len(env.clientList()); after != before {
		t.Fatalf("re-pair changed client count %d -> %d", before, after)
	}

	// IP 取 RemoteAddr 去 port，不信任 XFF。
	rec = env.doRemote(http.MethodPost, "/api/jbox/client-sync/pair",
		mustJSON(t, map[string]string{"pairingCode": code, "deviceId": "dev-ip", "deviceName": "IP", "platform": "ios", "appVersion": "1.0.0"}),
		"203.0.113.9:4444", map[string]string{"X-Forwarded-For": "9.9.9.9"})
	if rec.Code != http.StatusOK {
		t.Fatalf("pair ip = %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := env.findClient("dev-ip")["lastIP"].(string); got != "203.0.113.9" {
		t.Fatalf("lastIP = %q, want 203.0.113.9 (XFF must be ignored)", got)
	}
}

// ---------------------------------------------------------------------------
// 3. bundle：认证 / 真 profile / 全量节点 / 不泄露敏感信息 / lastSync 更新
// ---------------------------------------------------------------------------

func TestClientSyncBundle(t *testing.T) {
	env := newClientSyncEnv(t)
	f := env.seed()

	// seed 非默认 profile，证明 bundle 的 profile 来自 cfgSvc.GetProfile 而非默认值。
	ctrlSecret := "SECRET-CTRL-" + randHex(t, 8)
	profileJSON := fmt.Sprintf(`{"kernel":"sing-box","mixedPort":12345,"controllerAddr":"127.0.0.1:9090","controllerSecret":%q}`, ctrlSecret)
	if err := env.store.SetKV("__internal_profile_json", profileJSON); err != nil {
		t.Fatal(err)
	}

	// 无 token / 错误 token → 401。
	assertErr(t, env.bundle(nil), http.StatusUnauthorized, "invalid client token")
	assertErr(t, env.bundle(bearer("wrong-token")), http.StatusUnauthorized, "invalid client token")

	// 正确 pair 后拿到 token。
	code := randomPairingCode(t)
	env.setPairingCode(code)
	rec := env.pairRaw(code, "dev-b", "B", "windows", "1.0.0", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair = %d %s", rec.Code, rec.Body.String())
	}
	var pairRes map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &pairRes)
	token, _ := pairRes["token"].(string)
	if token == "" {
		t.Fatal("pair token empty")
	}

	// Bearer 认证 → 200；query token 认证 → 200。
	body := decodeBundle(t, env.bundle(bearer(token)))
	qrec := env.do(http.MethodGet, "/api/jbox/client-sync/bundle?token="+token, nil, false, nil)
	_ = decodeBundle(t, qrec)

	// schema 契约。
	if sv, _ := body["schemaVersion"].(float64); sv != 1 {
		t.Fatalf("schemaVersion = %v, want 1", body["schemaVersion"])
	}
	if ea, _ := body["exportedAt"].(string); ea == "" {
		t.Fatal("exportedAt empty")
	} else if _, err := time.Parse(time.RFC3339, ea); err != nil {
		t.Fatalf("exportedAt not RFC3339: %q", ea)
	}
	for _, k := range []string{"routerId", "routerName"} {
		if s, _ := body[k].(string); s == "" {
			t.Fatalf("bundle %q empty", k)
		}
	}
	for _, k := range []string{"profile", "subscriptions", "nodes", "groups"} {
		if _, ok := body[k]; !ok {
			t.Fatalf("bundle missing %q", k)
		}
	}

	// profile 来自 GetProfile：非默认 mixedPort；controllerSecret 已清空。
	profile, _ := body["profile"].(map[string]any)
	if mp, _ := profile["mixedPort"].(float64); mp != 12345 {
		t.Fatalf("profile.mixedPort = %v, want 12345 (callback non-default)", profile["mixedPort"])
	}
	if cs, _ := profile["controllerSecret"].(string); cs != "" {
		t.Fatalf("profile.controllerSecret not cleared: %q", cs)
	}

	// seed 数据全部导出：subscriptions / groups / 全量节点（含禁用订阅节点）。
	subsJSON, _ := json.Marshal(body["subscriptions"])
	if !strings.Contains(string(subsJSON), f.enabledSub.Name) || !strings.Contains(string(subsJSON), f.disabledSub.Name) {
		t.Fatalf("subscriptions missing seed rows: %s", subsJSON)
	}
	groupsJSON, _ := json.Marshal(body["groups"])
	if !strings.Contains(string(groupsJSON), f.group.Name) {
		t.Fatalf("groups missing seed group: %s", groupsJSON)
	}
	nodesJSON, _ := json.Marshal(body["nodes"])
	if !strings.Contains(string(nodesJSON), "US-03") {
		t.Fatalf("nodes missing disabled-subscription node (want ListNodes(false)): %s", nodesJSON)
	}
	// 节点连接凭据仍保留。
	for _, cred := range f.creds {
		if !strings.Contains(string(nodesJSON), cred) {
			t.Fatalf("nodes missing connection credential %q: %s", cred, nodesJSON)
		}
	}

	// 不泄露：auth 密码哈希/明文、session key、原 controller secret。
	var secrets []string
	for _, k := range []string{
		"__internal_auth_password_hash",
		"__internal_auth_password_plain",
		"__internal_auth_session_key",
	} {
		if v, ok, _ := env.store.GetKV(k); ok && v != "" {
			secrets = append(secrets, v)
		}
	}
	secrets = append(secrets, ctrlSecret)
	for _, s := range secrets {
		if strings.Contains(rec.Body.String(), s) {
			t.Fatalf("bundle leaked secret %q", s)
		}
	}

	// bundle?deviceId= 后 lastSyncAt 更新（先 pre-seed 旧时间）。
	env.setClientLastSync("dev-b", "2020-01-01T00:00:00Z")
	syncRec := env.do(http.MethodGet, "/api/jbox/client-sync/bundle?token="+token+"&deviceId=dev-b", nil, false, nil)
	if syncRec.Code != http.StatusOK {
		t.Fatalf("bundle with deviceId = %d %s", syncRec.Code, syncRec.Body.String())
	}
	c := env.findClient("dev-b")
	if ls, _ := c["lastSyncAt"].(string); ls == "" || ls == "2020-01-01T00:00:00Z" {
		t.Fatalf("lastSyncAt not updated after bundle: %v", c["lastSyncAt"])
	}
}

// ---------------------------------------------------------------------------
// 4. rotate：旧 token 立即 401；pairingCode 变更旧码 401 新码 200
// ---------------------------------------------------------------------------

func TestClientSyncRotate(t *testing.T) {
	env := newClientSyncEnv(t)
	code := randomPairingCode(t)
	env.setPairingCode(code)

	rec := env.pairRaw(code, "dev-r", "R", "windows", "1.0.0", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair = %d %s", rec.Code, rec.Body.String())
	}
	var res map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	oldToken, _ := res["token"].(string)

	// 旧 token 有效。
	if env.bundle(bearer(oldToken)).Code != http.StatusOK {
		t.Fatal("pre-rotate bundle should be 200")
	}

	// rotate 后旧 token 立即失效。
	rot := env.do(http.MethodPost, "/api/jbox/client-config/rotate", nil, true, nil)
	if rot.Code != http.StatusOK {
		t.Fatalf("rotate = %d %s", rot.Code, rot.Body.String())
	}
	assertErr(t, env.bundle(bearer(oldToken)), http.StatusUnauthorized, "invalid client token")

	// 新 token 可继续访问。
	newCfg := env.clientConfig()
	newToken, _ := newCfg["token"].(string)
	if newToken == "" || newToken == oldToken {
		t.Fatalf("rotate did not change token: old=%q new=%q", oldToken, newToken)
	}
	if env.bundle(bearer(newToken)).Code != http.StatusOK {
		t.Fatal("post-rotate bundle with new token should be 200")
	}

	// pairingCode 变更：旧码 401，新码 200。
	newCode, _ := newCfg["pairingCode"].(string)
	if newCode == "" || newCode == code {
		t.Fatalf("rotate did not change pairing code: old=%q new=%q", code, newCode)
	}
	assertErr(t, env.pairRaw(code, "dev-r2", "R2", "ios", "1.0.0", nil), http.StatusUnauthorized, "invalid pairing code")
	if rec := env.pairRaw(newCode, "dev-r2", "R2", "ios", "1.0.0", nil); rec.Code != http.StatusOK {
		t.Fatalf("pair with new code = %d %s", rec.Code, rec.Body.String())
	}
}

// ---------------------------------------------------------------------------
// 5. enabled=false：pair/bundle 403，恢复后 200
// ---------------------------------------------------------------------------

func TestClientSyncDisabled(t *testing.T) {
	env := newClientSyncEnv(t)
	code := randomPairingCode(t)
	env.setPairingCode(code)

	rec := env.pairRaw(code, "dev-d", "D", "windows", "1.0.0", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair = %d %s", rec.Code, rec.Body.String())
	}
	var res map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	token, _ := res["token"].(string)

	env.patchEnabled(false)
	assertErr(t, env.pairRaw(code, "dev-d2", "D2", "ios", "1.0.0", nil), http.StatusForbidden, "client sync disabled")
	assertErr(t, env.bundle(bearer(token)), http.StatusForbidden, "client sync disabled")

	env.patchEnabled(true)
	if rec := env.pairRaw(code, "dev-d2", "D2", "ios", "1.0.0", nil); rec.Code != http.StatusOK {
		t.Fatalf("pair after re-enable = %d %s", rec.Code, rec.Body.String())
	}
	if env.bundle(bearer(token)).Code != http.StatusOK {
		t.Fatal("bundle after re-enable should be 200")
	}
}

// ---------------------------------------------------------------------------
// 6. DELETE 客户端：移除、幂等、无 cookie 401
// ---------------------------------------------------------------------------

func TestClientSyncDelete(t *testing.T) {
	env := newClientSyncEnv(t)
	code := randomPairingCode(t)
	env.setPairingCode(code)

	rec := env.pairRaw(code, "dev-del", "Del", "windows", "1.0.0", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair = %d %s", rec.Code, rec.Body.String())
	}

	// 管理接口无 cookie → 401。
	if rec := env.do(http.MethodGet, "/api/jbox/clients", nil, false, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET clients without cookie = %d, want 401", rec.Code)
	}
	if rec := env.do(http.MethodDelete, "/api/jbox/clients/dev-del", nil, false, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("DELETE without cookie = %d, want 401", rec.Code)
	}

	// 删除移除，重复删除幂等 200。
	for i := 0; i < 2; i++ {
		del := env.do(http.MethodDelete, "/api/jbox/clients/dev-del", nil, true, nil)
		if del.Code != http.StatusOK {
			t.Fatalf("DELETE #%d = %d %s", i+1, del.Code, del.Body.String())
		}
	}
	for _, c := range env.clientList() {
		if m, ok := c.(map[string]any); ok && m["deviceId"] == "dev-del" {
			t.Fatalf("client dev-del still present after delete: %v", c)
		}
	}
}

// ---------------------------------------------------------------------------
// 7. 边界：坏 JSON 400、空码/空 token 401、并发 pair 无丢失
// ---------------------------------------------------------------------------

func TestClientSyncEdgeCases(t *testing.T) {
	env := newClientSyncEnv(t)

	// 坏 JSON → 400。
	if rec := env.do(http.MethodPost, "/api/jbox/client-sync/pair", []byte("{not json"), false, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json = %d, want 400 (%s)", rec.Code, rec.Body.String())
	}

	// 未初始化：空 token bundle → 401。
	assertErr(t, env.bundle(bearer("")), http.StatusUnauthorized, "invalid client token")

	// 空配对码 pair → 401（ensure 会重新生成码，空码必不匹配）。
	env.setPairingCode("")
	assertErr(t, env.pairRaw("", "dev-x", "X", "windows", "1.0.0", nil), http.StatusUnauthorized, "invalid pairing code")

	// 并发 pair 不同设备，无丢失记录。
	code := randomPairingCode(t)
	env.setPairingCode(code)
	const n = 20
	errCh := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := env.pairRaw(code, fmt.Sprintf("conc-%d", i), fmt.Sprintf("C%d", i), "windows", "1.0.0", nil)
			if rec.Code != http.StatusOK {
				errCh <- fmt.Errorf("concurrent pair %d = %d %s", i, rec.Code, rec.Body.String())
				return
			}
			errCh <- nil
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Error(err)
		}
	}
	if got := len(env.clientList()); got != n {
		t.Fatalf("concurrent pair registered %d clients, want %d", got, n)
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}
