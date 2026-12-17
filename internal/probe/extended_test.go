package probe

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func decodeJSONMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode json %q: %v", string(raw), err)
	}
	return out
}

func resetGeoCache() {
	geoCacheMu.Lock()
	geoCache = map[string]geoCacheEntry{}
	geoCacheMu.Unlock()
}

func TestGeoCacheTTLExpiry(t *testing.T) {
	resetGeoCache()
	t.Cleanup(resetGeoCache)
	t0 := time.Now()
	geoCachePut("203.0.113.10", geoInfo{Country: "US", ASN: "AS64500"}, t0)

	if info, ok := geoCacheGet("203.0.113.10", t0.Add(30*time.Minute)); !ok || info.ASN != "AS64500" {
		t.Fatalf("cache hit within TTL failed: info=%+v ok=%v", info, ok)
	}
	if _, ok := geoCacheGet("203.0.113.10", t0.Add(geoCacheTTL+time.Second)); ok {
		t.Fatalf("cache entry should expire after TTL")
	}
	geoCacheMu.Lock()
	_, stillPresent := geoCache["203.0.113.10"]
	geoCacheMu.Unlock()
	if stillPresent {
		t.Fatalf("expired cache entry should be removed")
	}
}

func TestGeoCacheCapacityEviction(t *testing.T) {
	resetGeoCache()
	t.Cleanup(resetGeoCache)
	t0 := time.Now()
	for i := 0; i <= geoCacheMaxEntries; i++ {
		ip := fmt.Sprintf("10.%d.%d.%d", (i>>16)&0xff, (i>>8)&0xff, i&0xff)
		geoCachePut(ip, geoInfo{ASN: fmt.Sprintf("AS%d", i)}, t0)
	}
	geoCacheMu.Lock()
	size := len(geoCache)
	geoCacheMu.Unlock()
	if size > geoCacheMaxEntries {
		t.Fatalf("cache size %d exceeds limit %d", size, geoCacheMaxEntries)
	}
	if size != geoCacheMaxEntries {
		t.Fatalf("cache size = %d, want %d", size, geoCacheMaxEntries)
	}
	if _, ok := geoCacheGet("10.0.0.0", t0); ok {
		t.Fatalf("oldest entry should have been evicted")
	}
	lastIP := fmt.Sprintf("10.%d.%d.%d",
		(geoCacheMaxEntries>>16)&0xff,
		(geoCacheMaxEntries>>8)&0xff,
		geoCacheMaxEntries&0xff)
	if _, ok := geoCacheGet(lastIP, t0); !ok {
		t.Fatalf("newest entry %s should remain cached", lastIP)
	}
}

func TestLookupGeoInfoFailureDoesNotFabricateCloudflare(t *testing.T) {
	resetGeoCache()
	t.Cleanup(resetGeoCache)
	origURL := geoLookupBaseURL
	t.Cleanup(func() { geoLookupBaseURL = origURL })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"fail","message":"private range"}`))
	}))
	defer srv.Close()
	geoLookupBaseURL = srv.URL + "/"

	got := lookupGeoInfo("203.0.113.20", "US")
	if got.ASN == "AS13335" || strings.Contains(got.ASNOwner, "Cloudflare") {
		t.Fatalf("lookup failure must not fabricate Cloudflare info: %+v", got)
	}
	if got != (geoInfo{}) {
		t.Fatalf("lookup failure should return empty geo info, got %+v", got)
	}
	if _, ok := geoCacheGet("203.0.113.20", time.Now()); ok {
		t.Fatalf("failed lookup should not be cached")
	}
}

func TestLookupGeoInfoSuccessParsesAndCaches(t *testing.T) {
	resetGeoCache()
	t.Cleanup(resetGeoCache)
	origURL := geoLookupBaseURL
	t.Cleanup(func() { geoLookupBaseURL = origURL })

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"status":"success",
			"countryCode":"US",
			"regionName":"California",
			"city":"San Jose",
			"as":"AS13335 Cloudflare, Inc.",
			"isp":"Cloudflare, Inc."
		}`))
	}))
	defer srv.Close()
	geoLookupBaseURL = srv.URL + "/"

	got := lookupGeoInfo("198.51.100.7", "US")
	if got.Country != "US" || got.City != "San Jose" || got.ASN != "AS13335" {
		t.Fatalf("unexpected geo info: %+v", got)
	}
	_ = lookupGeoInfo("198.51.100.7", "US")
	if calls != 1 {
		t.Fatalf("expected cached second lookup, server calls = %d", calls)
	}
}
