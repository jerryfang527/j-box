package configapi

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jbox/internal/engine"
	"jbox/internal/storage"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	store, err := storage.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return NewService(store)
}

func TestSaveProxySelectionRoundTrip(t *testing.T) {
	svc := newTestService(t)

	// Fresh profile: selections must be a non-nil empty map.
	p := svc.GetProfile()
	if p.Selections == nil {
		t.Fatalf("expected non-nil Selections on fresh profile")
	}
	if len(p.Selections) != 0 {
		t.Fatalf("expected empty Selections, got %#v", p.Selections)
	}

	svc.SaveProxySelection("所有-手动", "香港-01")
	svc.SaveProxySelection("PROXY", "AUTO")

	got := svc.GetProfile()
	if got.Selections["所有-手动"] != "香港-01" {
		t.Errorf("Selections[所有-手动] = %q, want 香港-01", got.Selections["所有-手动"])
	}
	if got.Selections["PROXY"] != "AUTO" {
		t.Errorf("Selections[PROXY] = %q, want AUTO", got.Selections["PROXY"])
	}

	// Internal/reserved group names must be ignored.
	svc.SaveProxySelection("__AI_PROBE_0__", "x")
	if _, ok := svc.GetProfile().Selections["__AI_PROBE_0__"]; ok {
		t.Errorf("internal group name should not be persisted")
	}

	// A brand-new Service on the same store must read the same selections back.
	svc2 := NewService(svc.store)
	if got := svc2.GetProfile(); got.Selections["所有-手动"] != "香港-01" {
		t.Errorf("selections not restored across Service instances: %#v", got.Selections)
	}
}

func TestSaveProxySelectionFeedsMihomoBuilder(t *testing.T) {
	svc := newTestService(t)
	nodes := []storage.Node{
		{ID: "n1", Tag: "香港-01", Protocol: "ss", Server: "1.1.1.1", Port: 8388,
			Extra: map[string]any{"cipher": "aes-256-gcm", "password": "pw"}},
		{ID: "n2", Tag: "日本-01", Protocol: "ss", Server: "2.2.2.2", Port: 8388,
			Extra: map[string]any{"cipher": "aes-256-gcm", "password": "pw"}},
	}
	groups := []storage.Group{
		{ID: "g1", Name: "所有-手动", Type: "selector", Enabled: true, Members: []string{"香港-01", "日本-01"}},
	}
	if err := svc.store.ReplaceRawGroups([]map[string]any{
		{"id": "g1", "name": "所有-手动", "type": "selector", "enabled": true, "members": []string{"香港-01", "日本-01"}},
	}); err != nil {
		t.Fatalf("ReplaceRawGroups: %v", err)
	}
	svc.SaveProxySelection("所有-手动", "日本-01")

	p := svc.GetProfile()
	if p.Selections["所有-手动"] != "日本-01" {
		t.Fatalf("selection not restored: %#v", p.Selections)
	}
	yaml, err := engine.BuildMihomoYAML(p, nodes, groups)
	if err != nil {
		t.Fatalf("BuildMihomoYAML: %v", err)
	}
	// The selected member must be first in the selector's proxies list.
	idxSel := strings.Index(yaml, "所有-手动")
	if idxSel < 0 {
		t.Fatalf("group missing from mihomo config")
	}
	segment := yaml[idxSel:]
	idxJP := strings.Index(segment, "日本-01")
	idxHK := strings.Index(segment, "香港-01")
	if idxJP < 0 || idxHK < 0 {
		t.Fatalf("members missing in group segment")
	}
	if idxJP > idxHK {
		t.Errorf("selected node 日本-01 should precede 香港-01 in group (jp=%d hk=%d)", idxJP, idxHK)
	}
}

