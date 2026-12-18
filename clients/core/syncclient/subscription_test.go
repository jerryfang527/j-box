package syncclient_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"jbox/clients/core/configgen"
	"jbox/clients/core/syncclient"
	"jbox/internal/collector"
	"jbox/internal/engine"
	"jbox/internal/storage"
)

const clashYAML = `mixed-port: 7890
proxies:
  - name: "HK-01"
    type: trojan
    server: hk.example.com
    port: 443
    password: pw1
    sni: hk.example.com
  - name: "JP-01"
    type: vless
    server: jp.example.com
    port: 443
    uuid: 11111111-2222-4333-8444-555555555555
    tls: true
    network: ws
    ws-opts:
      path: /ray
`

var base64Links = "trojan://pw@tk.example.com:443?security=tls&sni=tk.example.com#TK-01\n" +
	"ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:secret")) + "@1.2.3.4:8388#SS-01\n"

// subscriptionServer serves `body` and records the User-Agent / proxy hits.
type subscriptionServer struct {
	*httptest.Server
	body   string
	info   string
	status int

	mu       sync.Mutex
	seenUA   []string
	seenPath []string
}

func newSubscriptionServer(body, userinfo string) *subscriptionServer {
	s := &subscriptionServer{body: body, info: userinfo, status: http.StatusOK}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.seenUA = append(s.seenUA, r.Header.Get("User-Agent"))
		s.seenPath = append(s.seenPath, r.URL.Path)
		s.mu.Unlock()
		if s.status != http.StatusOK {
			http.Error(w, "boom", s.status)
			return
		}
		if s.info != "" {
			w.Header().Set("Subscription-Userinfo", s.info)
		}
		_, _ = w.Write([]byte(s.body))
	}))
	return s
}

func (s *subscriptionServer) userAgents() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.seenUA...)
}

// testBundle assembles a ClientSyncBundle without relying on private fields.
func testBundle(profile engine.Profile, subs []storage.Subscription, nodes []storage.Node, sel map[string]string) *collector.ClientSyncBundle {
	return &collector.ClientSyncBundle{
		SchemaVersion: 1,
		RouterID:      syncclient.StandaloneRouterID,
		RouterName:    "standalone-test",
		Profile:       profile,
		Selections:    sel,
		Subscriptions: subs,
		Nodes:         nodes,
		Groups:        []storage.Group{},
	}
}

func TestParseSubscriptionUserinfo(t *testing.T) {
	info, ok := syncclient.ParseSubscriptionUserinfo("upload=1234; download=5678; total=10240; expire=1767225600")
	if !ok {
		t.Fatal("expected header to parse")
	}
	want := syncclient.SubscriptionUserInfo{Upload: 1234, Download: 5678, Total: 10240, Expire: 1767225600}
	if info != want {
		t.Fatalf("info = %+v, want %+v", info, want)
	}
	if _, ok := syncclient.ParseSubscriptionUserinfo(""); ok {
		t.Fatal("empty header must not parse")
	}
	if _, ok := syncclient.ParseSubscriptionUserinfo("upload=abc; junk"); ok {
		t.Fatal("header without numeric fields must not parse")
	}
	partial, ok := syncclient.ParseSubscriptionUserinfo("download = 5 , expire=9")
	if !ok || partial.Download != 5 || partial.Expire != 9 || partial.Upload != 0 {
		t.Fatalf("partial header parsed as %+v (ok=%v)", partial, ok)
	}
}

