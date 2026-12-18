package probe

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jbox/internal/storage"
)

// withUnlockEndpoints overrides the platform endpoint map for one test.
func withUnlockEndpoints(t *testing.T, m map[string]string) {
	t.Helper()
	orig := unlockProbeEndpoints
	unlockProbeEndpoints = m
	t.Cleanup(func() { unlockProbeEndpoints = orig })
}

func withUnlockBackoff(t *testing.T, d time.Duration) {
	t.Helper()
	orig := unlockRateLimitBackoff
	unlockRateLimitBackoff = d
	t.Cleanup(func() { unlockRateLimitBackoff = orig })
}

// newUnlockTestServer serves per-path status codes.
func newUnlockTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func TestUnlockPlatformListCoversStandardSet(t *testing.T) {
	want := []string{"netflix", "disney", "chatgpt", "claude", "gemini", "copilot", "grok", "tiktok"}
	if len(UnlockPlatforms) != len(want) {
		t.Fatalf("UnlockPlatforms = %v, want %v", UnlockPlatforms, want)
	}
	for i, p := range want {
		if UnlockPlatforms[i] != p {
			t.Fatalf("UnlockPlatforms[%d] = %q, want %q", i, UnlockPlatforms[i], p)
		}
		if unlockProbeEndpoints[p] == "" {
			t.Fatalf("platform %q has no probe endpoint", p)
		}
	}
}

func TestCheckPlatformUnlockClassifiesStatuses(t *testing.T) {
	srv := newUnlockTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("CF-IPCountry", "US")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("streaming available"))
		case "/forbidden":
			w.WriteHeader(http.StatusForbidden)
		case "/notfound":
			w.WriteHeader(http.StatusNotFound)
		case "/ratelimit":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/redirect":
			w.Header().Set("Location", "https://www.netflix.com/jp/title/1")
			w.WriteHeader(http.StatusFound)
		case "/trace":
			_, _ = w.Write([]byte("ip=1.2.3.4\nloc=JP\nwarp=off\n"))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})

	withUnlockEndpoints(t, map[string]string{
		"netflix":  srv.URL + "/ok",
		"disney":   srv.URL + "/forbidden",
		"chatgpt":  srv.URL + "/notfound",
		"claude":   srv.URL + "/ratelimit",
		"gemini":   srv.URL + "/trace",
		"copilot":  srv.URL + "/redirect",
		"grok":     srv.URL + "/boom",
		"tiktok":   srv.URL + "/ok",
		"unknownp": srv.URL + "/ok",
	})

	client := newProbeClient(unlockRequestTimeout)
	ctx := context.Background()

	cases := []struct {
		platform string
		status   string
		region   string
		limited  bool
	}{
		{"netflix", UnlockStatusUnlocked, "US", false},
		{"disney", UnlockStatusBlocked, "", false},
		{"chatgpt", UnlockStatusRestricted, "", false},
		{"claude", UnlockStatusFailed, "", true},
		{"gemini", UnlockStatusUnlocked, "JP", false},
		{"copilot", UnlockStatusRestricted, "JP", false},
		{"grok", UnlockStatusFailed, "", false},
	}
	for _, tc := range cases {
		res := checkPlatformUnlock(ctx, client, tc.platform)
		if res.Status != tc.status {
			t.Errorf("%s: status = %q, want %q (detail=%q)", tc.platform, res.Status, tc.status, res.Detail)
		}
		if tc.region != "" && res.Region != tc.region {
			t.Errorf("%s: region = %q, want %q", tc.platform, res.Region, tc.region)
		}
		if res.rateLimited != tc.limited {
			t.Errorf("%s: rateLimited = %v, want %v", tc.platform, res.rateLimited, tc.limited)
		}
		if res.CheckedAt == "" {
			t.Errorf("%s: missing checkedAt", tc.platform)
		}
	}

	// A platform with no configured endpoint must be reported untested, not failed.
	if res := checkPlatformUnlock(ctx, client, "nosuchplatform"); res.Status != UnlockStatusUntested {
		t.Errorf("unknown platform status = %q, want %q", res.Status, UnlockStatusUntested)
	}
}

