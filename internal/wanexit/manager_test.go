package wanexit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jbox/internal/storage"
)

func newTestStore(t *testing.T) *storage.Store {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "jbox.sqlite"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func staticDiscover(items ...InterfaceInfo) DiscoverFunc {
	return func(ctx context.Context) (DiscoveryResult, error) {
		return DiscoveryResult{Interfaces: items}, nil
	}
}

func twoWANs() []InterfaceInfo {
	return []InterfaceInfo{
		{Name: "en1", MAC: "aa:bb:cc:dd:ee:01", IPv4: []string{"192.168.2.10/24"}, Up: true, Running: true, Metric: 200},
		{Name: "en0", MAC: "aa:bb:cc:dd:ee:00", IPv4: []string{"192.168.1.10/24"}, IPv6: []string{"fe80::1/64"}, Up: true, Running: true, Gateway: "192.168.1.1", Metric: 100},
	}
}

func newTestManager(t *testing.T, discover DiscoverFunc) (*Manager, *storage.Store) {
	t.Helper()
	store := newTestStore(t)
	m := NewManager(store)
	m.DiscoverFunc = discover
	return m, store
}

func newTestServer(m *Manager) *http.ServeMux {
	mux := http.NewServeMux()
	m.RegisterRoutes(mux)
	return mux
}

func doJSON(t *testing.T, mux *http.ServeMux, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = strings.NewReader(string(raw))
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, reader)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func decodeMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestIsWANInterfaceFiltering(t *testing.T) {
	rejected := []string{
		"", "lo", "lo0", "docker0", "veth1234", "br-abc", "br0", "virbr0",
		"tun0", "utun3", "tap0", "tailscale0", "wg0", "zt0", "vmnet1",
		"vboxnet0", "awdl0", "llw0", "anpi0", "bridge0", "cni0", "dummy0",
		"vxlan0", "bond0", "gif0", "stf0",
	}
	for _, name := range rejected {
		if isWANInterface(name) {
			t.Errorf("isWANInterface(%q) = true, want false", name)
		}
	}
	accepted := []string{"eth0", "enp5s0", "ens18", "en0", "en1", "wlan0", "wlp2s0", "ppp0", "wwan0", "usb0"}
	for _, name := range accepted {
		if !isWANInterface(name) {
			t.Errorf("isWANInterface(%q) = false, want true", name)
		}
	}
}

func TestSortInterfacesDeterministic(t *testing.T) {
	items := []InterfaceInfo{
		{Name: "en2", Up: true, Running: true, Metric: 300},
		{Name: "en1", Up: true, Running: true, Metric: 100},
		{Name: "en0", Up: true, Running: true, Metric: 100},
		{Name: "en3", Up: false, Running: false},
	}
	items[2].IsDefault = true
	sortInterfacesDeterministic(items)
	got := []string{items[0].Name, items[1].Name, items[2].Name, items[3].Name}
	want := []string{"en0", "en1", "en2", "en3"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sorted order = %v, want %v", got, want)
		}
	}
	// Sorting again must be stable.
	sortInterfacesDeterministic(items)
	if items[0].Name != "en0" || items[1].Name != "en1" {
		t.Fatalf("second sort changed order: %v", []string{items[0].Name, items[1].Name})
	}
}

func TestDefaultDiscoverFiltersVirtualInterfaces(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := defaultDiscover(ctx)
	if err != nil {
		t.Fatalf("defaultDiscover: %v", err)
	}
	for _, it := range res.Interfaces {
		if !isWANInterface(it.Name) {
			t.Errorf("defaultDiscover returned virtual interface %q", it.Name)
		}
	}
	// Deterministic ordering: default first, then metric, then name.
	for i := 1; i < len(res.Interfaces); i++ {
		prev, cur := res.Interfaces[i-1], res.Interfaces[i]
		if !prev.IsDefault && cur.IsDefault {
			t.Fatalf("default interface %q not first", cur.Name)
		}
	}
}

func TestRefreshDiscoverySortsAndPicksDefault(t *testing.T) {
	m, _ := newTestManager(t, staticDiscover(twoWANs()...))
	if err := m.RefreshDiscovery(context.Background()); err != nil {
		t.Fatalf("RefreshDiscovery: %v", err)
	}
	resp := m.GetInterfaces(context.Background())
	if resp.DefaultWan != "en0" {
		t.Fatalf("DefaultWan = %q, want en0", resp.DefaultWan)
	}
	if resp.DefaultGateway != "192.168.1.1" {
		t.Fatalf("DefaultGateway = %q, want 192.168.1.1", resp.DefaultGateway)
	}
	if resp.RefreshedAt == "" {
		t.Fatal("RefreshedAt is empty")
	}
	if len(resp.Interfaces) != 2 {
		t.Fatalf("len(interfaces) = %d, want 2", len(resp.Interfaces))
	}
	if resp.Interfaces[0].Name != "en0" || !resp.Interfaces[0].IsDefault {
		t.Fatalf("first interface = %+v, want default en0", resp.Interfaces[0])
	}
	if resp.Interfaces[1].Name != "en1" {
		t.Fatalf("second interface = %q, want en1", resp.Interfaces[1].Name)
	}
}

