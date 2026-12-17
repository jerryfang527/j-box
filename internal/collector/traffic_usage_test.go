package collector

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jbox/internal/storage"
)

// stringsReader wraps a literal string as a request body.
func stringsReader(s string) io.Reader { return strings.NewReader(s) }

func TestHandleTrafficUsageContract(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Daily aggregates across two days: 1500 up + 6500 down = 8000 bytes/day side.
	if err := st.AddTrafficDelta("2026-12-07", 1500, 6500, 3); err != nil {
		t.Fatal(err)
	}
	if err := st.AddTrafficDelta("2026-12-08", 2000, 3000, 2); err != nil {
		t.Fatal(err)
	}
	// Hourly detail rows: 300+700 and 1000+500 = 2500 bytes on the detail side.
	if err := st.AddTrafficDetails([]storage.TrafficDetailDelta{
		{Day: "2026-12-08", Hour: 9, Client: "10.0.0.2", Node: "飞鸟云", Host: "a.com", Upload: 300, Download: 700, Conns: 1},
		{Day: "2026-12-08", Hour: 10, Client: "10.0.0.2", Node: "直连", Host: "b.com", IsDirect: true, Upload: 1000, Download: 500, Conns: 1},
	}); err != nil {
		t.Fatal(err)
	}

	svc := NewService(t.TempDir(), st)
	rec := httptest.NewRecorder()
	svc.HandleTraffic(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/traffic/usage", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Rows      int64  `json:"rows"`
		Days      int64  `json:"days"`
		Bytes     int64  `json:"bytes"`
		DayBytes  int64  `json:"dayBytes"`
		HourBytes int64  `json:"hourBytes"`
		HourDays  int64  `json:"hourDays"`
		OldestDay string `json:"oldestDay"`
		NewestDay string `json:"newestDay"`
		PerDay    int64  `json:"perDay"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Days != 2 {
		t.Fatalf("days = %d, want 2", resp.Days)
	}
	if resp.DayBytes != 13000 { // (1500+6500)+(2000+3000)
		t.Fatalf("dayBytes = %d, want 13000", resp.DayBytes)
	}
	if resp.HourBytes != 2500 { // (300+700)+(1000+500)
		t.Fatalf("hourBytes = %d, want 2500", resp.HourBytes)
	}
	if resp.Bytes != 15500 {
		t.Fatalf("bytes = %d, want 15500", resp.Bytes)
	}
	if resp.Rows != 2 {
		t.Fatalf("rows = %d, want 2 detail rows", resp.Rows)
	}
	if resp.HourDays != 1 {
		t.Fatalf("hourDays = %d, want 1", resp.HourDays)
	}
	if resp.OldestDay != "2026-12-07" || resp.NewestDay != "2026-12-08" {
		t.Fatalf("oldest/newest = %q/%q, want 2026-12-07/2026-12-08", resp.OldestDay, resp.NewestDay)
	}
	if resp.PerDay != 15500/2 {
		t.Fatalf("perDay = %d, want %d", resp.PerDay, 15500/2)
	}
}

func TestHandleTrafficUsageEmpty(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := NewService(t.TempDir(), st)
	rec := httptest.NewRecorder()
	svc.HandleTraffic(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/traffic/usage", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"rows", "days", "bytes", "dayBytes", "hourBytes", "oldestDay", "newestDay"} {
		if _, ok := resp[k]; !ok {
			t.Fatalf("missing key %q in usage payload: %v", k, resp)
		}
	}
	if v := resp["bytes"].(float64); v != 0 {
		t.Fatalf("bytes = %v, want 0 for empty store", v)
	}
}

func TestClientConfigEnabledPutAndPatch(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := NewService(t.TempDir(), st)

	setAndCheck := func(method string, want bool) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/jbox/client-config/enabled", stringsReader(`{"enabled":`+boolJSON(want)+`}`))
		svc.HandleClientConfig(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s enabled: status=%d body=%s", method, rec.Code, rec.Body.String())
		}
		var resp struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Enabled != want {
			t.Fatalf("%s enabled=%v, want %v", method, resp.Enabled, want)
		}
	}
	setAndCheck(http.MethodPut, false)
	setAndCheck(http.MethodPut, true)
	setAndCheck(http.MethodPatch, false)
}

func boolJSON(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func TestHandleTimezoneValidAndInvalid(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := NewService(t.TempDir(), st)

	oldTZ := os.Getenv("TZ")
	oldLocal := time.Local
	defer func() {
		_ = os.Setenv("TZ", oldTZ)
		time.Local = oldLocal
	}()

	// Invalid zone → 400 and nothing persisted.
	rec := httptest.NewRecorder()
	svc.HandleTimezone(rec, httptest.NewRequest(http.MethodPut, "/api/jbox/system/timezone", stringsReader(`{"zone":"Bogus/Zone"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid zone: status=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
	if _, ok, _ := st.GetKV("__internal_timezone"); ok {
		t.Fatal("invalid zone must not be persisted")
	}

	// Valid zone → 200, persisted, process TZ updated.
	rec = httptest.NewRecorder()
	svc.HandleTimezone(rec, httptest.NewRequest(http.MethodPut, "/api/jbox/system/timezone", stringsReader(`{"zone":"Europe/Berlin"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("valid zone: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Zone   string `json:"zone"`
		Offset string `json:"offset"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Zone != "Europe/Berlin" || resp.Offset != "+01:00" {
		t.Fatalf("payload = %+v", resp)
	}
	if v, ok, _ := st.GetKV("__internal_timezone"); !ok || v != "Europe/Berlin" {
		t.Fatalf("timezone not persisted: %q", v)
	}
	if os.Getenv("TZ") != "Europe/Berlin" {
		t.Fatalf("TZ env = %q, want Europe/Berlin", os.Getenv("TZ"))
	}
}
