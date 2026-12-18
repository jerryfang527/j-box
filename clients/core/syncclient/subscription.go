package syncclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"jbox/internal/collector"
	"jbox/internal/configapi"
	"jbox/internal/engine"
	"jbox/internal/storage"
)

// StandaloneRouterID tags a ClientSyncBundle built from locally imported
// subscriptions / pasted nodes (no paired J-Box server).
const StandaloneRouterID = "standalone"

// subscriptionFetchUA is sent on every subscription fetch. Airports key the
// payload format off the User-Agent; "clash.meta" is the most widely
// recognised token and yields Clash YAML (the richest format). Feeds that
// answer with Base64 share links are handled equally by the parser.
const subscriptionFetchUA = "clash.meta"

// maxSubscriptionBytes caps a subscription body at 16 MiB.
const maxSubscriptionBytes = 16 << 20

var (
	// ErrSubscriptionNotFound is returned by RefreshLocalSubscriptions when
	// subID does not match any subscription in the bundle.
	ErrSubscriptionNotFound = errors.New("syncclient: subscription not found in bundle")
	// ErrNoRefreshableSubscriptions is returned when the bundle holds no
	// enabled subscription carrying a URL.
	ErrNoRefreshableSubscriptions = errors.New("syncclient: no enabled subscription with a URL to refresh")
)

// SubscriptionUserInfo is the traffic quota advertised by an airport in the
// `Subscription-Userinfo` response header. Byte counts and the Unix-seconds
// expiry are 0 when the header omits them.
type SubscriptionUserInfo struct {
	Upload   int64 `json:"upload"`
	Download int64 `json:"download"`
	Total    int64 `json:"total"`
	Expire   int64 `json:"expire"`
}

// SubscriptionUsage returns the quota stored on a subscription by
// ImportSubscriptionURL / RefreshLocalSubscriptions, and whether any quota
// field was present. Values live in Subscription.Meta because storage.
// Subscription has no dedicated traffic columns.
func SubscriptionUsage(sub storage.Subscription) (SubscriptionUserInfo, bool) {
	if len(sub.Meta) == 0 {
		return SubscriptionUserInfo{}, false
	}
	info := SubscriptionUserInfo{
		Upload:   metaInt(sub.Meta, "upload"),
		Download: metaInt(sub.Meta, "download"),
		Total:    metaInt(sub.Meta, "total"),
		Expire:   metaInt(sub.Meta, "expire"),
	}
	present, _ := sub.Meta["userinfoPresent"].(bool)
	return info, present || info.Upload != 0 || info.Download != 0 || info.Total != 0 || info.Expire != 0
}

func metaInt(m map[string]any, key string) int64 {
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n
	}
	return 0
}

// ParseSubscriptionUserinfo parses `upload=...; download=...; total=...;
// expire=...` (the Clash `Subscription-Userinfo` header). It tolerates
// missing fields, surrounding whitespace and either `;` or `,` separators.
func ParseSubscriptionUserinfo(raw string) (SubscriptionUserInfo, bool) {
	var info SubscriptionUserInfo
	found := false
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == ',' }) {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil || n < 0 {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "upload":
			info.Upload, found = n, true
		case "download":
			info.Download, found = n, true
		case "total":
			info.Total, found = n, true
		case "expire":
			info.Expire, found = n, true
		}
	}
	return info, found
}

// ValidateSubscriptionURL checks that rawURL is an absolute http/https URL.
func ValidateSubscriptionURL(rawURL string) (*url.URL, error) {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return nil, errors.New("订阅地址为空")
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("订阅地址无效: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("订阅地址仅支持 http/https，当前为 %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, errors.New("订阅地址缺少主机名")
	}
	return u, nil
}

// newSubscriptionHTTPClient builds the fetch client. An empty proxyURL means
// a direct connection (environment proxies are deliberately ignored); a
// non-empty proxyURL (http/https/socks5) routes the fetch through it so a
// blocked subscription can be pulled once the client itself has a working
// proxy, e.g. http://127.0.0.1:7890.
func newSubscriptionHTTPClient(proxyURL string) (*http.Client, error) {
	transport := &http.Transport{
		Proxy:               nil,
		DisableKeepAlives:   true,
		TLSHandshakeTimeout: 15 * time.Second,
		MaxIdleConns:        1,
	}
	if p := strings.TrimSpace(proxyURL); p != "" {
		pu, err := url.Parse(p)
		if err != nil {
			return nil, fmt.Errorf("代理地址无效: %w", err)
		}
		switch pu.Scheme {
		case "http", "https", "socks5", "socks5h":
		default:
			return nil, fmt.Errorf("代理地址仅支持 http/https/socks5，当前为 %q", pu.Scheme)
		}
		if pu.Hostname() == "" {
			return nil, errors.New("代理地址缺少主机名")
		}
		transport.Proxy = http.ProxyURL(pu)
	}
	return &http.Client{Timeout: 45 * time.Second, Transport: transport}, nil
}

