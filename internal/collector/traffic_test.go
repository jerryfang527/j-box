package collector

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"jbox/internal/storage"
)

func TestNormalizeTrafficNode(t *testing.T) {
	cases := []struct {
		chains []string
		want   string
		dir    bool
	}{
		{nil, "直连", true},
		{[]string{"DIRECT"}, "直连", true},
		{[]string{"direct", "国内"}, "直连", true},
		{[]string{"直连"}, "直连", true},
		{[]string{"飞鸟云 | 美国-08", "AI-美国"}, "飞鸟云 | 美国-08", false},
	}
	for _, tc := range cases {
		got, dir := normalizeTrafficNode(tc.chains)
		if got != tc.want || dir != tc.dir {
			t.Errorf("normalizeTrafficNode(%v) = (%q, %v), want (%q, %v)", tc.chains, got, dir, tc.want, tc.dir)
		}
	}
}

func TestHandleTrafficDirectToggleAndPersistence(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	if err := st.AddTrafficDetails([]storage.TrafficDetailDelta{
		{Day: "2026-12-07", Hour: 18, Client: "172.16.17.88", Node: "直连", Host: "agnes-ai.com", IsDirect: true, Upload: 1000, Download: 5000, Conns: 2},
		{Day: "2026-12-07", Hour: 18, Client: "172.16.17.88", Node: "飞鸟云 | 美国-08", Host: "gemini.google.com", IsDirect: false, Upload: 300, Download: 700, Conns: 1},
		{Day: "2026-12-07", Hour: 19, Client: "172.16.17.88", Node: "飞鸟云 | 美国-08", Host: "github.com", IsDirect: false, Upload: 200, Download: 800, Conns: 1},
	}); err != nil {
		t.Fatalf("AddTrafficDetails: %v", err)
	}

	svc := NewService(t.TempDir(), st)

	// 1. Day with direct included (default)
	rec := httptest.NewRecorder()
	svc.HandleTraffic(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/traffic/day?day=2026-12-07", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var dayAll struct {
		Direct struct {
			Excluded bool   `json:"excluded"`
			Tag      string `json:"tag"`
		} `json:"direct"`
		Nodes []struct {
			Key  string `json:"key"`
			Up   int64  `json:"up"`
			Down int64  `json:"down"`
		} `json:"nodes"`
		Total struct {
			Up   int64 `json:"up"`
			Down int64 `json:"down"`
		} `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dayAll); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if dayAll.Direct.Excluded || len(dayAll.Nodes) != 2 || dayAll.Nodes[0].Key != "直连" {
		t.Fatalf("expected 直连 first when direct included, got %+v", dayAll)
	}
	if dayAll.Total.Up != 1500 || dayAll.Total.Down != 6500 {
		t.Fatalf("unexpected total: %+v", dayAll.Total)
	}

	// 2. Day with direct=0 excluded
	rec = httptest.NewRecorder()
	svc.HandleTraffic(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/traffic/day?day=2026-12-07&direct=0", nil))
	var dayNoDir struct {
		Direct struct {
			Excluded bool `json:"excluded"`
		} `json:"direct"`
		Nodes []struct {
			Key string `json:"key"`
		} `json:"nodes"`
		Total struct {
			Up   int64 `json:"up"`
			Down int64 `json:"down"`
		} `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &dayNoDir)
	if !dayNoDir.Direct.Excluded || len(dayNoDir.Nodes) != 1 || dayNoDir.Nodes[0].Key != "飞鸟云 | 美国-08" {
		t.Fatalf("expected direct excluded, got %+v", dayNoDir)
	}
	if dayNoDir.Total.Up != 500 || dayNoDir.Total.Down != 1500 {
		t.Fatalf("unexpected non-direct total: %+v", dayNoDir.Total)
	}

	// 3. Drill into 直连 -> host
	rec = httptest.NewRecorder()
	svc.HandleTraffic(rec, httptest.NewRequest(http.MethodGet, "/api/jbox/traffic/drill?day=2026-12-07&kind=node&key=%E7%9B%B4%E8%BF%9E&by=host&hour=18", nil))
	var drill struct {
		Rows []struct {
			Key  string `json:"key"`
			Down int64  `json:"down"`
		} `json:"rows"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &drill)
	if len(drill.Rows) != 1 || drill.Rows[0].Key != "agnes-ai.com" || drill.Rows[0].Down != 5000 {
		t.Fatalf("unexpected drill result: %+v", drill)
	}
}