func TestUnlockLedgerPersistsAcrossReopen(t *testing.T) {
	store := newTestStore(t)
	ledger := NewUnlockLedger(store)

	rec := NodeUnlockRecord{
		NodeID:  "node-1",
		NodeTag: "美国-01",
		Results: []UnlockResult{
			{Platform: "netflix", Status: UnlockStatusUnlocked, Region: "US", CheckedAt: "2026-01-01T00:00:00Z"},
			{Platform: "disney", Status: UnlockStatusBlocked, CheckedAt: "2026-01-01T00:00:00Z"},
		},
	}
	if err := ledger.Put(rec); err != nil {
		t.Fatalf("put: %v", err)
	}
	if got := ledger.Count(); got != 1 {
		t.Fatalf("count = %d, want 1", got)
	}
	got, ok := ledger.Get("node-1")
	if !ok || len(got.Results) != 2 || got.Results[0].Status != UnlockStatusUnlocked {
		t.Fatalf("get after put = %+v ok=%v", got, ok)
	}
	if byTag, ok := ledger.FindByTag("美国-01"); !ok || byTag.NodeID != "node-1" {
		t.Fatalf("FindByTag failed: %+v ok=%v", byTag, ok)
	}

	// Reopen from the same store: state must be restored from KV.
	reopened := NewUnlockLedger(store)
	restored, ok := reopened.Get("node-1")
	if !ok {
		t.Fatalf("record not restored from KV")
	}
	if len(restored.Results) != 2 || restored.Results[1].Status != UnlockStatusBlocked {
		t.Fatalf("restored record mismatch: %+v", restored)
	}
	if restored.NodeTag != "美国-01" {
		t.Fatalf("restored nodeTag = %q", restored.NodeTag)
	}
}

func TestUnlockLedgerBackoffPersistsAndExpires(t *testing.T) {
	store := newTestStore(t)
	ledger := NewUnlockLedger(store)

	until := time.Now().Add(10 * time.Minute)
	if err := ledger.SetBackoff("netflix", until); err != nil {
		t.Fatalf("set backoff: %v", err)
	}
	if active := ledger.ActiveBackoffPlatforms(); len(active) != 1 || active[0] != "netflix" {
		t.Fatalf("active backoff platforms = %v", active)
	}

	reopened := NewUnlockLedger(store)
	if got := reopened.BackoffUntil("netflix"); !got.After(time.Now()) {
		t.Fatalf("backoff not restored: %v", got)
	}

	// An expired backoff must not be reported as active.
	if err := reopened.SetBackoff("disney", time.Now().Add(-time.Minute)); err != nil {
		t.Fatalf("set expired backoff: %v", err)
	}
	for _, p := range reopened.ActiveBackoffPlatforms() {
		if p == "disney" {
			t.Fatalf("expired backoff must not be active")
		}
	}
}

func TestUnlock429ArmsBackoffAndSkipsNextProbe(t *testing.T) {
	store := newTestStore(t)
	withUnlockBackoff(t, 10*time.Minute)

	var hits int32
	srv := newUnlockTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusTooManyRequests)
	})
	withUnlockEndpoints(t, map[string]string{"netflix": srv.URL + "/limited"})

	m := NewManager(store, nil)
	client := newProbeClient(unlockRequestTimeout)

	first := m.checkPlatformsWithBackoff(context.Background(), client, []string{"netflix"})
	if len(first) != 1 || first[0].Status != UnlockStatusFailed || !first[0].rateLimited {
		t.Fatalf("first probe should be a rate-limited failure: %+v", first)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("expected 1 upstream hit, got %d", got)
	}

	// The backoff must now be armed in the ledger.
	ledger := m.unlockLedger()
	if until := ledger.BackoffUntil("netflix"); !until.After(time.Now()) {
		t.Fatalf("backoff not armed: %v", until)
	}
	active := ledger.ActiveBackoffPlatforms()
	if len(active) != 1 || active[0] != "netflix" {
		t.Fatalf("active backoff platforms = %v, want [netflix]", active)
	}

	// Second pass must skip the platform entirely (no new upstream request).
	second := m.checkPlatformsWithBackoff(context.Background(), client, []string{"netflix"})
	if len(second) != 1 || second[0].Status != UnlockStatusUntested {
		t.Fatalf("second probe should be untested while backed off: %+v", second)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("backoff did not prevent upstream hit: hits=%d", got)
	}
}