func TestImportSubscriptionURL(t *testing.T) {
	srv := newSubscriptionServer(clashYAML, "upload=100; download=200; total=1000; expire=1893456000")
	defer srv.Close()

	bundle, err := syncclient.ImportSubscriptionURL(context.Background(), "  我的机场  ", srv.URL+"/sub?token=x", "")
	if err != nil {
		t.Fatalf("ImportSubscriptionURL: %v", err)
	}
	if bundle.RouterID != "standalone" || bundle.RouterName != "我的机场" {
		t.Errorf("router = %q/%q", bundle.RouterID, bundle.RouterName)
	}
	if len(bundle.Subscriptions) != 1 {
		t.Fatalf("Subscriptions len = %d, want 1", len(bundle.Subscriptions))
	}
	sub := bundle.Subscriptions[0]
	if !sub.Enabled || sub.URL == "" || sub.NodeCount != 2 || sub.UpdatedAt == "" || sub.LastError != "" {
		t.Errorf("subscription not populated: %+v", sub)
	}
	if sub.AutoUpdate.Enabled {
		t.Errorf("AutoUpdate must default to off")
	}
	usage, ok := syncclient.SubscriptionUsage(sub)
	if !ok || usage.Upload != 100 || usage.Download != 200 || usage.Total != 1000 || usage.Expire != 1893456000 {
		t.Errorf("usage = %+v (present=%v)", usage, ok)
	}
	if len(bundle.Nodes) != 2 || bundle.Nodes[0].Name != "HK-01" || bundle.Nodes[0].Tag != "HK-01" {
		t.Fatalf("nodes = %+v", bundle.Nodes)
	}
	for _, n := range bundle.Nodes {
		if n.SubID != sub.ID || n.ID == "" {
			t.Errorf("node %+v not attached to its subscription", n)
		}
	}
	if len(srv.userAgents()) == 0 || !strings.Contains(srv.userAgents()[0], "clash.meta") {
		t.Errorf("fetch User-Agent = %v", srv.userAgents())
	}
	if bundle.Profile.MixedPort != engine.DefaultProfile().MixedPort || len(bundle.Profile.Routing.Policies) == 0 {
		t.Errorf("profile must be engine.DefaultProfile()")
	}

	// The standalone bundle must render runnable configs for both kernels.
	for _, kernel := range []string{configgen.KernelSingBox, configgen.KernelMihomo} {
		_, content, err := configgen.BuildClientConfig(bundle, configgen.BuildOptions{Kernel: kernel, ProxyMode: configgen.ModeSysProxy})
		if err != nil {
			t.Fatalf("BuildClientConfig(%s): %v", kernel, err)
		}
		if !strings.Contains(content, "HK-01") || !strings.Contains(content, "JP-01") {
			t.Errorf("BuildClientConfig(%s) missing imported nodes", kernel)
		}
	}
}

func TestImportSubscriptionURL_Base64AndDefaultName(t *testing.T) {
	srv := newSubscriptionServer(base64.StdEncoding.EncodeToString([]byte(base64Links)), "")
	defer srv.Close()

	bundle, err := syncclient.ImportSubscriptionURL(context.Background(), "", srv.URL, "")
	if err != nil {
		t.Fatalf("ImportSubscriptionURL: %v", err)
	}
	if len(bundle.Nodes) != 2 {
		t.Fatalf("nodes = %+v", bundle.Nodes)
	}
	if bundle.Nodes[0].Protocol != "trojan" || bundle.Nodes[0].Server != "tk.example.com" {
		t.Errorf("trojan node = %+v", bundle.Nodes[0])
	}
	if bundle.Nodes[1].Protocol != "ss" || bundle.Nodes[1].Port != 8388 || bundle.Nodes[1].Name != "SS-01" {
		t.Errorf("ss node = %+v", bundle.Nodes[1])
	}
	if _, ok := syncclient.SubscriptionUsage(bundle.Subscriptions[0]); ok {
		t.Errorf("no quota header means no usage")
	}
	if bundle.Subscriptions[0].Name == "" || bundle.RouterName == "" {
		t.Errorf("name must default to the host: %+v", bundle.Subscriptions[0])
	}
}

func TestImportSubscriptionURL_ThroughProxy(t *testing.T) {
	upstream := newSubscriptionServer(clashYAML, "")
	defer upstream.Close()

	// A plain HTTP proxy: it receives the absolute-URI GET for an http://
	// subscription and answers it itself.
	var hitsMu sync.Mutex
	hits := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.IsAbs() || r.URL.Host == "" {
			http.Error(w, "not a proxy request", http.StatusBadGateway)
			return
		}
		hitsMu.Lock()
		hits++
		hitsMu.Unlock()
		_, _ = w.Write([]byte(base64Links))
	}))
	defer proxy.Close()

	bundle, err := syncclient.ImportSubscriptionURL(context.Background(), "via-proxy", upstream.URL+"/sub", proxy.URL)
	if err != nil {
		t.Fatalf("ImportSubscriptionURL through proxy: %v", err)
	}
	hitsMu.Lock()
	defer hitsMu.Unlock()
	if hits != 1 || len(upstream.userAgents()) != 0 {
		t.Fatalf("proxy hits = %d, direct upstream hits = %d", hits, len(upstream.userAgents()))
	}
	if len(bundle.Nodes) != 2 {
		t.Fatalf("nodes = %+v", bundle.Nodes)
	}
}

