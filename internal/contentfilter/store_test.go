package contentfilter

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"jbox/internal/storage"
)

func openTestStore(t *testing.T) *storage.Store {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "jbox.sqlite"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

const sampleRules = `# comment line
// slash comment
! adguard comment

DOMAIN,ads.example.com
DOMAIN-SUFFIX,tracker.example.com,REJECT
DOMAIN-SUFFIX,tracker.example.com
DOMAIN-KEYWORD,adserver
||banner.example.net^$third-party
0.0.0.0 hosts.example.org
plain.example.io
ads.example.com
`

func TestParseFilterRulesMultiFormat(t *testing.T) {
	parsed := parseFilterRules(sampleRules)

	sum := sha256.Sum256([]byte(sampleRules))
	wantSHA := hex.EncodeToString(sum[:])
	if parsed.SHA256 != wantSHA {
		t.Fatalf("sha256 = %q, want %q", parsed.SHA256, wantSHA)
	}
	if parsed.Size != len(sampleRules) {
		t.Fatalf("size = %d, want %d", parsed.Size, len(sampleRules))
	}
	if parsed.Count != len(parsed.Rules) {
		t.Fatalf("count = %d, len(rules) = %d", parsed.Count, len(parsed.Rules))
	}

	// Deduplicated rules: DOMAIN-SUFFIX,tracker.example.com appears twice,
	// ads.example.com appears both as DOMAIN and plain domain (same rule).
	wantRules := []string{
		"DOMAIN,ads.example.com",
		"DOMAIN-SUFFIX,tracker.example.com",
		"DOMAIN-KEYWORD,adserver",
		"||banner.example.net^",
		"DOMAIN,hosts.example.org",
		"DOMAIN,plain.example.io",
	}
	if strings.Join(parsed.Rules, "\n") != strings.Join(wantRules, "\n") {
		t.Fatalf("rules = %v, want %v", parsed.Rules, wantRules)
	}
	wantHosts := []string{
		"ads.example.com",
		"tracker.example.com",
		"banner.example.net",
		"hosts.example.org",
		"plain.example.io",
	}
	if strings.Join(parsed.Hostnames, "\n") != strings.Join(wantHosts, "\n") {
		t.Fatalf("hostnames = %v, want %v", parsed.Hostnames, wantHosts)
	}
}

func TestHandlePreview(t *testing.T) {
	svc := NewService(openTestStore(t))
	body, _ := json.Marshal(map[string]any{"content": sampleRules, "dialect": "surge"})
	req := httptest.NewRequest(http.MethodPost, "/api/jbox/content-filter/preview", strings.NewReader(string(body)))
	rec := httptest.NewRecorder()
	svc.HandlePreview(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK       bool     `json:"ok"`
		Dialect  string   `json:"dialect"`
		Rules    []string `json:"rules"`
		Total    int      `json:"total"`
		SHA256   string   `json:"sha256"`
		Size     int      `json:"size"`
		Hostname int      `json:"hostnameCount"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !out.OK || out.Dialect != "surge" {
		t.Fatalf("unexpected response: %+v", out)
	}
	if out.Total != 6 || len(out.Rules) != 6 {
		t.Fatalf("total=%d rules=%d, want 6", out.Total, len(out.Rules))
	}
	sum := sha256.Sum256([]byte(sampleRules))
	if out.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("sha256 = %q", out.SHA256)
	}
	if out.Size != len(sampleRules) {
		t.Fatalf("size = %d, want %d", out.Size, len(sampleRules))
	}
	if out.Hostname != 5 {
		t.Fatalf("hostnameCount = %d, want 5", out.Hostname)
	}
}

func TestHandleSourceFetchesRemoteAndPersists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(sampleRules))
	}))
	defer srv.Close()

	store := openTestStore(t)
	svc := NewService(store)
	svc.AllowPrivateForTest = true
	item := storage.ContentFilter{
		ID:        "cf-1",
		Name:      "remote",
		Dialect:   "surge",
		SourceURL: srv.URL + "/rules.txt",
		Enabled:   true,
	}
	if err := store.UpsertContentFilter(item); err != nil {
		t.Fatalf("UpsertContentFilter: %v", err)
	}

	req := httptest.NewRequest(http.MethodPut, "/api/jbox/content-filter/cf-1/source", strings.NewReader(`{}`))
	req.SetPathValue("id", "cf-1")
	rec := httptest.NewRecorder()
	svc.HandleSource(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		ID      string   `json:"id"`
		Content string   `json:"content"`
		SHA256  string   `json:"sha256"`
		Size    int      `json:"size"`
		Total   int      `json:"total"`
		Hosts   []string `json:"hostnames"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.ID != "cf-1" || out.Content != sampleRules {
		t.Fatalf("unexpected response: %+v", out)
	}
	sum := sha256.Sum256([]byte(sampleRules))
	if out.SHA256 != hex.EncodeToString(sum[:]) || out.Size != len(sampleRules) || out.Total != 6 {
		t.Fatalf("meta mismatch: sha=%q size=%d total=%d", out.SHA256, out.Size, out.Total)
	}
	if len(out.Hosts) != 5 {
		t.Fatalf("hostnames = %v", out.Hosts)
	}

	// Content and metadata must be persisted.
	items, err := store.ListContentFilters()
	if err != nil {
		t.Fatalf("ListContentFilters: %v", err)
	}
	if len(items) != 1 || items[0].Content != sampleRules {
		t.Fatalf("persisted items = %+v", items)
	}
	rawMeta, ok, err := store.GetKV(metaKey("cf-1"))
	if err != nil || !ok {
		t.Fatalf("meta not persisted: ok=%v err=%v", ok, err)
	}
	var meta struct {
		SHA256 string `json:"sha256"`
		Size   int    `json:"size"`
		Count  int    `json:"count"`
	}
	if err := json.Unmarshal([]byte(rawMeta), &meta); err != nil {
		t.Fatalf("decode meta: %v", err)
	}
	if meta.SHA256 != out.SHA256 || meta.Size != len(sampleRules) || meta.Count != 6 {
		t.Fatalf("persisted meta = %+v", meta)
	}
}

func TestHandleSourceRejectsPrivateURLByDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("DOMAIN,should-not-fetch.example.com\n"))
	}))
	defer srv.Close()

	store := openTestStore(t)
	svc := NewService(store) // AllowPrivateForTest stays false
	item := storage.ContentFilter{ID: "cf-2", Name: "remote", Dialect: "surge", SourceURL: srv.URL}
	if err := store.UpsertContentFilter(item); err != nil {
		t.Fatalf("UpsertContentFilter: %v", err)
	}

	req := httptest.NewRequest(http.MethodPut, "/api/jbox/content-filter/cf-2/source", strings.NewReader(`{}`))
	req.SetPathValue("id", "cf-2")
	rec := httptest.NewRecorder()
	svc.HandleSource(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("expected failure for loopback source URL, got 200: %s", rec.Body.String())
	}
	items, _ := store.ListContentFilters()
	if len(items) != 1 || items[0].Content != "" {
		t.Fatalf("content should remain unchanged, got %q", items[0].Content)
	}
}