func TestHandleGetInterfacesAndStatus(t *testing.T) {
	m, _ := newTestManager(t, staticDiscover(twoWANs()...))
	if err := m.RefreshDiscovery(context.Background()); err != nil {
		t.Fatalf("RefreshDiscovery: %v", err)
	}
	// Configure one subscription + one node preference.
	if _, err := m.UpdateSubscriptionConfig("sub-1", SubscriptionConfig{Interface: "en0", Mode: ModePreferred}); err != nil {
		t.Fatalf("UpdateSubscriptionConfig: %v", err)
	}
	if _, _, err := m.SetNodePreferred("sub-1", "node-a", "en1"); err != nil {
		t.Fatalf("SetNodePreferred: %v", err)
	}
	mux := newTestServer(m)

	rec := doJSON(t, mux, http.MethodGet, RoutePrefix+"/interfaces", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /interfaces = %d %s", rec.Code, rec.Body.String())
	}
	body := decodeMap(t, rec)
	if body["defaultWan"] != "en0" {
		t.Fatalf("defaultWan = %v, want en0", body["defaultWan"])
	}
	ifaces, ok := body["interfaces"].([]any)
	if !ok || len(ifaces) != 2 {
		t.Fatalf("interfaces = %v, want 2 items", body["interfaces"])
	}
	first := ifaces[0].(map[string]any)
	if first["name"] != "en0" || first["isDefault"] != true || first["up"] != true {
		t.Fatalf("first interface payload = %v", first)
	}

	rec = doJSON(t, mux, http.MethodGet, RoutePrefix+"/status", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /status = %d %s", rec.Code, rec.Body.String())
	}
	st := decodeMap(t, rec)
	if st["status"] != "healthy" {
		t.Fatalf("status = %v, want healthy", st["status"])
	}
	if st["activeWan"] != "en0" {
		t.Fatalf("activeWan = %v, want en0", st["activeWan"])
	}
	subs := st["subscriptions"].([]any)
	if len(subs) != 1 {
		t.Fatalf("subscriptions = %v, want 1", subs)
	}
	sub := subs[0].(map[string]any)
	if sub["id"] != "sub-1" || sub["available"] != true || sub["interfaceUp"] != true {
		t.Fatalf("subscription status = %v", sub)
	}
	pref := st["nodePreferred"].([]any)
	if len(pref) != 1 {
		t.Fatalf("nodePreferred = %v, want 1", pref)
	}
	entry := pref[0].(map[string]any)
	if entry["subId"] != "sub-1" || entry["nodeTag"] != "node-a" || entry["preferredWan"] != "en1" {
		t.Fatalf("nodePreferred entry = %v", entry)
	}
}