func TestImportSubscriptionURL_Errors(t *testing.T) {
	ctx := context.Background()
	for _, raw := range []string{"", "ftp://example.com/sub", "file:///etc/passwd", "http://"} {
		if _, err := syncclient.ImportSubscriptionURL(ctx, "x", raw, ""); err == nil {
			t.Errorf("expected error for URL %q", raw)
		}
	}
	srv := newSubscriptionServer(clashYAML, "")
	defer srv.Close()
	if _, err := syncclient.ImportSubscriptionURL(ctx, "x", srv.URL, "socks4://127.0.0.1:1"); err == nil {
		t.Error("expected error for unsupported proxy scheme")
	}
	if _, err := syncclient.ImportSubscriptionURL(ctx, "x", srv.URL, "://bad"); err == nil {
		t.Error("expected error for malformed proxy URL")
	}

	broken := newSubscriptionServer(clashYAML, "")
	broken.status = http.StatusForbidden
	defer broken.Close()
	if _, err := syncclient.ImportSubscriptionURL(ctx, "x", broken.URL, ""); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("HTTP 403 error = %v", err)
	}

	garbage := newSubscriptionServer("this is not a subscription", "")
	defer garbage.Close()
	if _, err := syncclient.ImportSubscriptionURL(ctx, "x", garbage.URL, ""); err == nil {
		t.Error("expected parse error for non-subscription body")
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := syncclient.ImportSubscriptionURL(canceled, "x", srv.URL, ""); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled context error = %v", err)
	}
}

func TestImportRawNodes(t *testing.T) {
	bundle, err := syncclient.ImportRawNodes("  ", base64Links)
	if err != nil {
		t.Fatalf("ImportRawNodes: %v", err)
	}
	if bundle.Subscriptions[0].Name != "手动导入" || bundle.Subscriptions[0].URL != "" {
		t.Errorf("raw-node subscription = %+v", bundle.Subscriptions[0])
	}
	if bundle.RouterID != "standalone" || len(bundle.Nodes) != 2 {
		t.Fatalf("bundle = %+v", bundle)
	}
	for _, n := range bundle.Nodes {
		if n.Name == "" || n.Name != n.Tag || n.SubID != bundle.Subscriptions[0].ID {
			t.Errorf("node not normalised: %+v", n)
		}
	}

	yamlBundle, err := syncclient.ImportRawNodes("clash", clashYAML)
	if err != nil || len(yamlBundle.Nodes) != 2 {
		t.Fatalf("Clash YAML import: bundle=%+v err=%v", yamlBundle, err)
	}
	if _, err := syncclient.ImportRawNodes("x", "   "); err == nil {
		t.Error("expected error for empty content")
	}
	if _, err := syncclient.ImportRawNodes("x", "hello world\nnot a link"); err == nil {
		t.Error("expected error for unparseable content")
	}

	// configapi already de-duplicates identical tags ("SAME", "SAME (2)"),
	// so both nodes survive configgen's duplicate check.
	dup := "trojan://a@one.example.com:443#SAME\ntrojan://b@two.example.com:443#SAME\n"
	dupBundle, err := syncclient.ImportRawNodes("dup", dup)
	if err != nil {
		t.Fatalf("ImportRawNodes(dup): %v", err)
	}
	if len(dupBundle.Nodes) != 2 || dupBundle.Nodes[0].Tag == dupBundle.Nodes[1].Tag {
		t.Fatalf("duplicate tags not de-duplicated: %+v", dupBundle.Nodes)
	}
	sane, skipped := configgen.SanitizeBundleNodes(dupBundle)
	if len(sane.Nodes) != 2 || len(skipped) != 0 {
		t.Errorf("a de-duplicated node is still skipped by configgen: sane=%d skipped=%+v", len(sane.Nodes), skipped)
	}
}