// fetchSubscription downloads a subscription and returns its body together
// with the raw Subscription-Userinfo header (empty when absent).
func fetchSubscription(ctx context.Context, rawURL, proxyURL string) (body []byte, userinfo string, err error) {
	u, err := ValidateSubscriptionURL(rawURL)
	if err != nil {
		return nil, "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client, err := newSubscriptionHTTPClient(proxyURL)
	if err != nil {
		return nil, "", err
	}
	defer client.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("创建订阅请求失败: %w", err)
	}
	req.Header.Set("User-Agent", subscriptionFetchUA)
	req.Header.Set("Accept", "*/*")

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("拉取订阅失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("拉取订阅失败: HTTP %d", resp.StatusCode)
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxSubscriptionBytes))
	if err != nil {
		return nil, "", fmt.Errorf("读取订阅内容失败: %w", err)
	}
	return body, resp.Header.Get("Subscription-Userinfo"), nil
}

// applyUserInfo stores the parsed quota header on the subscription's Meta
// under the upload / download / total / expire keys.
func applyUserInfo(sub *storage.Subscription, header string) {
	if strings.TrimSpace(header) == "" {
		return
	}
	info, ok := ParseSubscriptionUserinfo(header)
	if !ok {
		return
	}
	if sub.Meta == nil {
		sub.Meta = map[string]any{}
	}
	sub.Meta["upload"] = info.Upload
	sub.Meta["download"] = info.Download
	sub.Meta["total"] = info.Total
	sub.Meta["expire"] = info.Expire
}

// parseSubscriptionNodes runs the shared configapi parser and normalises the
// result for client bundles: Name mirrors Tag (configgen rejects nodes with
// an empty Name), Subscription carries the display name, and tags that
// collide with `taken` get a numeric suffix so no node is dropped later as a
// duplicate. When the subscription carries rename options they are applied
// first, exactly as the router does on refresh.
func parseSubscriptionNodes(sub storage.Subscription, raw string, taken map[string]bool) ([]storage.Node, error) {
	parsed, err := configapi.ParseSubscriptionContent(sub.ID, raw)
	if err != nil {
		return nil, err
	}
	kept, _, _ := configapi.ApplyRenameOptions(sub.Name, parsed, sub.RenameOptions)
	if len(kept) == 0 {
		return nil, errors.New("订阅内容中没有可用节点")
	}
	out := make([]storage.Node, 0, len(kept))
	for _, n := range kept {
		n.SubID = sub.ID
		n.Tag = strings.TrimSpace(n.Tag)
		if n.Tag == "" {
			n.Tag = strings.TrimSpace(n.Server)
		}
		base := n.Tag
		for i := 2; taken[n.Tag]; i++ {
			n.Tag = fmt.Sprintf("%s #%d", base, i)
		}
		taken[n.Tag] = true
		n.Name = n.Tag
		if n.ID == "" {
			n.ID = uuid.NewString()
		}
		out = append(out, n)
	}
	return out, nil
}

// takenNodeTags collects the tags already used by every node in the bundle.
func takenNodeTags(nodes []storage.Node) map[string]bool {
	taken := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if t := strings.TrimSpace(n.Tag); t != "" {
			taken[t] = true
		}
	}
	return taken
}

// newStandaloneBundle assembles a standard client bundle around one
// subscription and its nodes.
func newStandaloneBundle(name string, sub storage.Subscription, nodes []storage.Node) *collector.ClientSyncBundle {
	return &collector.ClientSyncBundle{
		SchemaVersion: 1,
		ExportedAt:    time.Now().UTC().Format(time.RFC3339),
		RouterID:      StandaloneRouterID,
		RouterName:    name,
		Profile:       engine.DefaultProfile(),
		Selections:    map[string]string{},
		Subscriptions: []storage.Subscription{sub},
		Nodes:         nodes,
		Groups:        []storage.Group{},
	}
}

// cleanSubscriptionName normalises a user-supplied subscription name.
func cleanSubscriptionName(name, fallback string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return fallback
	}
	return n
}