func TestUnlockScheduleStatusGetAndUpdate(t *testing.T) {
	store := newTestStore(t)
	m := NewManager(store, nil)

	// Defaults.
	rec := httptest.NewRecorder()
	m.HandleUnlockScheduleStatus(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/unlock-schedule/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d", rec.Code)
	}
	body := decodeJSONMap(t, rec.Body.Bytes())
	if enabled, _ := body["enabled"].(bool); enabled {
		t.Fatalf("default enabled = %v, want false", body["enabled"])
	}
	if iv, _ := body["intervalMinutes"].(float64); int(iv) != unlockDefaultIntervalMinutes {
		t.Fatalf("default intervalMinutes = %v, want %d", body["intervalMinutes"], unlockDefaultIntervalMinutes)
	}
	if _, ok := body["backoffPlatforms"]; !ok {
		t.Fatalf("status must include backoffPlatforms")
	}
	for _, k := range []string{"running", "lastRunAt", "nextRunAt", "checkedNodes"} {
		if _, ok := body[k]; !ok {
			t.Fatalf("status missing key %q", k)
		}
	}

	// Update: disable + set a short interval (clamped to the 15m minimum).
	req := httptest.NewRequest(http.MethodPut, "/api/jbox/unlock-schedule/status",
		strings.NewReader(`{"enabled":false,"intervalMinutes":3,"concurrency":2}`))
	rec = httptest.NewRecorder()
	m.HandleUnlockScheduleStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d body=%s", rec.Code, rec.Body.String())
	}
	body = decodeJSONMap(t, rec.Body.Bytes())
	if enabled, _ := body["enabled"].(bool); enabled {
		t.Fatalf("enabled should be false after PUT")
	}
	if iv, _ := body["intervalMinutes"].(float64); int(iv) != unlockMinIntervalMinutes {
		t.Fatalf("intervalMinutes = %v, want clamp to %d", body["intervalMinutes"], unlockMinIntervalMinutes)
	}

	// Persisted across a fresh Manager on the same store.
	m2 := NewManager(store, nil)
	cfg := m2.getUnlockScheduleConfig()
	if cfg.Enabled {
		t.Fatalf("persisted enabled = true, want false")
	}
	if cfg.IntervalMinutes != unlockMinIntervalMinutes {
		t.Fatalf("persisted intervalMinutes = %d, want %d", cfg.IntervalMinutes, unlockMinIntervalMinutes)
	}
}