// buildRefreshBundle returns a standalone bundle with one refreshable
// subscription, one manual node, a custom rule profile and a selection.
func buildRefreshBundle(t *testing.T, subURL string) storage.Subscription {
	t.Helper()
	return storage.Subscription{ID: "sub-a", Name: "机场A", URL: subURL, Enabled: true}
}

func TestRefreshLocalSubscriptions(t *testing.T) {
	good := newSubscriptionServer("trojan://pw@new.example.com:443#NEW-01\n", "upload=1; download=2; total=3; expire=4")
	defer good.Close()
	bad := newSubscriptionServer(clashYAML, "")
	bad.status = http.StatusInternalServerError
	defer bad.Close()

	subA := buildRefreshBundle(t, good.URL)
	subB := storage.Subscription{ID: "sub-b", Name: "机场B", URL: bad.URL, Enabled: true}
	oldA := storage.Node{ID: "old-a", SubID: "sub-a", Name: "OLD-A", Tag: "OLD-A", Protocol: "trojan", Server: "old.example.com", Port: 443,
		Extra: map[string]any{"password": "p", "tls": true}}
	oldB := storage.Node{ID: "old-b", SubID: "sub-b", Name: "OLD-B", Tag: "OLD-B", Protocol: "ss", Server: "1.1.1.1", Port: 8388,
		Extra: map[string]any{"cipher": "aes-128-gcm", "password": "p"}}
	manual := storage.Node{ID: "manual", SubID: "", Name: "手动节点", Tag: "手动节点", Protocol: "trojan", Server: "m.example.com", Port: 443,
		Extra: map[string]any{"password": "p", "tls": true}}
	profile := engine.DefaultProfile()
	profile.MixedPort = 12345

	b := testBundle(profile, []storage.Subscription{subA, subB}, []storage.Node{oldA, oldB, manual},
		map[string]string{"Google": "OLD-A"})
	b.Subscriptions[0].Meta = map[string]any{"keep": "me"}

	out, report, err := syncclient.RefreshLocalSubscriptions(context.Background(), b, "", "")
	if err != nil {
		t.Fatalf("RefreshLocalSubscriptions: %v", err)
	}
	if report.UpdatedSubs != 1 || report.FailedSubs != 1 || report.RefreshedNodes != 1 || report.TotalNodes != 3 {
		t.Errorf("report = %+v", report)
	}
	if msg, ok := report.Errors["机场B"]; !ok || !strings.Contains(msg, "500") {
		t.Errorf("Errors = %+v", report.Errors)
	}

	// Unchanged: profile, selections, other subscriptions' nodes, manual nodes.
	if out.Profile.MixedPort != 12345 || out.Profile.Routing.Policies == nil {
		t.Errorf("profile altered: %+v", out.Profile)
	}
	if out.Selections["Google"] != "OLD-A" {
		t.Errorf("selections altered: %+v", out.Selections)
	}
	if out.Subscriptions[0].Meta["keep"] != "me" {
		t.Errorf("subscription meta lost: %+v", out.Subscriptions[0].Meta)
	}
	if len(out.Subscriptions) != 2 || out.Subscriptions[1].LastError == "" {
		t.Errorf("failed subscription must carry LastError: %+v", out.Subscriptions)
	}
	if out.Subscriptions[1].NodeCount != 0 || out.Subscriptions[1].UpdatedAt != "" {
		t.Errorf("failed subscription must keep its previous state: %+v", out.Subscriptions[1])
	}

	// Updated subscription: new nodes, quota and timestamp.
	sub := out.Subscriptions[0]
	if sub.NodeCount != 1 || sub.LastError != "" || sub.UpdatedAt == "" {
		t.Errorf("updated subscription = %+v", sub)
	}
	usage, ok := syncclient.SubscriptionUsage(sub)
	if !ok || usage.Total != 3 || usage.Expire != 4 {
		t.Errorf("usage = %+v (present=%v)", usage, ok)
	}
	tags := map[string]string{}
	for _, n := range out.Nodes {
		tags[n.Tag] = n.SubID
	}
	if tags["NEW-01"] != "sub-a" || tags["OLD-B"] != "sub-b" || tags["手动节点"] != "" {
		t.Errorf("nodes = %v", tags)
	}
	if _, has := tags["OLD-A"]; has {
		t.Errorf("stale node OLD-A must be replaced: %v", tags)
	}

	// The input bundle is never mutated.
	if len(b.Nodes) != 3 || b.Nodes[0].Tag != "OLD-A" || b.Subscriptions[0].UpdatedAt != "" || b.Subscriptions[1].LastError != "" {
		t.Errorf("input bundle mutated: %+v", b)
	}

	// A refreshed bundle still renders for both kernels.
	for _, kernel := range []string{configgen.KernelSingBox, configgen.KernelMihomo} {
		if _, content, err := configgen.BuildClientConfig(out, configgen.BuildOptions{Kernel: kernel}); err != nil || !strings.Contains(content, "NEW-01") {
			t.Errorf("BuildClientConfig(%s) after refresh: err=%v", kernel, err)
		}
	}
}

