package dnsdiag

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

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

func TestParseResolvConf(t *testing.T) {
	content := strings.Join([]string{
		"# generated resolv.conf",
		"; semicolon comment",
		"nameserver 127.0.0.1",
		"nameserver ::1",
		"nameserver 223.5.5.5",
		"nameserver 119.29.29.29 # inline comment",
		"nameserver 223.5.5.5",
		"search example.com",
		"options ndots:2",
		"nameserver 2400:3200::1",
		"nameserver 0.0.0.0",
		"nameserver not-an-ip",
		"  nameserver   8.8.8.8  ",
	}, "\n")

	got := parseResolvConf(content)
	want := []string{"223.5.5.5", "119.29.29.29", "2400:3200::1", "8.8.8.8"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseResolvConf = %v, want %v", got, want)
	}

	// Only loopback entries -> empty result (caller falls back to defaults).
	if got := parseResolvConf("nameserver 127.0.0.1\nnameserver ::1\n"); len(got) != 0 {
		t.Fatalf("loopback-only parseResolvConf = %v, want empty", got)
	}
}

func questionEnd(msg []byte) int {
	off := 12
	for off < len(msg) {
		l := int(msg[off])
		if l == 0 {
			return off + 5 // zero label + qtype + qclass
		}
		off += 1 + l
	}
	return off
}