func TestNodePreferredHandlersAndPersistence(t *testing.T) {
	m, store := newTestManager(t, staticDiscover(twoWANs()...))
	mux := newTestServer(m)

	// Validation: missing subId/nodeTag.
	rec := doJSON(t, mux, http.MethodPut, RoutePrefix+"/nodes/preferred", map[string]any{
		"subId": "", "nodeTag": "node-a", "preferredWan": "en0",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT missing subId = %d, want 400", rec.Code)
	}

	// Validation: unknown interface.
	rec = doJSON(t, mux, http.MethodPut, RoutePrefix+"/nodes/preferred", map[string]any{
		"subId": "sub-1", "nodeTag": "node-a", "preferredWan": "eth99",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT unknown interface = %d, want 400", rec.Code)
	}

	// Valid set.
	rec = doJSON(t, mux, http.MethodPut, RoutePrefix+"/nodes/preferred", map[string]any{
		"subId": "sub-1", "nodeTag": "node-a", "preferredWan": "en1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT preferred = %d %s", rec.Code, rec.Body.String())
	}
	resp := decodeMap(t, rec)
	node := resp["node"].(map[string]any)
	if node["preferredWan"] != "en1" {
		t.Fatalf("saved node = %v", node)
	}

	// Persisted in KV and readable via GET.
	raw, ok, err := store.GetKV(KVNodePreferredKey)
	if err != nil || !ok || !strings.Contains(raw, "en1") {
		t.Fatalf("KV %s = %q ok=%v err=%v", KVNodePreferredKey, raw, ok, err)
	}
	rec = doJSON(t, mux, http.MethodGet, RoutePrefix+"/nodes/preferred", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET preferred = %d", rec.Code)
	}
	list := decodeMap(t, rec)["preferred"].([]any)
	if len(list) != 1 {
		t.Fatalf("preferred list = %v, want 1", list)
	}

	// A fresh Manager on the same store sees the binding.
	m2 := NewManager(store)
	m2.DiscoverFunc = staticDiscover(twoWANs()...)
	entries, err := m2.GetNodePreferred()
	if err != nil || len(entries) != 1 || entries[0].PreferredWan != "en1" {
		t.Fatalf("persisted entries = %+v err=%v", entries, err)
	}

	// Empty preferredWan clears the binding.
	rec = doJSON(t, mux, http.MethodPut, RoutePrefix+"/nodes/preferred", map[string]any{
		"subId": "sub-1", "nodeTag": "node-a", "preferredWan": "",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT clear = %d %s", rec.Code, rec.Body.String())
	}
	if decodeMap(t, rec)["cleared"] != true {
		t.Fatalf("clear response = %s", rec.Body.String())
	}
	entries, _ = m.GetNodePreferred()
	if len(entries) != 0 {
		t.Fatalf("entries after clear = %+v, want empty", entries)
	}
}

func TestSubscriptionHandlers(t *testing.T) {
	m, store := newTestManager(t, staticDiscover(twoWANs()...))
	mux := newTestServer(m)

	// Unconfigured GET.
	rec := doJSON(t, mux, http.MethodGet, RoutePrefix+"/subscriptions/sub-1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET unconfigured = %d", rec.Code)
	}
	if decodeMap(t, rec)["configured"] != false {
		t.Fatalf("expected configured=false: %s", rec.Body.String())
	}

	// Invalid mode.
	rec = doJSON(t, mux, http.MethodPut, RoutePrefix+"/subscriptions/sub-1", map[string]any{
		"interface": "en0", "mode": "bogus",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT bad mode = %d, want 400", rec.Code)
	}
	// Unknown interface.
	rec = doJSON(t, mux, http.MethodPut, RoutePrefix+"/subscriptions/sub-1", map[string]any{
		"interface": "eth99", "mode": "preferred",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT unknown interface = %d, want 400", rec.Code)
	}
	// Unknown fallback interface.
	rec = doJSON(t, mux, http.MethodPut, RoutePrefix+"/subscriptions/sub-1", map[string]any{
		"interface": "en0", "mode": "fallback", "fallback": []string{"eth99"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT unknown fallback = %d, want 400", rec.Code)
	}

	// Valid PUT.
	rec = doJSON(t, mux, http.MethodPut, RoutePrefix+"/subscriptions/sub-1", map[string]any{
		"interface":            "en0",
		"mode":                 "fallback",
		"fallback":             []string{"en1"},
		"linkDownFastFailover": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT config = %d %s", rec.Code, rec.Body.String())
	}
	cfg := decodeMap(t, rec)["config"].(map[string]any)
	if cfg["interface"] != "en0" || cfg["mode"] != "fallback" || cfg["linkDownFastFailover"] != true {
		t.Fatalf("saved config = %v", cfg)
	}

	// GET reflects it.
	rec = doJSON(t, mux, http.MethodGet, RoutePrefix+"/subscriptions/sub-1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET config = %d", rec.Code)
	}
	body := decodeMap(t, rec)
	if body["configured"] != true {
		t.Fatalf("configured = %v, want true", body["configured"])
	}
	if body["config"].(map[string]any)["interface"] != "en0" {
		t.Fatalf("GET config payload = %s", rec.Body.String())
	}

	// Persisted in KV.
	raw, ok, err := store.GetKV(KVSubConfigsKey)
	if err != nil || !ok || !strings.Contains(raw, `"sub-1"`) {
		t.Fatalf("KV %s = %q ok=%v err=%v", KVSubConfigsKey, raw, ok, err)
	}

	// Check: bound interface up.
	rec = doJSON(t, mux, http.MethodPost, RoutePrefix+"/subscriptions/sub-1/check", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST check = %d %s", rec.Code, rec.Body.String())
	}
	chk := decodeMap(t, rec)
	if chk["available"] != true || chk["status"] != "up" || chk["interface"] != "en0" {
		t.Fatalf("check payload = %v", chk)
	}

	// Add a node preference for this subscription, then flip en0 down.
	if _, _, err := m.SetNodePreferred("sub-1", "node-a", "en1"); err != nil {
		t.Fatalf("SetNodePreferred: %v", err)
	}
	down := twoWANs()
	down[1].Up = false
	down[1].Running = false
	m.DiscoverFunc = staticDiscover(down...)

	rec = doJSON(t, mux, http.MethodPost, RoutePrefix+"/subscriptions/sub-1/check", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST check (down) = %d %s", rec.Code, rec.Body.String())
	}
	chk = decodeMap(t, rec)
	if chk["available"] != false || chk["status"] != "down" {
		t.Fatalf("check payload when down = %v", chk)
	}

	// Reset clears subscription config + node preferences.
	rec = doJSON(t, mux, http.MethodPost, RoutePrefix+"/subscriptions/sub-1/reset", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST reset = %d %s", rec.Code, rec.Body.String())
	}
	rst := decodeMap(t, rec)
	if rst["reset"] != true || rst["clearedNodePreferred"].(float64) != 1 {
		t.Fatalf("reset payload = %v", rst)
	}
	rec = doJSON(t, mux, http.MethodGet, RoutePrefix+"/subscriptions/sub-1", nil)
	if decodeMap(t, rec)["configured"] != false {
		t.Fatalf("config still present after reset: %s", rec.Body.String())
	}
	entries, _ := m.GetNodePreferred()
	if len(entries) != 0 {
		t.Fatalf("node preferred not cleared by reset: %+v", entries)
	}
	// Reset again reports nothing was reset.
	rec = doJSON(t, mux, http.MethodPost, RoutePrefix+"/subscriptions/sub-1/reset", nil)
	if decodeMap(t, rec)["reset"] != false {
		t.Fatalf("second reset payload = %s", rec.Body.String())
	}

	// Check on unbound subscription.
	rec = doJSON(t, mux, http.MethodPost, RoutePrefix+"/subscriptions/sub-1/check", nil)
	chk = decodeMap(t, rec)
	if chk["bound"] != false || chk["status"] != "unbound" {
		t.Fatalf("check unbound payload = %v", chk)
	}
}

func TestStartDetectsLinkDownAndStopsCleanly(t *testing.T) {
	var mu sync.Mutex
	up := true
	discover := func(ctx context.Context) (DiscoveryResult, error) {
		mu.Lock()
		state := up
		mu.Unlock()
		items := twoWANs()
		if !state {
			items[1].Up = false
			items[1].Running = false
		}
		return DiscoveryResult{Interfaces: items}, nil
	}
	m, _ := newTestManager(t, discover)
	m.PollInterval = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		m.Start(ctx)
		close(done)
	}()

	// Wait for initial refresh to observe both interfaces up.
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		ready := !m.refreshedAt.IsZero() && len(m.interfaces) == 2
		m.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("timed out waiting for initial discovery")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Flip en0 (index 1) down.
	mu.Lock()
	up = false
	mu.Unlock()

	deadline = time.Now().Add(2 * time.Second)
	var sawEvent bool
	for time.Now().Before(deadline) {
		st, err := m.GetStatus(context.Background())
		if err != nil {
			cancel()
			t.Fatalf("GetStatus: %v", err)
		}
		for _, ev := range st.RecentEvents {
			if ev.Interface == "en0" && ev.State == "down" && ev.At != "" {
				sawEvent = true
			}
		}
		if sawEvent {
			if st.Status != "degraded" {
				cancel()
				t.Fatalf("status = %q, want degraded", st.Status)
			}
			var en0 InterfaceStatus
			for _, it := range st.Interfaces {
				if it.Name == "en0" {
					en0 = it
				}
			}
			if en0.Healthy {
				cancel()
				t.Fatal("en0 reported healthy after link down")
			}
			if en0.LastChangeAt == "" {
				cancel()
				t.Fatal("en0 LastChangeAt empty after link down")
			}
			if len(en0.History) == 0 || en0.History[len(en0.History)-1].State != "down" {
				cancel()
				t.Fatalf("en0 history = %+v, want trailing down event", en0.History)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !sawEvent {
		cancel()
		t.Fatal("link down event was not recorded")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Start did not return after context cancellation")
	}
}

func TestHandlersRejectBadJSON(t *testing.T) {
	m, _ := newTestManager(t, staticDiscover(twoWANs()...))
	mux := newTestServer(m)

	req := httptest.NewRequest(http.MethodPut, RoutePrefix+"/nodes/preferred", strings.NewReader("{not json"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT bad json = %d, want 400", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPut, RoutePrefix+"/subscriptions/sub-1", strings.NewReader("{not json"))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT subscription bad json = %d, want 400", rec.Code)
	}
}