func TestUnlockScheduleRunSyncPersistsRecords(t *testing.T) {
	store := newTestStore(t)
	seedUnlockTestNodes(t, store)

	srv := newUnlockTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("CF-IPCountry", "US")
		w.WriteHeader(http.StatusOK)
	})
	withUnlockEndpoints(t, map[string]string{
		"netflix": srv.URL + "/ok",
		"disney":  srv.URL + "/ok",
		"chatgpt": srv.URL + "/ok",
		"claude":  srv.URL + "/ok",
		"gemini":  srv.URL + "/ok",
		"copilot": srv.URL + "/ok",
		"grok":    srv.URL + "/ok",
		"tiktok":  srv.URL + "/ok",
	})

	m := NewManager(store, nil)
	m.unlockNodeProbeFn = func(ctx context.Context, workerID int, node storage.Node, platforms []string) []UnlockResult {
		client := newProbeClient(unlockRequestTimeout)
		return m.checkPlatformsWithBackoff(ctx, client, platforms)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/jbox/unlock-schedule/run",
		strings.NewReader(`{"sync":true,"platforms":["netflix","disney"]}`))
	m.HandleUnlockScheduleRun(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("run status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeJSONMap(t, rec.Body.Bytes())
	if okv, _ := body["ok"].(bool); !okv {
		t.Fatalf("run ok = false: %v", body)
	}
	if checked, _ := body["checkedNodes"].(float64); int(checked) != 2 {
		t.Fatalf("checkedNodes = %v, want 2", body["checkedNodes"])
	}

	ledger := m.unlockLedger()
	if ledger.Count() != 2 {
		t.Fatalf("ledger count = %d, want 2", ledger.Count())
	}
	got, ok := ledger.FindByTag("美国-01")
	if !ok || len(got.Results) != 2 {
		t.Fatalf("ledger record missing: %+v ok=%v", got, ok)
	}
	for _, r := range got.Results {
		if r.Status != UnlockStatusUnlocked {
			t.Fatalf("platform %s status = %q, want unlocked", r.Platform, r.Status)
		}
		if r.Region != "US" {
			t.Fatalf("platform %s region = %q, want US", r.Platform, r.Region)
		}
	}

	// The status endpoint must now report the run.
	rec = httptest.NewRecorder()
	m.HandleUnlockScheduleStatus(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/unlock-schedule/status", nil))
	body = decodeJSONMap(t, rec.Body.Bytes())
	if running, _ := body["running"].(bool); running {
		t.Fatalf("running should be false after sync run")
	}
	if checked, _ := body["checkedNodes"].(float64); int(checked) != 2 {
		t.Fatalf("status checkedNodes = %v, want 2", body["checkedNodes"])
	}
	if last, _ := body["lastRunAt"].(string); last == "" {
		t.Fatalf("status lastRunAt empty after run")
	}
}

func TestUnlockScheduleRunRejectsConcurrentTrigger(t *testing.T) {
	store := newTestStore(t)
	seedUnlockTestNodes(t, store)
	withUnlockEndpoints(t, map[string]string{
		"netflix": "http://127.0.0.1:1/blocked",
	})

	m := NewManager(store, nil)
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	m.unlockNodeProbeFn = func(ctx context.Context, workerID int, node storage.Node, platforms []string) []UnlockResult {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return []UnlockResult{{Platform: "netflix", Status: UnlockStatusUnlocked}}
	}

	// Hold the scheduler's re-entrancy flag while a run is in flight.
	sched := m.unlockScheduler()
	if !sched.tryBegin() {
		t.Fatalf("tryBegin should succeed on a fresh scheduler")
	}
	rec := httptest.NewRecorder()
	m.HandleUnlockScheduleRun(rec, httptest.NewRequest(http.MethodPost, "/api/jbox/unlock-schedule/run", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("concurrent run status = %d, want 409 (body=%s)", rec.Code, rec.Body.String())
	}
	body := decodeJSONMap(t, rec.Body.Bytes())
	if okv, _ := body["ok"].(bool); okv {
		t.Fatalf("conflicting run must report ok=false")
	}
	close(release)
	sched.finish(0, time.Minute, nil)
}

func TestUnlockScheduleRunAsyncAndStatus(t *testing.T) {
	store := newTestStore(t)
	seedUnlockTestNodes(t, store)

	m := NewManager(store, nil)
	done := make(chan struct{})
	var once sync.Once
	m.unlockNodeProbeFn = func(ctx context.Context, workerID int, node storage.Node, platforms []string) []UnlockResult {
		once.Do(func() { close(done) })
		return []UnlockResult{{Platform: "netflix", Status: UnlockStatusUnlocked, CheckedAt: time.Now().UTC().Format(time.RFC3339)}}
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/jbox/unlock-schedule/run", strings.NewReader(`{"platforms":["netflix"]}`))
	m.HandleUnlockScheduleRun(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("async run status = %d, want 202 (body=%s)", rec.Code, rec.Body.String())
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("async run never started probing")
	}
	// Wait for the scheduler to mark the run finished.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sched := m.unlockScheduler()
		sched.mu.Lock()
		running := sched.running
		sched.mu.Unlock()
		if !running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	sched := m.unlockScheduler()
	sched.mu.Lock()
	running := sched.running
	sched.mu.Unlock()
	if running {
		t.Fatalf("async run did not finish")
	}
	if m.unlockLedger().Count() != 2 {
		t.Fatalf("ledger count = %d, want 2 after async run", m.unlockLedger().Count())
	}
}

func TestStartUnlockSchedulerExitsOnContextCancel(t *testing.T) {
	store := newTestStore(t)
	m := NewManager(store, nil)

	origTick := unlockSchedulerTick
	unlockSchedulerTick = 10 * time.Millisecond
	t.Cleanup(func() { unlockSchedulerTick = origTick })

	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		m.StartUnlockScheduler(ctx)
		close(finished)
	}()

	// Let the ticker fire a few times (no nodes → no-op), then cancel.
	time.Sleep(80 * time.Millisecond)
	cancel()

	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatalf("StartUnlockScheduler did not exit after ctx cancel")
	}
}

func TestHandleNodeInfoUnlockGetAndPost(t *testing.T) {
	store := newTestStore(t)
	seedUnlockTestNodes(t, store)

	srv := newUnlockTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/blocked" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	withUnlockEndpoints(t, map[string]string{
		"netflix": srv.URL + "/ok",
		"disney":  srv.URL + "/blocked",
	})

	m := NewManager(store, nil)
	m.unlockNodeProbeFn = func(ctx context.Context, workerID int, node storage.Node, platforms []string) []UnlockResult {
		client := newProbeClient(unlockRequestTimeout)
		return m.checkPlatformsWithBackoff(ctx, client, platforms)
	}

	// GET before any check: every platform must be reported untested.
	rec := httptest.NewRecorder()
	m.HandleNodeInfo(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/node-info/%E7%BE%8E%E5%9B%BD-01/unlock", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET unlock status = %d", rec.Code)
	}
	body := decodeJSONMap(t, rec.Body.Bytes())
	if checked, _ := body["checked"].(bool); checked {
		t.Fatalf("unchecked node must report checked=false")
	}
	items, _ := body["results"].([]any)
	if len(items) != len(UnlockPlatforms) {
		t.Fatalf("untested results = %d, want %d", len(items), len(UnlockPlatforms))
	}

	// POST triggers a real check and persists it.
	rec = httptest.NewRecorder()
	m.HandleNodeInfo(rec, httptest.NewRequest(http.MethodPost, "/api/jbox/node-info/%E7%BE%8E%E5%9B%BD-01/unlock",
		strings.NewReader(`{"platforms":["netflix","disney"]}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST unlock status = %d body=%s", rec.Code, rec.Body.String())
	}
	body = decodeJSONMap(t, rec.Body.Bytes())
	items, _ = body["results"].([]any)
	if len(items) != 2 {
		t.Fatalf("POST results = %d, want 2", len(items))
	}
	statusByPlatform := map[string]string{}
	for _, it := range items {
		row, _ := it.(map[string]any)
		statusByPlatform[row["platform"].(string)] = row["status"].(string)
	}
	if statusByPlatform["netflix"] != UnlockStatusUnlocked {
		t.Fatalf("netflix status = %q, want unlocked", statusByPlatform["netflix"])
	}
	if statusByPlatform["disney"] != UnlockStatusBlocked {
		t.Fatalf("disney status = %q, want blocked", statusByPlatform["disney"])
	}

	// A following GET must return the persisted record.
	rec = httptest.NewRecorder()
	m.HandleNodeInfo(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/node-info/%E7%BE%8E%E5%9B%BD-01/unlock", nil))
	body = decodeJSONMap(t, rec.Body.Bytes())
	if checked, _ := body["checked"].(bool); !checked {
		t.Fatalf("checked node must report checked=true")
	}
	if got, _ := body["nodeTag"].(string); got != "美国-01" {
		t.Fatalf("nodeTag = %q, want 美国-01", got)
	}
}

func TestHandleNodeInfoSharingUsesRealGeoAndNeverFabricates(t *testing.T) {
	store := newTestStore(t)
	resetGeoCache()
	resetSharingRiskCache()
	t.Cleanup(func() {
		resetGeoCache()
		resetSharingRiskCache()
	})
	origURL := geoLookupBaseURL
	t.Cleanup(func() { geoLookupBaseURL = origURL })
	origRisk := ipRiskLookupBaseURL
	t.Cleanup(func() { ipRiskLookupBaseURL = origRisk })
	ipRiskLookupBaseURL = ""

	m := NewManager(store, nil)

	// 1. Upstream failure → status unknown, never clean/15/IDC.
	failSrv := newUnlockTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"fail","message":"private range"}`))
	})
	geoLookupBaseURL = failSrv.URL + "/"
	rec := httptest.NewRecorder()
	m.HandleNodeInfo(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/node-info/sharing/203.0.113.9", nil))
	body := decodeJSONMap(t, rec.Body.Bytes())
	if status, _ := body["status"].(string); status != "unknown" {
		t.Fatalf("failed lookup status = %q, want unknown", status)
	}
	if errMsg, _ := body["error"].(string); errMsg == "" {
		t.Fatalf("failed lookup must carry an error")
	}
	risk, _ := body["risk"].(map[string]any)
	if tier, _ := risk["tier"].(string); tier != "unknown" {
		t.Fatalf("failed lookup risk tier = %q, want unknown", tier)
	}
	if pct, present := risk["percent"]; present && pct != nil {
		t.Fatalf("failed lookup must not invent a risk percent, got %v", pct)
	}

	// 2. Datacenter IP → IDC + non-clean tier derived from the real flags.
	resetGeoCache()
	resetSharingRiskCache()
	okSrv := newUnlockTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"status":"success","countryCode":"US","regionName":"Virginia","city":"Ashburn",
			"as":"AS16509 Amazon.com, Inc.","isp":"Amazon.com, Inc.",
			"proxy":true,"hosting":true,"mobile":false
		}`))
	})
	geoLookupBaseURL = okSrv.URL + "/"
	rec = httptest.NewRecorder()
	m.HandleNodeInfo(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/node-info/sharing/52.1.2.3", nil))
	body = decodeJSONMap(t, rec.Body.Bytes())
	if status, _ := body["status"].(string); status != "ok" {
		t.Fatalf("successful lookup status = %q, want ok", status)
	}
	risk, _ = body["risk"].(map[string]any)
	if pct, _ := risk["percent"].(float64); pct < 50 {
		t.Fatalf("proxy+hosting IP risk percent = %v, want >= 50", risk["percent"])
	}
	types, _ := body["ipTypes"].([]any)
	joined := ""
	for _, tp := range types {
		joined += tp.(string) + ","
	}
	if !strings.Contains(joined, "IDC") || !strings.Contains(joined, "PROXY") {
		t.Fatalf("ipTypes = %q, want IDC and PROXY", joined)
	}
}

func TestAssessIPSharingCachesForOneHour(t *testing.T) {
	resetGeoCache()
	resetSharingRiskCache()
	t.Cleanup(func() {
		resetGeoCache()
		resetSharingRiskCache()
	})
	origURL := geoLookupBaseURL
	t.Cleanup(func() { geoLookupBaseURL = origURL })
	origRisk := ipRiskLookupBaseURL
	t.Cleanup(func() { ipRiskLookupBaseURL = origRisk })
	ipRiskLookupBaseURL = ""

	var hits int32
	srv := newUnlockTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(`{"status":"success","countryCode":"JP","as":"AS2516 KDDI","isp":"KDDI","proxy":false,"hosting":false,"mobile":true}`))
	})
	geoLookupBaseURL = srv.URL + "/"

	first := assessIPSharing("203.0.113.55")
	second := assessIPSharing("203.0.113.55")
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("expected cached second lookup, hits=%d", hits)
	}
	if first["status"] != "ok" || second["status"] != "ok" {
		t.Fatalf("unexpected status: %v / %v", first["status"], second["status"])
	}
}

func TestHandleLatencyQueueReportsRealGate(t *testing.T) {
	store := newTestStore(t)
	m := NewManager(store, nil)

	rec := httptest.NewRecorder()
	m.HandleLatencyQueue(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/nodes/latency/queue", nil))
	body := decodeJSONMap(t, rec.Body.Bytes())
	if max, _ := body["maxConcurrency"].(float64); int(max) != 24 {
		t.Fatalf("maxConcurrency = %v, want 24", body["maxConcurrency"])
	}
	if active, _ := body["active"].(float64); active != 0 {
		t.Fatalf("active = %v, want 0", active)
	}
	if running, _ := body["running"].(bool); running {
		t.Fatalf("running = true with no active probes")
	}

	// Hold a slot and verify the counters move.
	gate := m.latencyGate()
	release := gate.acquire()
	rec = httptest.NewRecorder()
	m.HandleLatencyQueue(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/nodes/latency/queue", nil))
	body = decodeJSONMap(t, rec.Body.Bytes())
	if active, _ := body["active"].(float64); int(active) != 1 {
		t.Fatalf("active = %v, want 1 while a slot is held", body["active"])
	}
	if running, _ := body["running"].(bool); !running {
		t.Fatalf("running = false while a slot is held")
	}
	release()
	rec = httptest.NewRecorder()
	m.HandleLatencyQueue(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/nodes/latency/queue", nil))
	body = decodeJSONMap(t, rec.Body.Bytes())
	if active, _ := body["active"].(float64); active != 0 {
		t.Fatalf("active = %v after release, want 0", body["active"])
	}
}

func TestHandleRouteTestMatchesProfileRules(t *testing.T) {
	store := newTestStore(t)
	// Profile with a custom direct rule, a policy with explicit domain rules and
	// a fallback target.
	profileJSON := `{
		"routing": {
			"rules": {"bypassLan": true, "bypassCn": false, "final": "proxy"},
			"fallbackName": "兜底-自动",
			"policies": [
				{"id":"ai","name":"AI","enabled":true,"outbound":"所有-自动","rulesets":["geosite-category-ai-!cn"],"domain":["api.openai.com"],"domain_suffix":["anthropic.com"]},
				{"id":"cn","name":"国内","enabled":true,"outbound":"直连","rulesets":["geosite-cn"],"domain_suffix":["qq.com"]}
			],
			"custom": [
				{"type":"domainSuffix","value":"internal.example.com","outbound":"直连"}
			]
		}
	}`
	if err := store.SetKV("__internal_profile_json", profileJSON); err != nil {
		t.Fatalf("set profile kv: %v", err)
	}

	m := NewManager(store, nil)
	cases := []struct {
		domain     string
		wantOut    string
		wantAction string
		wantRule   string
	}{
		{"internal.example.com", "DIRECT", "direct", "DOMAIN-SUFFIX,internal.example.com,DIRECT"},
		{"api.openai.com", "AI", "proxy", "DOMAIN-SUFFIX,openai.com,AI"},
		{"console.anthropic.com", "AI", "proxy", "DOMAIN-SUFFIX,anthropic.com,AI"},
		{"random.example.org", "兜底-自动", "proxy", "MATCH,兜底-自动"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/jbox/route-test",
			strings.NewReader(`{"domain":"`+tc.domain+`"}`))
		m.HandleRouteTest(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", tc.domain, rec.Code)
		}
		body := decodeJSONMap(t, rec.Body.Bytes())
		rule, _ := body["matchedRule"].(string)
		out, _ := body["outbound"].(string)
		action, _ := body["action"].(string)
		if rule != tc.wantRule {
			t.Errorf("%s: matchedRule = %q, want %q", tc.domain, rule, tc.wantRule)
		}
		if out != tc.wantOut {
			t.Errorf("%s: outbound = %q, want %q", tc.domain, out, tc.wantOut)
		}
		if action != tc.wantAction {
			t.Errorf("%s: action = %q, want %q", tc.domain, action, tc.wantAction)
		}
		if tested, _ := body["testedAt"].(string); tested == "" {
			t.Errorf("%s: missing testedAt", tc.domain)
		}
	}

	// A domain covered by no policy ruleset must fall through to MATCH.
	rec := httptest.NewRecorder()
	m.HandleRouteTest(rec, httptest.NewRequest(http.MethodPost, "/api/jbox/route-test",
		strings.NewReader(`{"domain":"www.netflix.com"}`)))
	body := decodeJSONMap(t, rec.Body.Bytes())
	if rule, _ := body["matchedRule"].(string); rule != "MATCH,兜底-自动" {
		t.Fatalf("netflix.com matchedRule = %q, want MATCH fallback", rule)
	}

	// URL input is normalised to a hostname.
	rec = httptest.NewRecorder()
	m.HandleRouteTest(rec, httptest.NewRequest(http.MethodPost, "/api/jbox/route-test",
		strings.NewReader(`{"target":"https://api.openai.com/v1/chat/completions"}`)))
	body = decodeJSONMap(t, rec.Body.Bytes())
	if d, _ := body["domain"].(string); d != "api.openai.com" {
		t.Fatalf("normalised domain = %q, want api.openai.com", d)
	}

	// Missing input must not claim success.
	rec = httptest.NewRecorder()
	m.HandleRouteTest(rec, httptest.NewRequest(http.MethodPost, "/api/jbox/route-test", strings.NewReader(`{}`)))
	body = decodeJSONMap(t, rec.Body.Bytes())
	if okv, _ := body["ok"].(bool); okv {
		t.Fatalf("empty route test must report ok=false")
	}

	// Capability probe.
	rec = httptest.NewRecorder()
	m.HandleRouteTest(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/terminal-test/capability", nil))
	body = decodeJSONMap(t, rec.Body.Bytes())
	if sup, _ := body["supported"].(bool); !sup {
		t.Fatalf("capability supported = false")
	}
}

func TestHandleRouteTestLANGateAndItems(t *testing.T) {
	store := newTestStore(t)
	// A locally cached ruleset must be expanded into real domain-suffix rules.
	if err := store.UpsertRuleset(storage.Ruleset{
		ID:       "rs-cn-local",
		Name:     "geosite-cn",
		Format:   "text",
		Behavior: "domain",
		Content:  "# comment\nqq.com\n+.weibo.com\nDOMAIN-SUFFIX,baidu.com,DIRECT\n",
	}); err != nil {
		t.Fatalf("seed ruleset: %v", err)
	}
	if err := store.SetKV("__internal_profile_json", `{
		"routing": {
			"rules": {"bypassLan": true, "bypassCn": false, "final": "proxy"},
			"policies": [{"id":"cn","name":"国内","enabled":true,"outbound":"直连","rulesets":["geosite-cn"]}],
			"custom": []
		}
	}`); err != nil {
		t.Fatalf("set profile kv: %v", err)
	}
	m := NewManager(store, nil)

	// LAN CIDR bypass must match before any policy.
	rec := httptest.NewRecorder()
	m.HandleRouteTest(rec, httptest.NewRequest(http.MethodPost, "/api/jbox/route-test",
		strings.NewReader(`{"domain":"192.168.1.10"}`)))
	body := decodeJSONMap(t, rec.Body.Bytes())
	if action, _ := body["action"].(string); action != "direct" {
		t.Fatalf("LAN IP action = %q, want direct", action)
	}

	// Multiple items in one request: qq.com comes from the cached ruleset.
	rec = httptest.NewRecorder()
	m.HandleRouteTest(rec, httptest.NewRequest(http.MethodPost, "/api/jbox/route-test",
		strings.NewReader(`{"items":[{"domain":"qq.com"},{"domain":"www.weibo.com"},{"domain":"github.com"}]}`)))
	body = decodeJSONMap(t, rec.Body.Bytes())
	results, _ := body["results"].([]any)
	if len(results) != 3 {
		t.Fatalf("results = %d, want 3", len(results))
	}
	first, _ := results[0].(map[string]any)
	if action, _ := first["action"].(string); action != "direct" {
		t.Fatalf("qq.com action = %q, want direct (ruleset expansion)", action)
	}
	if rule, _ := first["matchedRule"].(string); rule != "DOMAIN-SUFFIX,qq.com,国内" {
		t.Fatalf("qq.com matchedRule = %q, want DOMAIN-SUFFIX,qq.com,国内", rule)
	}
	second, _ := results[1].(map[string]any)
	if action, _ := second["action"].(string); action != "direct" {
		t.Fatalf("weibo.com action = %q, want direct (+.weibo.com entry)", action)
	}
	third, _ := results[2].(map[string]any)
	if rule, _ := third["matchedRule"].(string); rule != "MATCH,兜底-自动" {
		t.Fatalf("github.com matchedRule = %q, want MATCH fallback", rule)
	}
}

func TestHandleBusinessPreferenceStatusAggregatesRealData(t *testing.T) {
	store := newTestStore(t)
	seedUnlockTestNodes(t, store)
	// Mark the first node as having latency + AI pass.
	nodes, err := store.ListNodes(true)
	if err != nil || len(nodes) == 0 {
		t.Fatalf("list nodes: %v", err)
	}
	_ = store.UpdateNodeMetrics(nodes[0].Tag, 120, computeScore(120))

	m := NewManager(store, nil)
	m.aiFilter.mu.Lock()
	m.aiFilter.results = []AINodeResult{
		{Tag: nodes[0].Tag, Gemini: true, Antigravity: true, LatencyMs: 120},
	}
	m.aiFilter.mu.Unlock()

	ledger := m.unlockLedger()
	if err := ledger.Put(NodeUnlockRecord{
		NodeID:  nodes[0].ID,
		NodeTag: nodes[0].Tag,
		Results: []UnlockResult{
			{Platform: "chatgpt", Status: UnlockStatusUnlocked},
			{Platform: "claude", Status: UnlockStatusUnlocked},
			{Platform: "gemini", Status: UnlockStatusUnlocked},
			{Platform: "netflix", Status: UnlockStatusUnlocked},
			{Platform: "disney", Status: UnlockStatusBlocked},
		},
	}); err != nil {
		t.Fatalf("ledger put: %v", err)
	}

	rec := httptest.NewRecorder()
	m.HandleBusinessPreferenceStatus(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/business-preference/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := decodeJSONMap(t, rec.Body.Bytes())
	groups, _ := body["groups"].([]any)
	if len(groups) == 0 {
		t.Fatalf("groups must not be empty")
	}
	byID := map[string]map[string]any{}
	for _, g := range groups {
		gm, _ := g.(map[string]any)
		id, _ := gm["id"].(string)
		byID[id] = gm
	}
	ai := byID["ai"]
	if ai == nil {
		t.Fatalf("missing ai preference group: %v", byID)
	}
	if avail, _ := ai["available"].(float64); int(avail) != 1 {
		t.Fatalf("ai available = %v, want 1", ai["available"])
	}
	if recTag, _ := ai["recommended"].(string); recTag != nodes[0].Tag {
		t.Fatalf("ai recommended = %q, want %q", recTag, nodes[0].Tag)
	}
	// Streaming requires netflix+disney+tiktok: disney is blocked, so 0 available.
	if stream := byID["streaming"]; stream != nil {
		if avail, _ := stream["available"].(float64); int(avail) != 0 {
			t.Fatalf("streaming available = %v, want 0 (disney blocked)", stream["available"])
		}
	}
}

func TestUnlockScheduleRunWithNoNodes(t *testing.T) {
	store := newTestStore(t)
	m := NewManager(store, nil)
	rec := httptest.NewRecorder()
	m.HandleUnlockScheduleRun(rec, httptest.NewRequest(http.MethodPost, "/api/jbox/unlock-schedule/run",
		strings.NewReader(`{"sync":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeJSONMap(t, rec.Body.Bytes())
	if checked, _ := body["checkedNodes"].(float64); checked != 0 {
		t.Fatalf("checkedNodes = %v, want 0", body["checkedNodes"])
	}
}