func TestHandleUpstreamTestDoH(t *testing.T) {
	var gotMethod, gotCT string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotCT = r.Header.Get("Content-Type")
		body := make([]byte, 0, 512)
		buf := make([]byte, 512)
		for {
			n, err := r.Body.Read(buf)
			if n > 0 {
				body = append(body, buf[:n]...)
			}
			if err != nil {
				break
			}
		}
		if len(body) < 12 {
			http.Error(w, "short query", http.StatusBadRequest)
			return
		}
		qid := binary.BigEndian.Uint16(body[0:2])
		qEnd := questionEnd(body)
		if qEnd > len(body) {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		resp := make([]byte, 12)
		binary.BigEndian.PutUint16(resp[0:2], qid)
		binary.BigEndian.PutUint16(resp[2:4], 0x8180) // QR, RD, RA, NOERROR
		binary.BigEndian.PutUint16(resp[4:6], 1)
		binary.BigEndian.PutUint16(resp[6:8], 1)
		resp = append(resp, body[12:qEnd]...)
		// Answer: pointer to question name, A, IN, TTL 60, 4-byte IPv4.
		resp = append(resp, 0xC0, 0x0C, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x3C, 0x00, 0x04, 93, 184, 216, 34)
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(resp)
	}))
	defer srv.Close()

	m := &Manager{store: openTestStore(t), HTTPClient: srv.Client()}
	reqBody := `{"server":"` + srv.URL + `/dns-query","domain":"example.com"}`
	req := httptest.NewRequest(http.MethodPost, "/api/jbox/dns/upstream-test", strings.NewReader(reqBody))
	rec := httptest.NewRecorder()
	m.HandleUpstreamTest(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK       bool     `json:"ok"`
		Protocol string   `json:"protocol"`
		IPs      []string `json:"ips"`
		Error    string   `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !out.OK {
		t.Fatalf("ok=false error=%q", out.Error)
	}
	if out.Protocol != "doh" {
		t.Fatalf("protocol = %q, want doh", out.Protocol)
	}
	if len(out.IPs) != 1 || out.IPs[0] != "93.184.216.34" {
		t.Fatalf("ips = %v, want [93.184.216.34]", out.IPs)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("DoH method = %q, want POST", gotMethod)
	}
	if gotCT != "application/dns-message" {
		t.Fatalf("DoH Content-Type = %q", gotCT)
	}
}

func TestHandleSummaryAggregatesBeyond200(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "jbox.sqlite")
	store, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Insert rows through a second connection so the 200-row page limit is
	// actually exercised: 100 blocked rows first, then 150 allowed rows, so
	// the latest 200 rows contain only 50 blocked records.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open second sqlite conn: %v", err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	stmt, err := tx.Prepare(`INSERT INTO dns_filter_records(domain, result, target, hits, updated_at) VALUES(?, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	for i := 0; i < 100; i++ {
		if _, err := stmt.Exec("blocked.example", "block", "", 1, "2026-01-01T00:00:00Z"); err != nil {
			t.Fatalf("insert block: %v", err)
		}
	}
	for i := 0; i < 150; i++ {
		if _, err := stmt.Exec("allowed.example", "allow", "", 1, "2026-01-01T00:00:00Z"); err != nil {
			t.Fatalf("insert allow: %v", err)
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	m := &Manager{store: store}
	req := httptest.NewRequest(http.MethodGet, "/api/jbox/dns-filter/summary", nil)
	rec := httptest.NewRecorder()
	m.HandleSummary(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Total   int `json:"total"`
		Blocked int `json:"blocked"`
		Allowed int `json:"allowed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Total != 250 || out.Blocked != 100 || out.Allowed != 150 {
		t.Fatalf("summary = %+v, want total=250 blocked=100 allowed=150", out)
	}
	if out.Total != out.Blocked+out.Allowed {
		t.Fatalf("total != blocked+allowed: %+v", out)
	}
}

func TestHandleRegionDetectParsesCachesAndRefreshes(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			_, _ = w.Write([]byte("fl=123f\nh=cloudflare.com\nip=203.0.113.7\nts=1700000000\nloc=JP\n"))
			return
		}
		_, _ = w.Write([]byte("fl=123f\nip=198.51.100.9\nloc=US\n"))
	}))
	defer srv.Close()

	m := &Manager{store: openTestStore(t), RegionProbeURL: srv.URL, HTTPClient: srv.Client()}

	call := func(method string) (region string, cached, fallback bool) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/jbox/dns/region-detect", nil)
		rec := httptest.NewRecorder()
		m.HandleRegionDetect(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Region   string `json:"region"`
			Cached   bool   `json:"cached"`
			Fallback bool   `json:"fallback"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return out.Region, out.Cached, out.Fallback
	}

	region, cached, fallback := call(http.MethodGet)
	if region != "JP" || cached || fallback {
		t.Fatalf("first GET = region:%q cached:%v fallback:%v, want JP/false/false", region, cached, fallback)
	}
	if hits.Load() != 1 {
		t.Fatalf("probe hits = %d, want 1", hits.Load())
	}

	// Second GET must be served from cache without hitting the probe URL.
	region, cached, fallback = call(http.MethodGet)
	if region != "JP" || !cached || fallback {
		t.Fatalf("second GET = region:%q cached:%v fallback:%v, want JP/true/false", region, cached, fallback)
	}
	if hits.Load() != 1 {
		t.Fatalf("probe hits after cached GET = %d, want 1", hits.Load())
	}

	// POST forces a refresh even while the cache is fresh.
	region, cached, fallback = call(http.MethodPost)
	if region != "US" || cached || fallback {
		t.Fatalf("POST = region:%q cached:%v fallback:%v, want US/false/false", region, cached, fallback)
	}
	if hits.Load() != 2 {
		t.Fatalf("probe hits after POST = %d, want 2", hits.Load())
	}
}

func TestHandleRegionDetectTimeoutFallsBackToCN(t *testing.T) {
	oldTimeout := regionProbeTimeout
	regionProbeTimeout = 120 * time.Millisecond
	defer func() { regionProbeTimeout = oldTimeout }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
			_, _ = w.Write([]byte("loc=JP\n"))
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	m := &Manager{store: openTestStore(t), RegionProbeURL: srv.URL, HTTPClient: srv.Client()}
	req := httptest.NewRequest(http.MethodGet, "/api/jbox/dns/region-detect", nil)
	rec := httptest.NewRecorder()
	start := time.Now()
	m.HandleRegionDetect(rec, req)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("region detect took %v, timeout not enforced", elapsed)
	}

	var out struct {
		Region   string `json:"region"`
		Fallback bool   `json:"fallback"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Region != "CN" || !out.Fallback {
		t.Fatalf("timeout response = %+v, want region=CN fallback=true", out)
	}
}

func TestHandlePreviewReturnsRecordsAndRules(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "jbox.sqlite")
	store, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open second sqlite conn: %v", err)
	}
	defer db.Close()
	seed := []struct {
		domain, result string
	}{
		{"good.example.com", "allow"},
		{"ads.example.com", "block"},
		{"tracker.example.com", "block"},
	}
	for _, s := range seed {
		if _, err := db.Exec(
			`INSERT INTO dns_filter_records(domain, result, target, hits, updated_at) VALUES(?, ?, '', 1, '2026-01-01T00:00:00Z')`,
			s.domain, s.result,
		); err != nil {
			t.Fatalf("seed dns record: %v", err)
		}
	}
	cfg := `{"enabled":true,"customRules":["bad.example.com"],"lists":[{"name":"ads","rules":["ads.example.com","doubleclick.net"]}]}`
	if err := store.SetKV(dnsFilterConfigKey, cfg); err != nil {
		t.Fatalf("SetKV config: %v", err)
	}

	m := &Manager{store: store}
	req := httptest.NewRequest(http.MethodGet, "/api/jbox/dns-filter/preview?limit=2", nil)
	rec := httptest.NewRecorder()
	m.HandlePreview(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Records   []storage.DNSFilterRecord `json:"records"`
		Total     int                       `json:"total"`
		Blocked   int                       `json:"blocked"`
		Allowed   int                       `json:"allowed"`
		Rules     []any                     `json:"rules"`
		RuleCount int                       `json:"ruleCount"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Total != 3 || out.Blocked != 2 || out.Allowed != 1 {
		t.Fatalf("stats = total:%d blocked:%d allowed:%d, want 3/2/1", out.Total, out.Blocked, out.Allowed)
	}
	if len(out.Records) != 2 {
		t.Fatalf("records returned = %d, want 2 (limit=2)", len(out.Records))
	}
	seen := map[string]bool{}
	for _, r := range out.Records {
		seen[r.Domain] = true
	}
	if !seen["ads.example.com"] || !seen["tracker.example.com"] {
		t.Fatalf("records = %+v, want the two blocked domains", out.Records)
	}
	if out.RuleCount != 3 {
		t.Fatalf("ruleCount = %d, want 3", out.RuleCount)
	}
	ruleSet := map[string]bool{}
	for _, rv := range out.Rules {
		if s, ok := rv.(string); ok {
			ruleSet[s] = true
		}
	}
	for _, want := range []string{"bad.example.com", "ads.example.com", "doubleclick.net"} {
		if !ruleSet[want] {
			t.Fatalf("rules preview missing %q: %+v", want, out.Rules)
		}
	}
}

func TestHandlePreviewLiveLogProviderAndBodyParams(t *testing.T) {
	var gotSearch, gotResult string
	var gotLimit int
	m := &Manager{store: openTestStore(t)}
	m.LiveLogProvider = func(search, result string, limit int) ([]storage.DNSFilterRecord, int, int, int) {
		gotSearch, gotResult, gotLimit = search, result, limit
		return []storage.DNSFilterRecord{{ID: 1, Domain: "live.example.com", Result: "block"}}, 10, 4, 6
	}
	body := `{"search":"live","result":"block","limit":1}`
	req := httptest.NewRequest(http.MethodPost, "/api/jbox/dns-filter/preview", strings.NewReader(body))
	rec := httptest.NewRecorder()
	m.HandlePreview(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if gotSearch != "live" || gotResult != "block" || gotLimit != 1 {
		t.Fatalf("LiveLogProvider args = (%q, %q, %d), want (live, block, 1)", gotSearch, gotResult, gotLimit)
	}
	var out struct {
		Records []storage.DNSFilterRecord `json:"records"`
		Total   int                       `json:"total"`
		Blocked int                       `json:"blocked"`
		Allowed int                       `json:"allowed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Records) != 1 || out.Records[0].Domain != "live.example.com" {
		t.Fatalf("records = %+v, want live record", out.Records)
	}
	if out.Total != 10 || out.Blocked != 4 || out.Allowed != 6 {
		t.Fatalf("stats = %+v, want total=10 blocked=4 allowed=6", out)
	}
}

func TestBuildAndParseDNSQueryRoundTrip(t *testing.T) {
	query, id, err := buildDNSQuery("example.com", 1)
	if err != nil {
		t.Fatalf("buildDNSQuery: %v", err)
	}
	if !bytes.HasPrefix(query, []byte{byte(id >> 8), byte(id)}) {
		t.Fatalf("query id prefix mismatch: %x", query[:2])
	}
	// Truncated response must be detected via the TC bit.
	resp := make([]byte, 12)
	binary.BigEndian.PutUint16(resp[0:2], id)
	binary.BigEndian.PutUint16(resp[2:4], 0x8380) // QR + TC + RD + RA
	_, tc, err := parseDNSResponse(resp, id)
	if err != nil {
		t.Fatalf("parseDNSResponse: %v", err)
	}
	if !tc {
		t.Fatal("expected truncated=true")
	}
}