func TestHandleSubscriptionsOrderPersists(t *testing.T) {
	svc := newTestService(t)
	ids := []string{"sub-a", "sub-b", "sub-c"}
	for _, id := range ids {
		if err := svc.store.UpsertSubscription(storage.Subscription{
			ID: id, Name: id, URL: "https://example.com/" + id, Enabled: true,
		}); err != nil {
			t.Fatalf("UpsertSubscription: %v", err)
		}
		// Force distinct updated_at ordering so the default DESC order is sub-c, sub-b, sub-a.
		time.Sleep(1100 * time.Millisecond)
	}

	body := `{"ids":["sub-b","sub-a","sub-c"]}`
	req := httptest.NewRequest(http.MethodPut, "/api/jbox/subscriptions/order", strings.NewReader(body))
	rec := httptest.NewRecorder()
	svc.HandleSubscriptionsOrder(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK            bool                   `json:"ok"`
		Applied       bool                   `json:"applied"`
		Order         []string               `json:"order"`
		Subscriptions []storage.Subscription `json:"subscriptions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.OK || !resp.Applied {
		t.Errorf("ok=%v applied=%v", resp.OK, resp.Applied)
	}
	if strings.Join(resp.Order, ",") != "sub-b,sub-a,sub-c" {
		t.Errorf("order = %v", resp.Order)
	}

	// GET must return the persisted order.
	getReq := httptest.NewRequest(http.MethodGet, "/api/jbox/subscriptions", nil)
	getRec := httptest.NewRecorder()
	svc.HandleSubscriptions(getRec, getReq)
	var listResp struct {
		Subscriptions []storage.Subscription `json:"subscriptions"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	got := make([]string, 0, len(listResp.Subscriptions))
	for _, s := range listResp.Subscriptions {
		got = append(got, s.ID)
	}
	if strings.Join(got, ",") != "sub-b,sub-a,sub-c" {
		t.Errorf("GET order = %v, want sub-b,sub-a,sub-c", got)
	}

	// A new Service instance on the same store must honor the persisted order too.
	svc2 := NewService(svc.store)
	ordered, err := svc2.listSubscriptionsOrdered()
	if err != nil {
		t.Fatalf("listSubscriptionsOrdered: %v", err)
	}
	got2 := make([]string, 0, len(ordered))
	for _, s := range ordered {
		got2 = append(got2, s.ID)
	}
	if strings.Join(got2, ",") != "sub-b,sub-a,sub-c" {
		t.Errorf("persisted order after restart = %v", got2)
	}
}

func TestHandleSubscriptionsOrderKeepsUnknownIDsOut(t *testing.T) {
	svc := newTestService(t)
	for _, id := range []string{"s1", "s2"} {
		if err := svc.store.UpsertSubscription(storage.Subscription{ID: id, Name: id, Enabled: true}); err != nil {
			t.Fatalf("UpsertSubscription: %v", err)
		}
	}
	req := httptest.NewRequest(http.MethodPut, "/api/jbox/subscriptions/order",
		strings.NewReader(`{"ids":["s2","does-not-exist","s1"]}`))
	rec := httptest.NewRecorder()
	svc.HandleSubscriptionsOrder(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	ordered, _ := svc.listSubscriptionsOrdered()
	got := []string{}
	for _, s := range ordered {
		got = append(got, s.ID)
	}
	if strings.Join(got, ",") != "s2,s1" {
		t.Errorf("order = %v, want s2,s1 (unknown id dropped)", got)
	}
}

func TestFetchSubRejectsPrivateURL(t *testing.T) {
	svc := newTestService(t)
	// Default service (AllowPrivateSubURLs=false) must reject private targets
	// before any dial happens.
	cases := []string{
		"http://127.0.0.1:8080/sub",
		"http://192.168.1.10/sub",
		"http://172.16.17.1/sub",
		"http://10.0.0.5/sub",
		"http://[::1]:8080/sub",
		"http://169.254.169.254/latest/meta-data/",
	}
	for _, raw := range cases {
		if _, err := svc.doFetchSub(raw, svc.subFetchClient()); err == nil {
			t.Errorf("expected SSRF rejection for %s", raw)
		}
		if err := svc.validateSubURL(raw); err == nil {
			t.Errorf("validateSubURL accepted private URL %s", raw)
		}
	}

	// Non-http schemes and userinfo must be rejected as well.
	for _, raw := range []string{"file:///etc/passwd", "ftp://example.com/x", "https://user:pw@example.com/x"} {
		if err := svc.validateSubURL(raw); err == nil {
			t.Errorf("validateSubURL accepted %s", raw)
		}
	}
}

func TestFetchSubRejectsPrivateURLThroughHandler(t *testing.T) {
	svc := newTestService(t)
	sub := storage.Subscription{ID: "bad", Name: "bad", URL: "http://192.168.1.50/sub", Enabled: true}
	if err := svc.store.UpsertSubscription(sub); err != nil {
		t.Fatalf("UpsertSubscription: %v", err)
	}
	err := svc.fetchAndSaveSub(sub)
	if err == nil {
		t.Fatalf("expected fetchAndSaveSub to reject private URL")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "invalid url") &&
		!strings.Contains(strings.ToLower(err.Error()), "blocked") {
		t.Errorf("unexpected error: %v", err)
	}
	// lastError should be persisted for the panel to display.
	subs, _ := svc.store.ListSubscriptions()
	for _, s := range subs {
		if s.ID == "bad" && s.LastError == "" {
			t.Errorf("expected lastError to be recorded")
		}
	}
}

func TestFetchSubAllowsPrivateWhenOptedIn(t *testing.T) {
	svc := newTestService(t)
	payload := base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:pw"))
	links := "ss://" + payload + "@1.2.3.4:8388#Local%20SS"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); !strings.Contains(got, "clash-verge") {
			t.Errorf("unexpected User-Agent %q", got)
		}
		_, _ = w.Write([]byte(links))
	}))
	defer srv.Close()

	// Without opt-in the loopback test server is blocked.
	if _, err := svc.doFetchSub(srv.URL, svc.subFetchClient()); err == nil {
		t.Fatalf("expected loopback fetch to be blocked by default")
	}

	svc.AllowPrivateSubURLs = true
	svc.HTTPClient = srv.Client()
	sub := storage.Subscription{
		ID: "local", Name: "Local", URL: srv.URL, Enabled: true,
		RenameOptions: map[string]any{"enabled": false},
	}
	if err := svc.store.UpsertSubscription(sub); err != nil {
		t.Fatalf("UpsertSubscription: %v", err)
	}
	if err := svc.fetchAndSaveSub(sub); err != nil {
		t.Fatalf("fetchAndSaveSub with AllowPrivateSubURLs: %v", err)
	}
	nodes, err := svc.store.ListNodes(false)
	if err != nil {
		t.Fatalf("ListNodes: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("expected 1 node, got %d", len(nodes))
	}
	if nodes[0].Protocol != "ss" || nodes[0].Extra["cipher"] != "aes-256-gcm" {
		t.Errorf("node = %+v extra=%#v", nodes[0], nodes[0].Extra)
	}
}

