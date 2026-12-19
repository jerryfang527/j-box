package collector

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"jbox/internal/storage"
)

// mustKV writes a KV entry, failing the test on error.
func mustKV(t *testing.T, st *storage.Store, key, val string) {
	t.Helper()
	if err := st.SetKV(key, val); err != nil {
		t.Fatalf("SetKV(%q): %v", key, err)
	}
}

func insertTestNode(t *testing.T, st *storage.Store, n storage.Node) {
	t.Helper()
	if err := st.UpsertSubscription(storage.Subscription{ID: "sub1", Name: "t", URL: "https://x", Enabled: true}); err != nil {
		t.Fatalf("UpsertSubscription: %v", err)
	}
	if err := st.ReplaceSubNodes("sub1", []storage.Node{n}); err != nil {
		t.Fatalf("ReplaceSubNodes: %v", err)
	}
}

func sampleUnlockLedgerJSON() string {
	records := map[string]NodeUnlockRecord{
		"node_1": {
			NodeID:  "node_1",
			NodeTag: "HK-01",
			Results: []UnlockResult{
				{Platform: "netflix", Status: UnlockStatusUnlocked, Region: "US", CheckedAt: "2026-12-19T00:00:00Z"},
				{Platform: "chatgpt", Status: UnlockStatusRestricted, Region: "", CheckedAt: "2026-12-19T00:00:00Z"},
				{Platform: "tiktok", Status: UnlockStatusFailed, Region: "", CheckedAt: "2026-12-19T00:00:00Z"},
			},
			UpdatedAt: "2026-12-19T00:00:00Z",
		},
		"node_2": {
			NodeID:  "node_2",
			NodeTag: "JP-02",
			Results: []UnlockResult{
				{Platform: "gemini", Status: UnlockStatusBlocked, Region: "JP", CheckedAt: "2026-12-19T00:00:00Z"},
			},
			UpdatedAt: "2026-12-19T00:00:00Z",
		},
	}
	b, _ := json.Marshal(map[string]any{"records": records})
	return string(b)
}

func TestBuildUnlockSnapshotsFromLedger(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	mustKV(t, st, "__internal_unlock_ledger", sampleUnlockLedgerJSON())

	nodes := []storage.Node{
		{ID: "node_1", Tag: "HK-01", Name: "HK-01"},
		{ID: "node_2", Tag: "JP-02", Name: "JP-02"},
		{ID: "node_3", Tag: "US-03", Name: "US-03"},
	}

	snaps := buildUnlockSnapshots(nodes, st)
	if snaps == nil {
		t.Fatal("expected non-nil snapshots, got nil")
	}
	// HK-01 groups under its NodeTag and only carries unlocked/restricted/blocked badges.
	hk, ok := snaps["HK-01"]
	if !ok {
		t.Fatalf("expected snapshot keyed by node tag HK-01, got %v", keysOf(snaps))
	}
	if len(hk) != 2 {
		t.Fatalf("HK-01 expected 2 badges (unlocked netflix + restricted chatgpt), got %d: %+v", len(hk), hk)
	}
	if hk[0].Platform != "netflix" || hk[0].Status != UnlockStatusUnlocked || hk[0].Region != "US" {
		t.Errorf("unexpected first badge: %+v", hk[0])
	}
	jp, ok := snaps["JP-02"]
	if !ok || len(jp) != 1 || jp[0].Status != UnlockStatusBlocked {
		t.Errorf("unexpected JP-02 snapshot: %+v", jp)
	}
	// US-03 has no ledger record and must be absent.
	if _, exists := snaps["US-03"]; exists {
		t.Errorf("US-03 should have no snapshot (no ledger record)")
	}
}

func TestBuildUnlockSnapshotsNilStore(t *testing.T) {
	if s := buildUnlockSnapshots(nil, nil); s != nil {
		t.Errorf("expected nil snapshots for nil store, got %v", s)
	}
}

func TestBuildUnlockSnapshotsMissingKV(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	// No ledger KV written.
	if s := buildUnlockSnapshots(nil, st); s != nil {
		t.Errorf("expected nil snapshots when ledger KV absent, got %v", s)
	}
}

func TestHandleClientSyncBundleIncludesUnlockSnapshots(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	mustKV(t, st, "__internal_client_token", "tok-secret-123")
	mustKV(t, st, "__internal_unlock_ledger", sampleUnlockLedgerJSON())
	insertTestNode(t, st, storage.Node{ID: "node_1", Tag: "HK-01", Name: "HK-01"})

	svc := NewService(t.TempDir(), st)
	req := httptest.NewRequest(http.MethodGet, "/api/jbox/client-sync/bundle", nil)
	req.Header.Set("Authorization", "Bearer tok-secret-123")
	rec := httptest.NewRecorder()
	svc.HandleClientSyncBundle(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var bundle ClientSyncBundle
	if err := json.Unmarshal(rec.Body.Bytes(), &bundle); err != nil {
		t.Fatalf("decode bundle: %v", err)
	}
	if bundle.UnlockSnapshots == nil {
		t.Fatal("expected unlockSnapshots in client sync bundle")
	}
	hk, ok := bundle.UnlockSnapshots["HK-01"]
	if !ok {
		t.Fatalf("expected bundle.UnlockSnapshots keyed by node tag HK-01, got %v", keysOf(bundle.UnlockSnapshots))
	}
	foundNetflix := false
	for _, b := range hk {
		if b.Platform == "netflix" && b.Status == UnlockStatusUnlocked {
			foundNetflix = true
		}
	}
	if !foundNetflix {
		t.Errorf("expected netflix/unlocked badge in bundle snapshot, got %+v", hk)
	}
}

func TestHandleClientSyncBundleUnauthorized(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	mustKV(t, st, "__internal_client_token", "tok-secret-123")
	svc := NewService(t.TempDir(), st)
	req := httptest.NewRequest(http.MethodGet, "/api/jbox/client-sync/bundle", nil)
	// No Authorization header.
	rec := httptest.NewRecorder()
	svc.HandleClientSyncBundle(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}
}

func keysOf[V any](m map[string]V) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return strings.Join(keys, ",")
}
