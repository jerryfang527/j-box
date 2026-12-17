package probe

import (
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"jbox/internal/storage"
)

func newTestStore(t *testing.T) *storage.Store {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "probe-test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestComputeScoreNonlinearBoundariesAndMonotonicity(t *testing.T) {
	if got := computeScore(0); got != 0 {
		t.Fatalf("computeScore(0) = %v, want 0", got)
	}
	if got := computeScore(-10); got != 0 {
		t.Fatalf("computeScore(-10) = %v, want 0", got)
	}

	cases := []struct {
		latency int
		min     float64
		max     float64
	}{
		{40, 95, 100},
		{80, 94.99, 95.01},
		{200, 74.99, 75.01},
		{500, 39.99, 40.01},
		{1250, 19.99, 20.01},
		{2000, 0, 0.01},
		{2500, 0, 0.01},
	}
	for _, tc := range cases {
		got := computeScore(tc.latency)
		if got < tc.min || got > tc.max {
			t.Errorf("computeScore(%d) = %v, want [%v, %v]", tc.latency, got, tc.min, tc.max)
		}
	}

	prev := math.Inf(1)
	for latency := 1; latency <= 2200; latency += 7 {
		score := computeScore(latency)
		if score > prev+1e-9 {
			t.Fatalf("score must be monotonically non-increasing: latency=%d score=%v prev=%v", latency, score, prev)
		}
		if score < 0 || score > 100 {
			t.Fatalf("score out of range at latency=%d: %v", latency, score)
		}
		prev = score
	}
}

func TestComputeScoreAvailabilityAndJitterPenalty(t *testing.T) {
	base := computeScore(100)
	if base <= 0 {
		t.Fatalf("baseline score should be positive, got %v", base)
	}
	half := computeScore(100, 0.5)
	if math.Abs(half-base*0.5) > 1e-6 {
		t.Fatalf("successRate 0.5: got %v, want %v", half, base*0.5)
	}
	if got := computeScore(100, 0); got != 0 {
		t.Fatalf("zero availability should score 0, got %v", got)
	}
	jittery := computeScore(100, 1, 100)
	if jittery >= base {
		t.Fatalf("jitter penalty should lower score: base=%v jittery=%v", base, jittery)
	}
	moreJitter := computeScore(100, 1, 200)
	if moreJitter >= jittery {
		t.Fatalf("higher jitter should lower score: jittery=%v moreJitter=%v", jittery, moreJitter)
	}
	if got := computeScore(100, 1, -5); got != base {
		t.Fatalf("negative jitter should not change score: got %v want %v", got, base)
	}
}

func TestProbeFailureDoesNotReuseOldLatency(t *testing.T) {
	store := newTestStore(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	m := NewManager(store, nil)
	node := storage.Node{
		Tag:          "dead-node",
		Protocol:     "tcp",
		Server:       "127.0.0.1",
		Port:         port,
		LatencyMs:    123,
		QualityScore: 88,
	}
	results := m.probeNodes([]storage.Node{node}, true)
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	lat, _ := results[0]["latencyMs"].(int)
	if lat != 0 {
		t.Fatalf("failed probe must record latency 0, got %d (old latency reused?)", lat)
	}
	score, _ := results[0]["score"].(float64)
	if score != 0 {
		t.Fatalf("failed probe must record score 0, got %v", score)
	}
	if ok, _ := results[0]["ok"].(bool); ok {
		t.Fatalf("failed probe must set ok=false")
	}
	if fails, _ := results[0]["failCount"].(int); fails != 1 {
		t.Fatalf("failed probe failCount = %d, want 1", fails)
	}
	samples, err := store.ListLatencySamples("dead-node", 5)
	if err != nil {
		t.Fatalf("list samples: %v", err)
	}
	if len(samples) != 1 || samples[0].LatencyMs != 0 || samples[0].Score != 0 {
		t.Fatalf("stored sample should record failure, got %+v", samples)
	}
}

func TestExitProbeFailureReturnsExplicitFailureWithoutFakeScores(t *testing.T) {
	store := newTestStore(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	if err := store.SetKV("__internal_profile_json", `{"mixedPort":`+itoa(port)+`}`); err != nil {
		t.Fatalf("set profile kv: %v", err)
	}
	m := NewManager(store, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/jbox/node-info/demo/exit", nil)
	rec := httptest.NewRecorder()
	m.HandleNodeInfo(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := decodeJSONMap(t, rec.Body.Bytes())
	if ok, _ := body["ok"].(bool); ok {
		t.Fatalf("unreachable proxy must report ok=false, got %v", body)
	}
	if errMsg, _ := body["error"].(string); errMsg == "" {
		t.Fatalf("failed exit probe must include error, got %v", body)
	}
	if _, exists := body["trustScore"]; exists {
		t.Fatalf("failed exit probe must not fabricate trustScore: %v", body)
	}
	if _, exists := body["riskAssessment"]; exists {
		t.Fatalf("failed exit probe must not fabricate riskAssessment: %v", body)
	}
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
