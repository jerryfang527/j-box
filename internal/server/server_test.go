package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jbox/internal/auth"
	"jbox/internal/server"
	"jbox/internal/storage"
)

func TestEndToEndClosedLoop(t *testing.T) {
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
	defer func() { _ = store.Close() }()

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

	// 1. Health & frontend index
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Jbox") {
		t.Fatalf("index.html failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Auth setup -> cookie
	setupBody := bytes.NewBufferString(`{"password":"secret123"}`)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/setup", setupBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("auth setup = %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie after setup")
	}

	// 3. Profile & deploy -> generates etc/sing-box.json
	for _, ep := range []string{
		"/api/jbox/profile",
		"/api/jbox/profile/defaults",
		"/api/jbox/subscriptions",
		"/api/jbox/groups",
		"/api/jbox/config/preview",
		"/api/jbox/service/status",
		"/api/jbox/kernel/version",
		"/api/jbox/kernel/mihomo/compatibility",
		"/api/jbox/node-quality",
		"/api/jbox/failover/status",
		"/api/jbox/dns-filter/records",
		"/api/jbox/dns-filter/summary",
		"/api/jbox/dns/wan",
		"/api/jbox/content-filter",
		"/api/jbox/system/resources",
		"/api/jbox/system/timezone",
		"/api/jbox/diagnostics",
		"/api/jbox/traffic/day",
		"/api/jbox/backup",
		"/api/jbox/rulesets/entries",
		"/api/jbox/policies/entries",
		"/api/jbox/update/status",
		"/api/jbox/client-config",
	} {
		req := httptest.NewRequest(http.MethodGet, ep, nil)
		req.AddCookie(cookies[0])
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", ep, rec.Code, rec.Body.String())
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/jbox/deploy", bytes.NewBufferString(`{}`))
	req.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("deploy = %d %s", rec.Code, rec.Body.String())
	}
	var deployResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &deployResp); err != nil {
		t.Fatal(err)
	}
	if ok, _ := deployResp["ok"].(bool); !ok {
		t.Fatalf("deploy ok != true: %v", deployResp)
	}
	if _, err := os.Stat(filepath.Join(tmp, "etc", "sing-box.json")); err != nil {
		t.Fatalf("expected etc/sing-box.json to be generated: %v", err)
	}

	// 4. Verify traffic persistence, latency samples, and ruleset import/preview
	if err := store.AddTrafficDelta("2026-12-01", 1024, 2048, 3); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/jbox/traffic/month?month=2026-12", nil)
	req.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"down":2048`) {
		t.Fatalf("traffic/month failed: %d %s", rec.Code, rec.Body.String())
	}

	if err := store.RecordLatencySample("HK-01", 42, 95.8); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/jbox/node-quality/scores/history?tag=HK-01", nil)
	req.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"latencyMs":42`) {
		t.Fatalf("node-quality/scores/history failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/jbox/rulesets/import", bytes.NewBufferString(`{"name":"custom","content":"DOMAIN-SUFFIX,google.com\nDOMAIN-SUFFIX,github.com"}`))
	req.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"entryCount":2`) {
		t.Fatalf("rulesets/import failed: %d %s", rec.Code, rec.Body.String())
	}
}