func TestHandleRestoreDefaults(t *testing.T) {
	store := openTestStore(t)
	svc := NewService(store)
	if err := store.UpsertContentFilter(storage.ContentFilter{
		ID: "custom", Name: "custom", Dialect: "clash", Content: "DOMAIN,example.com",
	}); err != nil {
		t.Fatalf("seed custom: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/jbox/content-filter/restore-defaults", nil)
	rec := httptest.NewRecorder()
	svc.HandleRestoreDefaults(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK       bool  `json:"ok"`
		Restored int   `json:"restored"`
		Items    []any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !out.OK || out.Restored != len(defaultContentFilters()) || len(out.Items) != out.Restored {
		t.Fatalf("unexpected response: %+v", out)
	}

	items, err := store.ListContentFilters()
	if err != nil {
		t.Fatalf("ListContentFilters: %v", err)
	}
	if len(items) != out.Restored {
		t.Fatalf("stored items = %d, want %d", len(items), out.Restored)
	}
	for _, it := range items {
		if it.ID == "custom" {
			t.Fatal("custom filter should have been replaced by defaults")
		}
		parsed := parseFilterRules(it.Content)
		if parsed.Count == 0 {
			t.Fatalf("default filter %s parsed 0 rules", it.ID)
		}
		if _, ok, _ := store.GetKV(metaKey(it.ID)); !ok {
			t.Fatalf("meta for %s not persisted", it.ID)
		}
	}
}
