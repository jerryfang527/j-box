// Package jboxmobile exposes a gomobile-compatible facade over clients/core
// for the J-Box Android client (supporting both Sing-Box and Mihomo kernels).
package jboxmobile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"jbox/clients/core/configgen"
	"jbox/clients/core/store"
	"jbox/clients/core/syncclient"
	"jbox/internal/collector"
)

// Core is the thread-safe mobile bridge exported via gomobile bind.
// All structured inputs and outputs are JSON strings to keep the JNI/Java
// surface compact and stable across schema evolutions.
type Core struct {
	mu         sync.Mutex
	st         *store.Store
	sc         *syncclient.Client
	dataDir    string
	rulesetDir string
}

// ProfileSummary is the compact JSON representation sent to Android UI.
type ProfileSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	ServerURL  string `json:"serverUrl"`
	RouterID   string `json:"routerId"`
	RouterName string `json:"routerName"`
	LastSyncAt string `json:"lastSyncAt"`
	SyncError  string `json:"syncError"`
	NodeCount  int    `json:"nodeCount"`
	GroupCount int    `json:"groupCount"`
	IsOffline  bool   `json:"isOffline"`
	IsActive   bool   `json:"isActive"`
}

// RuntimeConfigResult is returned by BuildRuntimeConfig as JSON.
type RuntimeConfigResult struct {
	ConfigPath       string `json:"configPath"`
	Kernel           string `json:"kernel"`
	MixedPort        int    `json:"mixedPort"`
	ControllerAddr   string `json:"controllerAddr"`
	ControllerSecret string `json:"controllerSecret"`
	ProfileID        string `json:"profileId"`
	ProfileName      string `json:"profileName"`
	// SkippedNodes lists nodes dropped by bundle sanitization (unsupported
	// protocol, empty server, invalid port, duplicate tag...). Omitted when
	// empty so the existing Kotlin JSON contract stays intact.
	SkippedNodes []SkippedNode `json:"skippedNodes,omitempty"`
}