func TestRefreshLocalSubscriptions_SingleSubAndErrors(t *testing.T) {
	good := newSubscriptionServer("trojan://pw@new.example.com:443#NEW-01\n", "")
	defer good.Close()
	bad := newSubscriptionServer(clashYAML, "")
	bad.status = http.StatusNotFound
	defer bad.Close()

	subA := buildRefreshBundle(t, good.URL)
	subB := storage.Subscription{ID: "sub-b", Name: "机场B", URL: bad.URL, Enabled: true}
	disabled := storage.Subscription{ID: "sub-off", Name: "停用", URL: bad.URL, Enabled: false}
	rawOnly := storage.Subscription{ID: "sub-raw", Name: "手动导入", Enabled: true}
	b := testBundle(engine.DefaultProfile(), []storage.Subscription{subA, subB, disabled, rawOnly},
		[]storage.Node{{ID: "n1", SubID: "sub-b", Name: "KEEP", Tag: "KEEP", Protocol: "ss", Server: "1.1.1.1", Port: 8388,
			Extra: map[string]any{"cipher": "aes-128-gcm", "password": "p"}}}, nil)

	// Only the named subscription is refreshed.
	out, report, err := syncclient.RefreshLocalSubscriptions(context.Background(), b, "sub-a", "")
	if err != nil {
		t.Fatalf("refresh sub-a: %v", err)
	}
	if report.UpdatedSubs != 1 || report.FailedSubs != 0 {
		t.Fatalf("report = %+v", report)
	}
	if out.Subscriptions[1].LastError != "" || out.Subscriptions[1].NodeCount != 0 {
		t.Errorf("sub-b must be untouched when sub-a is targeted: %+v", out.Subscriptions[1])
	}
	for _, n := range out.Nodes {
		if n.Tag != "KEEP" && n.Tag != "NEW-01" {
			t.Errorf("unexpected node %+v", n)
		}
	}

	// Refreshing everything: disabled and URL-less subscriptions are skipped.
	out, report, err = syncclient.RefreshLocalSubscriptions(context.Background(), b, "", "")
	if err != nil {
		t.Fatalf("refresh all: %v", err)
	}
	if report.UpdatedSubs != 1 || report.FailedSubs != 1 {
		t.Fatalf("report = %+v", report)
	}
	if len(out.Subscriptions) != 4 {
		t.Errorf("subscriptions = %+v", out.Subscriptions)
	}

	if _, _, err := syncclient.RefreshLocalSubscriptions(context.Background(), b, "nope", ""); !errors.Is(err, syncclient.ErrSubscriptionNotFound) {
		t.Errorf("unknown subID error = %v", err)
	}
	if _, _, err := syncclient.RefreshLocalSubscriptions(context.Background(), b, "sub-raw", ""); err == nil {
		t.Error("URL-less subscription must report an error")
	}
	if _, _, err := syncclient.RefreshLocalSubscriptions(context.Background(), nil, "", ""); err == nil {
		t.Error("nil bundle must report an error")
	}

	urlLess := testBundle(engine.DefaultProfile(), []storage.Subscription{rawOnly}, nil, nil)
	if _, _, err := syncclient.RefreshLocalSubscriptions(context.Background(), urlLess, "", ""); !errors.Is(err, syncclient.ErrNoRefreshableSubscriptions) {
		t.Errorf("no refreshable subscriptions error = %v", err)
	}
}