// ImportSubscriptionURL downloads an airport subscription and returns a
// standalone ClientSyncBundle (RouterID "standalone", engine.DefaultProfile,
// one storage.Subscription carrying its traffic quota / expiry) ready for
// configgen.BuildClientConfig. proxyURL is optional; when set (for example
// "http://127.0.0.1:7890") the download goes through that proxy.
func ImportSubscriptionURL(ctx context.Context, name, rawURL, proxyURL string) (*collector.ClientSyncBundle, error) {
	body, userinfo, err := fetchSubscription(ctx, rawURL, proxyURL)
	if err != nil {
		return nil, err
	}
	u, err := ValidateSubscriptionURL(rawURL)
	if err != nil {
		return nil, err
	}
	sub := storage.Subscription{
		ID:      uuid.NewString(),
		Name:    cleanSubscriptionName(name, u.Hostname()),
		URL:     u.String(),
		Enabled: true,
	}
	applyUserInfo(&sub, userinfo)
	nodes, err := parseSubscriptionNodes(sub, string(body), map[string]bool{})
	if err != nil {
		return nil, fmt.Errorf("订阅 %q 解析失败: %w", sub.Name, err)
	}
	sub.NodeCount = len(nodes)
	sub.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return newStandaloneBundle(sub.Name, sub, nodes), nil
}

// ImportRawNodes builds a standalone ClientSyncBundle from pasted text:
// node share links (one per line), a Base64-encoded link list, a Clash YAML
// config or a sing-box JSON config — anything configapi's parser accepts.
// The resulting subscription has no URL, so RefreshLocalSubscriptions skips
// it.
func ImportRawNodes(name, rawContent string) (*collector.ClientSyncBundle, error) {
	if strings.TrimSpace(rawContent) == "" {
		return nil, errors.New("节点内容为空")
	}
	sub := storage.Subscription{
		ID:      uuid.NewString(),
		Name:    cleanSubscriptionName(name, "手动导入"),
		Enabled: true,
	}
	nodes, err := parseSubscriptionNodes(sub, rawContent, map[string]bool{})
	if err != nil {
		return nil, fmt.Errorf("节点内容解析失败: %w", err)
	}
	sub.NodeCount = len(nodes)
	sub.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return newStandaloneBundle(sub.Name, sub, nodes), nil
}

// MergeSubscriptionIntoBundle adds a subscription and its nodes to an
// existing bundle without touching its profile, groups, selections or other
// nodes. A subscription with the same ID or URL is replaced. The input bundle
// is not mutated; the merged bundle is returned.
func MergeSubscriptionIntoBundle(bundle *collector.ClientSyncBundle, sub storage.Subscription, nodes []storage.Node) (*collector.ClientSyncBundle, error) {
	if bundle == nil {
		return nil, errors.New("syncclient: nil bundle")
	}
	if strings.TrimSpace(sub.ID) == "" {
		return nil, errors.New("syncclient: subscription id is required")
	}
	out := cloneBundleShallow(bundle)
	// Drop the subscription being replaced (same ID or same URL) together
	// with its nodes.
	subs := make([]storage.Subscription, 0, len(out.Subscriptions)+1)
	replaced := map[string]bool{sub.ID: true}
	for _, s := range out.Subscriptions {
		if sub.URL != "" && s.URL == sub.URL {
			replaced[s.ID] = true
			continue
		}
		if s.ID == sub.ID {
			continue
		}
		subs = append(subs, s)
	}
	out.Subscriptions = append(subs, sub)

	taken := map[string]bool{}
	keptNodes := make([]storage.Node, 0, len(out.Nodes)+len(nodes))
	for _, n := range out.Nodes {
		if replaced[n.SubID] {
			continue
		}
		keptNodes = append(keptNodes, n)
		if t := strings.TrimSpace(n.Tag); t != "" {
			taken[t] = true
		}
	}
	for _, n := range nodes {
		base := n.Tag
		for i := 2; taken[n.Tag]; i++ {
			n.Tag = fmt.Sprintf("%s #%d", base, i)
		}
		n.Name = n.Tag
		n.SubID = sub.ID
		n.Subscription = sub.Name
		taken[n.Tag] = true
		keptNodes = append(keptNodes, n)
	}
	out.Nodes = keptNodes
	if out.RouterID == "" {
		out.RouterID = StandaloneRouterID
	}
	return out, nil
}

// LocalRefreshReport summarises a client-side subscription refresh.
type LocalRefreshReport struct {
	// UpdatedSubs / FailedSubs count subscriptions per outcome.
	UpdatedSubs int `json:"updatedSubs"`
	FailedSubs  int `json:"failedSubs"`
	// TotalNodes is the node count of the returned bundle after the refresh;
	// RefreshedNodes counts only the nodes pulled by the updated subscriptions.
	TotalNodes     int               `json:"totalNodes"`
	RefreshedNodes int               `json:"refreshedNodes"`
	Errors         map[string]string `json:"errors,omitempty"`
}