func TestStaleSubRefreshCannotOverwriteNewer(t *testing.T) {
	svc := newTestService(t)
	svc.AllowPrivateSubURLs = true

	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "slow") {
			<-release // hold the first (stale) request open
			_, _ = w.Write([]byte("trojan://stale@1.1.1.1:443#Stale"))
			return
		}
		_, _ = w.Write([]byte("trojan://fresh@2.2.2.2:443#Fresh"))
	}))
	defer srv.Close()
	defer once.Do(func() { close(release) })
	svc.HTTPClient = srv.Client()

	sub := storage.Subscription{ID: "race", Name: "Race", URL: srv.URL + "/slow", Enabled: true,
		RenameOptions: map[string]any{"enabled": false}}
	if err := svc.store.UpsertSubscription(sub); err != nil {
		t.Fatalf("UpsertSubscription: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = svc.fetchAndSaveSub(sub) // stale: started first, finishes last
	}()

	// Wait until the stale attempt has claimed epoch 1.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if svc.isCurrentSubRefresh("race", 1) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Newer refresh (epoch 2) completes while the stale one is still blocked.
	fresh := sub
	fresh.URL = srv.URL + "/fresh"
	if err := svc.fetchAndSaveSub(fresh); err != nil {
		t.Fatalf("fresh fetch failed: %v", err)
	}

	once.Do(func() { close(release) })
	wg.Wait()

	nodes, err := svc.store.ListNodes(false)
	if err != nil {
		t.Fatalf("ListNodes: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("expected 1 node, got %d", len(nodes))
	}
	if nodes[0].Server != "2.2.2.2" || nodes[0].Tag != "Fresh" {
		t.Errorf("stale result overwrote the newer one: %+v", nodes[0])
	}
}

func TestSubscriptionPreviewBlocksPrivateURL(t *testing.T) {
	svc := newTestService(t)
	body := `{"name":"x","url":"http://127.0.0.1:9999/sub"}`
	req := httptest.NewRequest(http.MethodPost, "/api/jbox/subscriptions/preview", strings.NewReader(body))
	rec := httptest.NewRecorder()
	svc.HandleSubscriptionsPreview(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid URL") {
		t.Errorf("expected invalid URL error, got %s", rec.Body.String())
	}
}

func TestRulesetImportBlocksPrivateURL(t *testing.T) {
	svc := newTestService(t)
	body := `{"name":"rs","url":"http://169.254.169.254/latest/meta-data/"}`
	req := httptest.NewRequest(http.MethodPost, "/api/jbox/rulesets/import", strings.NewReader(body))
	rec := httptest.NewRecorder()
	svc.HandleRulesets(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
}