// SkippedNode mirrors configgen.SkippedNode so the mobile facade can carry it
// across the JSON boundary without leaking configgen's internal type.
type SkippedNode struct {
	Tag    string `json:"tag"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// NewCore initializes the J-Box mobile core backed by dataDir.
// rulesetDir is an optional directory containing bundled offline .srs/.mrs files.
func NewCore(dataDir, rulesetDir string) (*Core, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("jboxmobile: dataDir is required")
	}
	st, err := store.Open(dataDir)
	if err != nil {
		return nil, fmt.Errorf("jboxmobile: open store: %w", err)
	}
	return &Core{
		st:         st,
		sc:         syncclient.New(30 * time.Second),
		dataDir:    dataDir,
		rulesetDir: strings.TrimSpace(rulesetDir),
	}, nil
}

// SetRulesetDir updates the directory containing offline .srs / .mrs rulesets.
func (c *Core) SetRulesetDir(dir string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rulesetDir = strings.TrimSpace(dir)
}

// ListProfilesJSON returns a JSON array of ProfileSummary objects.
func (c *Core) ListProfilesJSON() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefs := c.st.GetPrefs()
	profiles := c.st.ListProfiles()
	out := make([]ProfileSummary, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, summarizeProfile(p, prefs.ActiveProfileID))
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// GetPrefsJSON returns the current store.Preferences as JSON.
func (c *Core) GetPrefsJSON() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := json.Marshal(c.st.GetPrefs())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// UpdatePrefsJSON merges non-nil fields from patchJSON into Preferences and persists them.
func (c *Core) UpdatePrefsJSON(patchJSON string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var patch map[string]json.RawMessage
	if err := json.Unmarshal([]byte(patchJSON), &patch); err != nil {
		return "", fmt.Errorf("jboxmobile: parse prefs patch: %w", err)
	}

	cur := c.st.GetPrefs()
	curBytes, err := json.Marshal(cur)
	if err != nil {
		return "", err
	}
	var merged map[string]json.RawMessage
	if err := json.Unmarshal(curBytes, &merged); err != nil {
		return "", err
	}
	for k, v := range patch {
		merged[k] = v
	}
	mergedBytes, err := json.Marshal(merged)
	if err != nil {
		return "", err
	}
	var next store.Preferences
	if err := json.Unmarshal(mergedBytes, &next); err != nil {
		return "", fmt.Errorf("jboxmobile: decode merged prefs: %w", err)
	}
	if err := c.st.SavePrefs(next); err != nil {
		return "", err
	}
	out, err := json.Marshal(c.st.GetPrefs())
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// Pair exchanges a 4-digit pairing code with a J-Box server (URL or jbox://pair link),
// fetches the initial sync bundle, persists the profile, and returns ProfileSummary JSON.
func (c *Core) Pair(rawLink, pairingCode, deviceName, appVersion string) (string, error) {
	c.mu.Lock()
	sc := c.sc
	c.mu.Unlock()

	parsed, err := syncclient.ParsePairLinkDetailed(rawLink)
	if err != nil {
		return "", err
	}
	serverURL := parsed.ServerURL
	routerID := parsed.RouterID
	code := strings.TrimSpace(pairingCode)
	if code == "" || strings.EqualFold(code, "undefined") || strings.EqualFold(code, "null") {
		code = parsed.PairingCode
	}
	if code == "" {
		return "", errors.New("请输入路由器面板上显示的 4 位配对码")
	}
	if strings.TrimSpace(deviceName) == "" {
		deviceName = "Android"
	}
	if strings.TrimSpace(appVersion) == "" {
		appVersion = "0.1.0"
	}

	deviceID := "android-" + uuid.NewString()[:8]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pairResp, err := sc.Pair(ctx, serverURL, syncclient.PairRequest{
		PairingCode: code,
		DeviceID:    deviceID,
		DeviceName:  deviceName,
		Platform:    "android",
		AppVersion:  appVersion,
	})
	if err != nil {
		return "", err
	}

	bundle, err := sc.FetchBundle(ctx, serverURL, pairResp.Token, pairResp.DeviceID)
	if err != nil {
		return "", fmt.Errorf("jboxmobile: paired but fetch bundle failed: %w", err)
	}

	rID := strings.TrimSpace(pairResp.RouterID)
	if rID == "" {
		rID = routerID
	}
	rName := strings.TrimSpace(pairResp.RouterName)
	if rName == "" {
		rName = parsed.RouterName
	}
	if rName == "" {
		rName = serverURL
	}

	prof := store.ServerProfile{
		ID:         uuid.NewString(),
		Name:       rName,
		ServerURL:  serverURL,
		DeviceID:   pairResp.DeviceID,
		DeviceName: deviceName,
		RouterID:   rID,
		RouterName: rName,
		Token:      pairResp.Token,
		LastSyncAt: time.Now().UTC().Format(time.RFC3339),
		Bundle:     bundle,
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.st.UpsertProfile(prof); err != nil {
		return "", err
	}
	prefs := c.st.GetPrefs()
	prefs.ActiveProfileID = prof.ID
	if err := c.st.SavePrefs(prefs); err != nil {
		return "", err
	}
	c.clearKernelCaches()

	b, err := json.Marshal(summarizeProfile(prof, prefs.ActiveProfileID))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ImportOfflineBackup parses a J-Box panel backup JSON (or raw ClientSyncBundle JSON),
// creates an offline profile, activates it, and returns ProfileSummary JSON.
func (c *Core) ImportOfflineBackup(rawJSON, name string) (string, error) {
	bundle, err := syncclient.ParseOfflineBundle([]byte(rawJSON))
	if err != nil {
		return "", err
	}

	profName := strings.TrimSpace(name)
	if profName == "" {
		profName = strings.TrimSpace(bundle.RouterName)
	}
	if profName == "" {
		profName = "离线导入配置"
	}

	prof := store.ServerProfile{
		ID:         uuid.NewString(),
		Name:       profName,
		ServerURL:  "",
		RouterID:   bundle.RouterID,
		RouterName: profName,
		LastSyncAt: time.Now().UTC().Format(time.RFC3339),
		Bundle:     bundle,
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.st.UpsertProfile(prof); err != nil {
		return "", err
	}
	prefs := c.st.GetPrefs()
	prefs.ActiveProfileID = prof.ID
	if err := c.st.SavePrefs(prefs); err != nil {
		return "", err
	}
	c.clearKernelCaches()

	b, err := json.Marshal(summarizeProfile(prof, prefs.ActiveProfileID))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ImportSubscriptionURL downloads an airport subscription and creates +
// activates a standalone profile (SourceType "standalone", no paired router).
// proxyURL is optional: when set (e.g. "http://127.0.0.1:7890" while the VPN
// is running) the download is routed through that proxy so a blocked
// subscription still fetches. Returns the new profile's ProfileSummary JSON.
func (c *Core) ImportSubscriptionURL(name, rawURL, proxyURL string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	bundle, err := syncclient.ImportSubscriptionURL(ctx, name, rawURL, proxyURL)
	if err != nil {
		return "", err
	}
	return c.commitStandaloneBundle(bundle, name)
}

// ImportRawNodes parses pasted node content (share links one per line,
// Base64 link lists, Clash YAML or sing-box JSON) and creates + activates a
// standalone profile. The subscription carries no URL, so local refreshes
// skip it. Returns the new profile's ProfileSummary JSON.
func (c *Core) ImportRawNodes(name, rawContent string) (string, error) {
	bundle, err := syncclient.ImportRawNodes(name, rawContent)
	if err != nil {
		return "", err
	}
	return c.commitStandaloneBundle(bundle, name)
}

// commitStandaloneBundle persists a standalone ClientSyncBundle as a new
// activated profile (no ServerURL) and returns its summary JSON.
func (c *Core) commitStandaloneBundle(bundle *collector.ClientSyncBundle, fallbackName string) (string, error) {
	if bundle == nil {
		return "", errors.New("jboxmobile: empty bundle")
	}
	profName := strings.TrimSpace(fallbackName)
	if profName == "" {
		profName = strings.TrimSpace(bundle.RouterName)
	}
	if profName == "" {
		profName = "机场订阅"
	}
	prof := store.ServerProfile{
		ID:         uuid.NewString(),
		Name:       profName,
		ServerURL:  "",
		RouterID:   syncclient.StandaloneRouterID,
		RouterName: profName,
		LastSyncAt: time.Now().UTC().Format(time.RFC3339),
		Bundle:     bundle,
		SourceType: store.SourceStandalone,
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.st.UpsertProfile(prof); err != nil {
		return "", err
	}
	prefs := c.st.GetPrefs()
	prefs.ActiveProfileID = prof.ID
	if err := c.st.SavePrefs(prefs); err != nil {
		return "", err
	}
	c.clearKernelCaches()
	b, err := json.Marshal(summarizeProfile(prof, prefs.ActiveProfileID))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// SyncProfile fetches the latest bundle from the paired J-Box server.
func (c *Core) SyncProfile(profileID string) (string, error) {
	c.mu.Lock()
	prof, ok := c.st.GetProfile(profileID)
	sc := c.sc
	c.mu.Unlock()

	if !ok {
		return "", fmt.Errorf("jboxmobile: profile %q not found", profileID)
	}
	if strings.TrimSpace(prof.ServerURL) == "" || strings.TrimSpace(prof.Token) == "" {
		return "", errors.New("离线导入的配置不支持在线同步，请重新导入备份或与路由器配对")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	bundle, err := sc.FetchBundle(ctx, prof.ServerURL, prof.Token, prof.DeviceID)
	if err != nil {
		prof.SyncError = err.Error()
		c.mu.Lock()
		_ = c.st.UpsertProfile(prof)
		c.mu.Unlock()
		return "", err
	}

	prof.Bundle = bundle
	prof.LastSyncAt = time.Now().UTC().Format(time.RFC3339)
	prof.SyncError = ""

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.st.UpsertProfile(prof); err != nil {
		return "", err
	}
	c.clearKernelCaches()
	prefs := c.st.GetPrefs()
	b, err := json.Marshal(summarizeProfile(prof, prefs.ActiveProfileID))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// RefreshLocalSubscriptions re-pulls the profile's enabled subscriptions on
// the device itself (or just subID when non-empty), persists the updated
// bundle (nodes, traffic, expiry) and returns the LocalRefreshReport JSON.
// proxyURL routes the fetches through a local proxy when set, e.g.
// "http://127.0.0.1:7890" while the VPN is up. An unknown subID or a
// profile without refreshable subscriptions is an error; per-subscription
// fetch failures are reported in the JSON, not returned as Go errors.
func (c *Core) RefreshLocalSubscriptions(profileID, subID, proxyURL string) (string, error) {
	c.mu.Lock()
	prof, ok := c.st.GetProfile(profileID)
	c.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("jboxmobile: profile %q not found", profileID)
	}
	if prof.Bundle == nil {
		return "", errors.New("jboxmobile: profile carries no subscription data")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	updated, report, err := syncclient.RefreshLocalSubscriptions(ctx, prof.Bundle, subID, proxyURL)
	if err != nil {
		return "", err
	}
	prof.Bundle = updated
	prof.LastSyncAt = time.Now().UTC().Format(time.RFC3339)
	prof.SyncError = ""
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.st.UpsertProfile(prof); err != nil {
		return "", err
	}
	c.clearKernelCaches()
	b, err := json.Marshal(report)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// SelectProfile switches the active profile ID.
func (c *Core) SelectProfile(profileID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.st.GetProfile(profileID); !ok {
		return fmt.Errorf("jboxmobile: profile %q not found", profileID)
	}
	prefs := c.st.GetPrefs()
	prefs.ActiveProfileID = profileID
	if err := c.st.SavePrefs(prefs); err != nil {
		return err
	}
	c.clearKernelCaches()
	return nil
}

// DeleteProfile deletes a profile by ID and updates ActiveProfileID if needed.
func (c *Core) DeleteProfile(profileID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.st.DeleteProfile(profileID); err != nil {
		return err
	}
	prefs := c.st.GetPrefs()
	if prefs.ActiveProfileID == profileID {
		remaining := c.st.ListProfiles()
		if len(remaining) > 0 {
			prefs.ActiveProfileID = remaining[0].ID
		} else {
			prefs.ActiveProfileID = ""
		}
		return c.st.SavePrefs(prefs)
	}
	return nil
}

// SubSummary is one subscription row of ListSubscriptionsJSON. Traffic and
// expiry come from the last stored Subscription-Userinfo header; all four
// are 0 when the airport did not send one.
type SubSummary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Enabled   bool   `json:"enabled"`
	NodeCount int    `json:"nodeCount"`
	UpdatedAt string `json:"updatedAt"`
	Upload    int64  `json:"upload"`
	Download  int64  `json:"download"`
	Total     int64  `json:"total"`
	Expire    int64  `json:"expire"`
}

// ListSubscriptionsJSON returns the subscriptions of one profile as a JSON
// array of SubSummary. Unknown profile IDs are errors; a profile without
// bundle data yields "[]".
func (c *Core) ListSubscriptionsJSON(profileID string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prof, ok := c.st.GetProfile(profileID)
	if !ok {
		return "", fmt.Errorf("jboxmobile: profile %q not found", profileID)
	}
	if prof.Bundle == nil {
		return "[]", nil
	}
	// Live node counts win over the persisted NodeCount when the bundle
	// actually carries the nodes (manual deletions / merge results).
	liveCount := make(map[string]int, len(prof.Bundle.Nodes))
	for _, n := range prof.Bundle.Nodes {
		if n.SubID != "" {
			liveCount[n.SubID]++
		}
	}
	out := make([]SubSummary, 0, len(prof.Bundle.Subscriptions))
	for _, s := range prof.Bundle.Subscriptions {
		row := SubSummary{
			ID:        s.ID,
			Name:      s.Name,
			URL:       s.URL,
			Enabled:   s.Enabled,
			NodeCount: s.NodeCount,
			UpdatedAt: s.UpdatedAt,
		}
		if cnt, ok := liveCount[s.ID]; ok {
			row.NodeCount = cnt
		}
		if info, has := syncclient.SubscriptionUsage(s); has {
			row.Upload = info.Upload
			row.Download = info.Download
			row.Total = info.Total
			row.Expire = info.Expire
		}
		out = append(out, row)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ToggleSubscription enables or disables one subscription inside a profile
// and persists the change. The flag gates client-side refreshes
// (RefreshLocalSubscriptions only pulls enabled subscriptions with a URL).
func (c *Core) ToggleSubscription(profileID, subID string, enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	prof, ok := c.st.GetProfile(profileID)
	if !ok {
		return fmt.Errorf("jboxmobile: profile %q not found", profileID)
	}
	if prof.Bundle == nil {
		return errors.New("jboxmobile: profile carries no subscription data")
	}
	id := strings.TrimSpace(subID)
	found := false
	for i := range prof.Bundle.Subscriptions {
		if prof.Bundle.Subscriptions[i].ID == id {
			prof.Bundle.Subscriptions[i].Enabled = enabled
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("jboxmobile: subscription %q not found in profile %q", id, profileID)
	}
	if err := c.st.UpsertProfile(prof); err != nil {
		return err
	}
	c.clearKernelCaches()
	return nil
}

// BuildRuntimeConfig generates an Android-ready sing-box.json or mihomo.yaml
// inside workDir using default Android options.
func (c *Core) BuildRuntimeConfig(kernel, workDir string) (string, error) {
	return c.BuildRuntimeConfigWithOptions(kernel, workDir, "")
}

// AndroidRuntimeOptions holds Android-specific toggles applied on top of
// the base J-Box bundle config.
type AndroidRuntimeOptions struct {
	BlockQuic       bool         `json:"blockQuic"`
	GoogleCnRewrite bool         `json:"googleCnRewrite"`
	CustomRules     []CustomRule `json:"customRules"`
	// ChainProxies are device-local proxy chains (front → landing) applied on
	// top of the active profile's own chains. Invalid entries (empty or equal
	// tags, cycles) fail the build instead of being dropped silently.
	ChainProxies []store.ChainProxy `json:"chainProxies"`
}

// CustomRule is a device-local routing rule that takes precedence over default rules.
type CustomRule struct {
	Type   string `json:"type"` // "domainSuffix" | "domain" | "domainKeyword" | "ipCidr" | "geosite" | "geoip"
	Value  string `json:"value"`
	Action string `json:"action"` // "proxy" | "direct" | "reject"
}

// BuildRuntimeConfigWithOptions generates an Android-ready sing-box.json or mihomo.yaml
// inside workDir with Android-specific toggles (QUIC block, Google CN, custom rules).
func (c *Core) BuildRuntimeConfigWithOptions(kernel, workDir, optionsJSON string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var androidOpts AndroidRuntimeOptions
	if strings.TrimSpace(optionsJSON) != "" {
		_ = json.Unmarshal([]byte(optionsJSON), &androidOpts)
	}

	prefs := c.st.GetPrefs()
	prof, ok := c.st.ActiveProfile()
	if !ok {
		return "", errors.New("请先配对 J-Box 服务器或导入离线配置")
	}
	if prof.Bundle == nil {
		return "", errors.New("当前配置缺少节点数据，请先同步配置")
	}
	// The Android app owns its chain list (AndroidSettings.chainProxies); the
	// profile-level chains from prefs come first and the device ones last.
	chains := append([]store.ChainProxy{}, prefs.ChainProxies...)
	chains = append(chains, androidOpts.ChainProxies...)
	if err := configgen.ValidateChainProxies(chains); err != nil {
		return "", fmt.Errorf("jboxmobile: %w", err)
	}

	k := strings.TrimSpace(kernel)
	if k == "" {
		k = prefs.Kernel
	}
	if k != configgen.KernelSingBox && k != configgen.KernelMihomo {
		k = configgen.KernelSingBox
	}

	if strings.TrimSpace(workDir) == "" {
		workDir = filepath.Join(c.dataDir, "runtime")
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return "", fmt.Errorf("jboxmobile: create workDir: %w", err)
	}

	secret := prefs.ControllerSecret
	if secret == "" {
		secret = randomHex(12)
		prefs.ControllerSecret = secret
		_ = c.st.SavePrefs(prefs)
	}

	directDNS := strings.TrimSpace(prefs.DirectDNS)
	if directDNS == "" || strings.EqualFold(directDNS, "system") || strings.EqualFold(directDNS, "local") {
		directDNS = "223.5.5.5"
	}

	buildRes, err := configgen.BuildClientConfigWithReport(prof.Bundle, configgen.BuildOptions{
		Kernel:           k,
		ProxyMode:        configgen.ModeSysProxy,
		MixedPort:        prefs.MixedPort,
		ControllerAddr:   prefs.ControllerAddr,
		ControllerSecret: secret,
		DirectDNS:        directDNS,
		ProxyDNS:         prefs.ProxyDNS,
		FakeIP:           prefs.FakeIP,
		RulesetDir:       c.rulesetDir,
		// Client-mode hardening: never bind 0.0.0.0 (open proxy on public Wi-Fi).
		AllowLAN:     false,
		ChainProxies: chains,
	})
	if err != nil {
		return "", err
	}
	filename := clientConfigFilename(k)
	content := string(buildRes.Data)
	skipped := make([]SkippedNode, 0, len(buildRes.SkippedNodes))
	for _, s := range buildRes.SkippedNodes {
		skipped = append(skipped, SkippedNode{Tag: s.Tag, Reason: s.Reason, Detail: s.Detail})
	}

	if k == configgen.KernelSingBox {
		content = patchSingBoxForAndroid(content, workDir, androidOpts)
	} else if k == configgen.KernelMihomo {
		content = patchMihomoForAndroid(content, androidOpts)
	}

	configPath := filepath.Join(workDir, filename)
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("jboxmobile: write config: %w", err)
	}

	res := RuntimeConfigResult{
		ConfigPath:       configPath,
		Kernel:           k,
		MixedPort:        prefs.MixedPort,
		ControllerAddr:   prefs.ControllerAddr,
		ControllerSecret: secret,
		ProfileID:        prof.ID,
		ProfileName:      prof.Name,
		SkippedNodes:     skipped,
	}
	b, err := json.Marshal(res)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// GetUnlockSnapshotsJSON returns the streaming-unlock snapshot map (node tag →
// badges) of profileID, or of the active profile when profileID is empty. The
// map comes from the last sync, so it reflects what the server probed then.
// A profile without snapshots, or with none for a given node, yields "{}".
func (c *Core) GetUnlockSnapshotsJSON(profileID string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := strings.TrimSpace(profileID)
	var prof store.ServerProfile
	var ok bool
	if id == "" {
		prof, ok = c.st.ActiveProfile()
	} else {
		prof, ok = c.st.GetProfile(id)
	}
	if !ok {
		return "", fmt.Errorf("jboxmobile: profile %q not found", id)
	}
	if prof.Bundle == nil || len(prof.Bundle.UnlockSnapshots) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(prof.Bundle.UnlockSnapshots)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// patchSingBoxForAndroid ensures cache_file points to an absolute writable path
// in workDir, replaces any "local" DNS server, and injects Android-specific rules
// (QUIC block, Google CN proxy, device-local custom rules).
func patchSingBoxForAndroid(raw, workDir string, opts AndroidRuntimeOptions) string {
	var cfg map[string]any
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return raw
	}
	if exp, ok := cfg["experimental"].(map[string]any); ok {
		if cf, ok := exp["cache_file"].(map[string]any); ok {
			cf["path"] = filepath.ToSlash(filepath.Join(workDir, "sing-box-cache.db"))
		}
	}
	if dnsObj, ok := cfg["dns"].(map[string]any); ok {
		if servers, ok := dnsObj["servers"].([]any); ok {
			for _, item := range servers {
				srv, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if addr, _ := srv["address"].(string); addr == "local" || addr == "system" {
					srv["address"] = "223.5.5.5"
				}
				if typ, _ := srv["type"].(string); typ == "local" {
					srv["type"] = "udp"
					srv["server"] = "223.5.5.5"
					srv["server_port"] = 53
				}
			}
		}
	}

	if route, ok := cfg["route"].(map[string]any); ok {
		// Android non-root processes cannot open netlink sockets (banned by SELinux/Google).
		// JBoxVpnService already excludes our own app UID from TUN via addDisallowedApplication,
		// so Sing-Box sockets route directly over the physical network without interface monitoring.
		route["auto_detect_interface"] = false
		delete(route, "default_network_strategy")

		proxyTag, _ := route["final"].(string)
		if proxyTag == "" {
			proxyTag = "PROXY"
		}
		googleTag := proxyTag
		if outs, ok := cfg["outbounds"].([]any); ok {
			for _, item := range outs {
				if ob, ok := item.(map[string]any); ok {
					if tag, _ := ob["tag"].(string); tag == "Google" {
						googleTag = "Google"
						break
					}
				}
			}
		}
		var inject []any
		if opts.BlockQuic {
			inject = append(inject, map[string]any{
				"protocol": "quic",
				"action":   "reject",
			})
		}
		if opts.GoogleCnRewrite {
			inject = append(inject, map[string]any{
				"domain_suffix": []string{"googleapis.cn", "google.cn", "xn--ngstr-lra8j.com"},
				"outbound":      googleTag,
			})
		}
		for _, r := range opts.CustomRules {
			val := strings.TrimSpace(r.Value)
			if val == "" {
				continue
			}
			ruleObj := map[string]any{}
			switch r.Type {
			case "domain":
				ruleObj["domain"] = []string{val}
			case "domainSuffix":
				ruleObj["domain_suffix"] = []string{val}
			case "domainKeyword":
				ruleObj["domain_keyword"] = []string{val}
			case "ipCidr":
				ruleObj["ip_cidr"] = []string{val}
			default:
				continue
			}
			switch r.Action {
			case "direct":
				ruleObj["outbound"] = "direct"
			case "reject":
				ruleObj["action"] = "reject"
			default:
				ruleObj["outbound"] = proxyTag
			}
			inject = append(inject, ruleObj)
		}
		if len(inject) > 0 {
			existing, _ := route["rules"].([]any)
			// Keep leading sniff and hijack-dns rules at the very top so protocol/SNI
			// sniffing runs BEFORE QUIC rejection, Google CN, and custom domain rules.
			splitIdx := 0
			for splitIdx < len(existing) {
				rm, ok := existing[splitIdx].(map[string]any)
				if !ok {
					break
				}
				act, _ := rm["action"].(string)
				if act == "sniff" || act == "hijack-dns" {
					splitIdx++
					continue
				}
				break
			}
			merged := make([]any, 0, len(existing)+len(inject))
			merged = append(merged, existing[:splitIdx]...)
			merged = append(merged, inject...)
			merged = append(merged, existing[splitIdx:]...)
			route["rules"] = merged
		}
	}

	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return raw
	}
	return string(b)
}

// patchMihomoForAndroid disables Android-banned netlink/process-lookup features
// (auto-detect-interface, auto-route, find-process-mode), enables store-selected
// persistence, and injects Android-specific routing rules (QUIC block, Google CN
// proxy, and device-local custom rules) at the top of mihomo.yaml.
func patchMihomoForAndroid(raw string, opts AndroidRuntimeOptions) string {
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil || cfg == nil {
		return raw
	}

	// Android 11+ SELinux blocks netlinkrib for non-root apps; Mihomo triggers
	// netlinkrib on every dial if tun.auto-detect-interface is true (even when
	// tun.enable is false). JBoxVpnService already excludes our app UID from TUN,
	// so outbound sockets route directly over the physical network without it.
	cfg["find-process-mode"] = "off"
	delete(cfg, "interface-name")
	tun, _ := cfg["tun"].(map[string]any)
	if tun == nil {
		tun = map[string]any{}
	}
	tun["enable"] = false
	tun["auto-route"] = false
	tun["auto-detect-interface"] = false
	cfg["tun"] = tun

	prof, _ := cfg["profile"].(map[string]any)
	if prof == nil {
		prof = map[string]any{}
	}
	prof["store-selected"] = true
	cfg["profile"] = prof

	proxyTag := "PROXY"
	googleTag := ""
	if groups, ok := cfg["proxy-groups"].([]any); ok && len(groups) > 0 {
		if first, ok := groups[0].(map[string]any); ok {
			if name, ok := first["name"].(string); ok && strings.TrimSpace(name) != "" {
				proxyTag = strings.TrimSpace(name)
			}
		}
		for _, g := range groups {
			if gm, ok := g.(map[string]any); ok {
				if name, _ := gm["name"].(string); name == "Google" {
					googleTag = "Google"
					break
				}
			}
		}
	}
	if googleTag == "" {
		googleTag = proxyTag
	}

	var prepend []any
	if opts.BlockQuic {
		prepend = append(prepend, "AND,((NETWORK,UDP),(DST-PORT,443)),REJECT")
	}
	if opts.GoogleCnRewrite {
		prepend = append(prepend,
			"DOMAIN-SUFFIX,googleapis.cn,"+googleTag,
			"DOMAIN-SUFFIX,google.cn,"+googleTag,
			"DOMAIN-SUFFIX,xn--ngstr-lra8j.com,"+googleTag,
		)
	}
	for _, r := range opts.CustomRules {
		val := strings.TrimSpace(r.Value)
		if val == "" {
			continue
		}
		var target string
		switch r.Action {
		case "direct":
			target = "DIRECT"
		case "reject":
			target = "REJECT"
		default:
			target = proxyTag
		}
		switch r.Type {
		case "domain":
			prepend = append(prepend, "DOMAIN,"+val+","+target)
		case "domainSuffix":
			prepend = append(prepend, "DOMAIN-SUFFIX,"+val+","+target)
		case "domainKeyword":
			prepend = append(prepend, "DOMAIN-KEYWORD,"+val+","+target)
		case "ipCidr":
			prepend = append(prepend, "IP-CIDR,"+val+","+target+",no-resolve")
		}
	}

	if len(prepend) > 0 {
		existing, _ := cfg["rules"].([]any)
		cfg["rules"] = append(prepend, existing...)
	}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		return raw
	}
	return string(out)
}

func summarizeProfile(p store.ServerProfile, activeID string) ProfileSummary {
	nodeCount := 0
	groupCount := 0
	if p.Bundle != nil {
		nodeCount = len(p.Bundle.Nodes)
		groupCount = len(p.Bundle.Groups)
	}
	return ProfileSummary{
		ID:         p.ID,
		Name:       p.Name,
		ServerURL:  p.ServerURL,
		RouterID:   p.RouterID,
		RouterName: p.RouterName,
		LastSyncAt: p.LastSyncAt,
		SyncError:  p.SyncError,
		NodeCount:  nodeCount,
		GroupCount: groupCount,
		IsOffline:  strings.TrimSpace(p.ServerURL) == "",
		IsActive:   p.ID == activeID,
	}
}

// clearKernelCaches removes persisted selector cache databases so newly synced,
// imported, or switched profile policy defaults take effect immediately instead of
// being overridden by stale store_selected entries from a previous profile.
func (c *Core) clearKernelCaches() {
	runtimeDir := filepath.Join(c.dataDir, "runtime")
	for _, name := range []string{"sing-box-cache.db", "cache.db"} {
		_ = os.Remove(filepath.Join(runtimeDir, name))
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "jbox-android"
	}
	return hex.EncodeToString(b)
}

// clientConfigFilename returns the conventional config file name for a kernel.
func clientConfigFilename(kernel string) string {
	if kernel == configgen.KernelMihomo {
		return "mihomo.yaml"
	}
	return "sing-box.json"
}