func TestRefreshLocalSubscriptions_PreservesTagOfManualNode(t *testing.T) {
	// The refreshed feed contains a tag equal to a manual node's tag; the
	// manual node keeps its name and the imported one is suffixed.
	srv := newSubscriptionServer("trojan://pw@x.example.com:443#手动节点\n", "")
	defer srv.Close()
	manual := storage.Node{ID: "manual", Name: "手动节点", Tag: "手动节点", Protocol: "trojan", Server: "m.example.com", Port: 443,
		Extra: map[string]any{"password": "p", "tls": true}}
	b := testBundle(engine.DefaultProfile(), []storage.Subscription{buildRefreshBundle(t, srv.URL)}, []storage.Node{manual}, nil)

	out, report, err := syncclient.RefreshLocalSubscriptions(context.Background(), b, "", "")
	if err != nil || report.UpdatedSubs != 1 {
		t.Fatalf("refresh: err=%v report=%+v", err, report)
	}
	seen := map[string]bool{}
	for _, n := range out.Nodes {
		seen[n.Tag+"/"+n.SubID] = true
	}
	if !seen["手动节点/"] || !seen["手动节点 #2/"+out.Subscriptions[0].ID] {
		t.Errorf("tags = %v", seen)
	}
}

func TestMergeSubscriptionIntoBundle(t *testing.T) {
	srv := newSubscriptionServer(clashYAML, "")
	defer srv.Close()
	first, err := syncclient.ImportSubscriptionURL(context.Background(), "A", srv.URL, "")
	if err != nil {
		t.Fatalf("import A: %v", err)
	}
	second := newSubscriptionServer(base64Links, "")
	defer second.Close()
	b, err := syncclient.ImportSubscriptionURL(context.Background(), "B", second.URL, "")
	if err != nil {
		t.Fatalf("import B: %v", err)
	}
	merged, err := syncclient.MergeSubscriptionIntoBundle(first, b.Subscriptions[0], b.Nodes)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if len(merged.Subscriptions) != 2 || len(merged.Nodes) != 4 {
		t.Fatalf("merged = %d subs / %d nodes", len(merged.Subscriptions), len(merged.Nodes))
	}
	if len(first.Subscriptions) != 1 || len(first.Nodes) != 2 {
		t.Errorf("input bundle mutated: %d subs / %d nodes", len(first.Subscriptions), len(first.Nodes))
	}

	// Both subscriptions now refresh in place.
	out, report, err := syncclient.RefreshLocalSubscriptions(context.Background(), merged, "", "")
	if err != nil || report.UpdatedSubs != 2 || report.TotalNodes != 4 {
		t.Fatalf("refresh merged: err=%v report=%+v", err, report)
	}
	if out.Subscriptions[0].Name != "A" || out.Subscriptions[1].Name != "B" {
		t.Errorf("subscriptions = %+v", out.Subscriptions)
	}
	// Re-importing the same URL replaces instead of duplicating.
	again, err := syncclient.ImportSubscriptionURL(context.Background(), "A2", srv.URL, "")
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}
	replaced, err := syncclient.MergeSubscriptionIntoBundle(merged, again.Subscriptions[0], again.Nodes)
	if err != nil || len(replaced.Subscriptions) != 2 || len(replaced.Nodes) != 4 {
		t.Fatalf("replace by URL: err=%v subs=%d nodes=%d", err, len(replaced.Subscriptions), len(replaced.Nodes))
	}
	if _, err := syncclient.MergeSubscriptionIntoBundle(nil, again.Subscriptions[0], again.Nodes); err == nil {
		t.Error("nil bundle must be rejected")
	}
	if _, err := syncclient.MergeSubscriptionIntoBundle(merged, storage.Subscription{Name: "x"}, nil); err == nil {
		t.Error("subscription without ID must be rejected")
	}
}