func TestUnlockScheduleRunRejectsGet(t *testing.T) {
	store := newTestStore(t)
	m := NewManager(store, nil)
	rec := httptest.NewRecorder()
	m.HandleUnlockScheduleRun(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/unlock-schedule/run", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET run status = %d, want 405", rec.Code)
	}
}

// seedUnlockTestNodes inserts a subscription with two nodes so ListNodes(true)
// returns them.
func seedUnlockTestNodes(t *testing.T, store *storage.Store) {
	t.Helper()
	sub := storage.Subscription{ID: "sub-unlock", Name: "unlock-test", URL: "http://example.invalid/sub", Enabled: true}
	if err := store.UpsertSubscription(sub); err != nil {
		t.Fatalf("seed subscription: %v", err)
	}
	nodes := []storage.Node{
		{ID: "node-1", SubID: "sub-unlock", Tag: "美国-01", Protocol: "vless", Server: "203.0.113.1", Port: 443},
		{ID: "node-2", SubID: "sub-unlock", Tag: "日本-01", Protocol: "vless", Server: "203.0.113.2", Port: 443},
	}
	if err := store.ReplaceSubNodes("sub-unlock", nodes); err != nil {
		t.Fatalf("seed nodes: %v", err)
	}
}

func TestUnlockStatusJSONMarshalsExpectedFields(t *testing.T) {
	res := UnlockResult{
		Platform:  "netflix",
		Status:    UnlockStatusUnlocked,
		Region:    "US",
		Detail:    "HTTP 200",
		CheckedAt: "2026-01-01T00:00:00Z",
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, k := range []string{"platform", "status", "region", "detail", "checkedAt"} {
		if _, ok := decoded[k]; !ok {
			t.Errorf("UnlockResult JSON missing %q: %s", k, string(b))
		}
	}
	if _, leaked := decoded["rateLimited"]; leaked {
		t.Errorf("rateLimited must not be serialised: %s", string(b))
	}
}