// cloneBundleShallow copies a bundle and its top-level slices/maps so callers
// can replace entries without mutating the original. Nested maps (Profile
// policies, node Extra) are shared, never written.
func cloneBundleShallow(b *collector.ClientSyncBundle) *collector.ClientSyncBundle {
	out := *b
	out.Subscriptions = append([]storage.Subscription{}, b.Subscriptions...)
	out.Nodes = append([]storage.Node{}, b.Nodes...)
	out.Groups = append([]storage.Group{}, b.Groups...)
	if b.Selections != nil {
		out.Selections = make(map[string]string, len(b.Selections))
		for k, v := range b.Selections {
			out.Selections[k] = v
		}
	}
	return &out
}

// RefreshLocalSubscriptions re-pulls subscriptions inside a bundle on the
// client itself. With subID set only that subscription is refreshed;
// otherwise every Enabled subscription that has a URL. Each successful
// refresh replaces that subscription's nodes, quota and UpdatedAt. The
// bundle's Profile, Groups, Selections (user node choices), custom data,
// other subscriptions and manual nodes are preserved. A failing
// subscription records LastError and is reported, it never aborts the
// others; an error is returned only for a nil bundle or an unknown subID.
func RefreshLocalSubscriptions(ctx context.Context, bundle *collector.ClientSyncBundle, subID, proxyURL string) (*collector.ClientSyncBundle, *LocalRefreshReport, error) {
	if bundle == nil {
		return nil, nil, errors.New("syncclient: nil bundle")
	}
	report := &LocalRefreshReport{Errors: map[string]string{}}
	target := strings.TrimSpace(subID)

	targets := make([]storage.Subscription, 0, len(bundle.Subscriptions))
	for _, s := range bundle.Subscriptions {
		if target != "" && s.ID != target {
			continue
		}
		targets = append(targets, s)
	}
	if target != "" && len(targets) == 0 {
		return bundle, report, fmt.Errorf("%w: %s", ErrSubscriptionNotFound, target)
	}
	refreshable := make([]storage.Subscription, 0, len(targets))
	for _, s := range targets {
		if s.Enabled && strings.TrimSpace(s.URL) != "" {
			refreshable = append(refreshable, s)
		}
	}
	if len(refreshable) == 0 {
		if target != "" {
			return bundle, report, fmt.Errorf("%w: %s", ErrNoRefreshableSubscriptions, target)
		}
		return bundle, report, ErrNoRefreshableSubscriptions
	}

	out := cloneBundleShallow(bundle)
	// Nodes outside the refreshed subscriptions (manual nodes, other
	// subscriptions) are kept verbatim and reserve their tags.
	refreshIDs := make(map[string]bool, len(refreshable))
	for _, s := range refreshable {
		refreshIDs[s.ID] = true
	}
	untouched := make([]storage.Node, 0, len(out.Nodes))
	for _, n := range out.Nodes {
		if !refreshIDs[n.SubID] {
			untouched = append(untouched, n)
		}
	}
	refreshedNodes := make([]storage.Node, 0, len(out.Nodes))
	taken := takenNodeTags(untouched)

	for i := range out.Subscriptions {
		if !refreshIDs[out.Subscriptions[i].ID] {
			continue
		}
		sub := out.Subscriptions[i]
		body, userinfo, err := fetchSubscription(ctx, sub.URL, proxyURL)
		var nodes []storage.Node
		if err == nil {
			nodes, err = parseSubscriptionNodes(sub, string(body), taken)
		}
		if err != nil {
			sub.LastError = err.Error()
			report.FailedSubs++
			report.Errors[sub.Name] = err.Error()
			// Keep the previous nodes so the client stays usable.
			for _, n := range bundle.Nodes {
				if n.SubID == sub.ID {
					refreshedNodes = append(refreshedNodes, n)
					if t := strings.TrimSpace(n.Tag); t != "" {
						taken[t] = true
					}
				}
			}
			out.Subscriptions[i] = sub
			continue
		}
		applyUserInfo(&sub, userinfo)
		sub.LastError = ""
		sub.NodeCount = len(nodes)
		sub.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		for j := range nodes {
			nodes[j].Subscription = sub.Name
		}
		refreshedNodes = append(refreshedNodes, nodes...)
		report.UpdatedSubs++
		report.RefreshedNodes += len(nodes)
		out.Subscriptions[i] = sub
	}

	out.Nodes = append(untouched, refreshedNodes...)
	report.TotalNodes = len(out.Nodes)
	return out, report, nil
}
