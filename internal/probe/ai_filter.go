package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"jbox/internal/storage"
)

const (
	aiProbeWorkers    = 16
	aiProbeBasePort   = 17890
	aiMainGroupID     = "ai-gemini-antigravity"
	aiMainGroupName   = "Gemini & Antigravity"
	aiRegionPrefix    = "ai-region-"
	aiFilterCfgKVKey  = "__jbox_ai_filter_config"
	aiFilterLastKVKey = "__jbox_ai_filter_last_at"
)

// AIFilterConfig stores user preferences for manual/scheduled AI node filtering.
type AIFilterConfig struct {
	AutoOnSub          bool `json:"autoOnSub"`
	ScheduleAuto       bool `json:"scheduleAuto"`
	IntervalHours      int  `json:"intervalHours"`
	AutoRestart        bool `json:"autoRestart"`
	RenameToRealRegion bool `json:"renameToRealRegion"`
}

func defaultAIFilterConfig() AIFilterConfig {
	return AIFilterConfig{
		AutoOnSub:          true,
		ScheduleAuto:       true,
		IntervalHours:      6,
		AutoRestart:        false,
		RenameToRealRegion: true,
	}
}

var regionFlagBySlug = map[string]string{
	"us": "🇺🇸",
	"jp": "🇯🇵",
	"sg": "🇸🇬",
	"tw": "🇹🇼",
	"kr": "🇰🇷",
	"uk": "🇬🇧",
	"de": "🇩🇪",
	"fr": "🇫🇷",
	"nl": "🇳🇱",
	"ca": "🇨🇦",
	"au": "🇦🇺",
	"hk": "🇭🇰",
	"eu": "🇪🇺",
}

func stripLeadingRegionMarkers(rest string) string {
	for {
		trimmed := false
		for _, r := range aiRegions {
			flag := regionFlagBySlug[r.Slug]
			if flag != "" {
				if m := flag + r.Label + "·"; strings.HasPrefix(rest, m) {
					rest = strings.TrimPrefix(rest, m)
					trimmed = true
					break
				}
			}
			if m := r.Label + "·"; strings.HasPrefix(rest, m) {
				rest = strings.TrimPrefix(rest, m)
				trimmed = true
				break
			}
		}
		if !trimmed {
			return rest
		}
	}
}

func formatRealRegionTag(tag, realSlug, realLabel string) string {
	if realSlug == "" || realSlug == "other" || realLabel == "" {
		return tag
	}
	prefix := ""
	rest := tag
	if idx := strings.Index(tag, " | "); idx >= 0 {
		prefix = tag[:idx+3]
		rest = tag[idx+3:]
	}
	cleanRest := stripLeadingRegionMarkers(rest)
	if existingSlug, _ := classifyNodeRegion(cleanRest); existingSlug == realSlug {
		return prefix + cleanRest
	}
	flag := regionFlagBySlug[realSlug]
	return prefix + flag + realLabel + "·" + cleanRest
}

func (m *Manager) getAIFilterConfig() AIFilterConfig {
	cfg := defaultAIFilterConfig()
	if m.store == nil {
		return cfg
	}
	raw, ok, err := m.store.GetKV(aiFilterCfgKVKey)
	if err != nil || !ok || raw == "" {
		return cfg
	}
	_ = json.Unmarshal([]byte(raw), &cfg)
	if cfg.IntervalHours < 1 {
		cfg.IntervalHours = 6
	}
	return cfg
}

func (m *Manager) saveAIFilterConfig(cfg AIFilterConfig) error {
	if cfg.IntervalHours < 1 {
		cfg.IntervalHours = 1
	}
	if cfg.IntervalHours > 168 {
		cfg.IntervalHours = 168
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return m.store.SetKV(aiFilterCfgKVKey, string(b))
}

// HandleAIFilterConfig serves GET/PUT /api/jbox/probe/ai-filter/config.
func (m *Manager) HandleAIFilterConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, m.getAIFilterConfig())
	case http.MethodPut:
		var cfg AIFilterConfig
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&cfg); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := m.saveAIFilterConfig(cfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, m.getAIFilterConfig())
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

type aiRegionSpec struct {
	Slug     string
	Label    string
	Keywords []string
}

var aiRegions = []aiRegionSpec{
	{Slug: "us", Label: "美国", Keywords: []string{"🇺🇸", "美国", "united states", "usa", "los angeles", "san jose", "silicon valley", "new york", "seattle", "dallas", "chicago", "phoenix", "virginia", "洛杉矶", "硅谷", "圣何塞", "纽约", "西雅图", "达拉斯", "芝加哥", "凤凰城", "us-", " us", "_us"}},
	{Slug: "jp", Label: "日本", Keywords: []string{"🇯🇵", "日本", "japan", "tokyo", "osaka", "saitama", "东京", "大阪", "埼玉", "jp-", " jp", "_jp"}},
	{Slug: "sg", Label: "新加坡", Keywords: []string{"🇸🇬", "新加坡", "singapore", "狮城", "sg-", " sg", "_sg"}},
	{Slug: "tw", Label: "台湾", Keywords: []string{"🇹🇼", "台湾", "taiwan", "taipei", "kaohsiung", "台北", "高雄", "新北", "tw-", " tw", "_tw"}},
	{Slug: "kr", Label: "韩国", Keywords: []string{"🇰🇷", "韩国", "korea", "seoul", "chuncheon", "首尔", "春川", "kr-", " kr", "_kr"}},
	{Slug: "uk", Label: "英国", Keywords: []string{"🇬🇧", "英国", "united kingdom", "britain", "london", "伦敦", "uk-", " uk", "_uk", "gb-", " gb"}},
	{Slug: "de", Label: "德国", Keywords: []string{"🇩🇪", "德国", "germany", "frankfurt", "法兰克福", "de-", " de", "_de"}},
	{Slug: "fr", Label: "法国", Keywords: []string{"🇫🇷", "法国", "france", "paris", "巴黎", "fr-", " fr", "_fr"}},
	{Slug: "nl", Label: "荷兰", Keywords: []string{"🇳🇱", "荷兰", "netherlands", "amsterdam", "阿姆斯特丹", "nl-", " nl", "_nl"}},
	{Slug: "ca", Label: "加拿大", Keywords: []string{"🇨🇦", "加拿大", "canada", "toronto", "vancouver", "多伦多", "温哥华", "ca-", " ca", "_ca"}},
	{Slug: "au", Label: "澳大利亚", Keywords: []string{"🇦🇺", "澳大利亚", "澳洲", "australia", "sydney", "melbourne", "悉尼", "墨尔本", "au-", " au", "_au"}},
	{Slug: "hk", Label: "香港", Keywords: []string{"🇭🇰", "香港", "hong kong", "hongkong", "hk-", " hk", "_hk"}},
	{Slug: "eu", Label: "欧洲", Keywords: []string{"🇪🇺", "欧洲", "europe", "switzerland", "ireland", "italy", "sweden", "finland", "poland", "spain", "瑞士", "爱尔兰", "意大利", "瑞典", "芬兰", "波兰", "西班牙"}},
}

// AINodeResult records the Gemini and Antigravity reachability check for one node.
type AINodeResult struct {
	Tag         string `json:"tag"`
	Region      string `json:"region"`
	Protocol    string `json:"protocol,omitempty"`
	LatencyMs   int    `json:"latencyMs,omitempty"`
	JitterMs    int    `json:"jitterMs,omitempty"`
	CFShared    bool   `json:"cfShared,omitempty"`
	Gemini      bool   `json:"gemini"`
	Antigravity bool   `json:"antigravity"`
	Reason      string `json:"reason,omitempty"`
}

func isUDPProneProtocol(proto string) bool {
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case "hysteria2", "hysteria", "hy2", "tuic", "wireguard":
		return true
	default:
		return false
	}
}

// aiNodeStabilityScore ranks AI nodes for fallback ordering (lower = preferred #1).
// Native/dedicated TCP protocols are preferred over UDP protocols (hysteria2/tuic) and
// Cloudflare Workers/WARP shared rotating exits, combined with latency + jitter.
func aiNodeStabilityScore(r AINodeResult) int {
	lat := r.LatencyMs
	if lat <= 0 {
		lat = 500
	}
	score := lat + r.JitterMs
	if isUDPProneProtocol(r.Protocol) {
		score += 120
	}
	if r.CFShared {
		score += 250
	}
	return score
}

type aiFilterState struct {
	mu        sync.Mutex
	running   bool
	checked   int
	total     int
	matched   int
	groups    []string
	lastRunAt string
	lastError string
	results   []AINodeResult
	cancel    context.CancelFunc
}

var blockedAICountries = map[string]bool{
	"CN": true, "HK": true, "MO": true, "RU": true, "BY": true,
	"IR": true, "KP": true, "SY": true, "CU": true, "SD": true, "VE": true,
}

var allowedAICountries = map[string]bool{
	"US": true, "JP": true, "SG": true, "TW": true, "KR": true,
	"GB": true, "UK": true, "DE": true, "FR": true, "NL": true,
	"CA": true, "AU": true, "IE": true, "CH": true, "IT": true,
	"SE": true, "FI": true, "PL": true, "ES": true, "AT": true,
	"BE": true, "CZ": true, "DK": true, "NO": true, "PT": true,
	"RO": true, "LU": true,
}

var cloudflareSharedExitPrefixes = []netip.Prefix{
	netip.MustParsePrefix("104.28.0.0/16"),  // Cloudflare WARP / Workers shared IPv4 egress
	netip.MustParsePrefix("172.64.0.0/13"),  // Cloudflare edge/WARP IPv4
	netip.MustParsePrefix("2a09:bac0::/29"), // Cloudflare WARP IPv6
	netip.MustParsePrefix("2606:4700::/32"), // Cloudflare Workers/WARP IPv6
}

func normalizeCountryCode(loc string) string {
	c := strings.ToUpper(strings.TrimSpace(loc))
	if c == "UK" {
		return "GB"
	}
	return c
}

func isAllowedAICountry(loc string) bool {
	c := normalizeCountryCode(loc)
	if c == "" || c == "ZZ" || blockedAICountries[c] {
		return false
	}
	return allowedAICountries[c]
}

func isCloudflareSharedExitIP(rawIP string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(rawIP))
	if err != nil {
		return false
	}
	for _, p := range cloudflareSharedExitPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func mapCountryCodeToRegion(loc string) (string, string, bool) {
	switch strings.ToUpper(strings.TrimSpace(loc)) {
	case "US":
		return "us", "美国", true
	case "JP":
		return "jp", "日本", true
	case "SG":
		return "sg", "新加坡", true
	case "TW":
		return "tw", "台湾", true
	case "KR":
		return "kr", "韩国", true
	case "GB", "UK":
		return "uk", "英国", true
	case "DE":
		return "de", "德国", true
	case "FR":
		return "fr", "法国", true
	case "NL":
		return "nl", "荷兰", true
	case "CA":
		return "ca", "加拿大", true
	case "AU":
		return "au", "澳大利亚", true
	case "HK":
		return "hk", "香港", true
	case "IE", "CH", "IT", "SE", "FI", "PL", "ES", "AT", "BE", "CZ", "DK", "NO", "PT", "RO", "LU":
		return "eu", "欧洲", true
	default:
		return "", "", false
	}
}

func checkNonCFExitIP(ctx context.Context, client *http.Client) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://checkip.amazonaws.com", nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("checkip HTTP %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 128))
	ip := strings.TrimSpace(string(raw))
	if _, err := netip.ParseAddr(ip); err != nil {
		return "", fmt.Errorf("invalid exit ip %q", ip)
	}
	return ip, nil
}

func checkIP2LocationCountry(ctx context.Context, client *http.Client) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.ip2location.io/", nil)
	if err != nil {
		return ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var payload struct {
		CountryCode string `json:"country_code"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&payload) != nil {
		return ""
	}
	return normalizeCountryCode(payload.CountryCode)
}

func checkExitRegion(ctx context.Context, client *http.Client) (string, bool, bool, string) {
	var (
		cfLoc   string
		cfIP    string
		cfWarp  string
		cfErr   error
		nonCFIP string
		awsErr  error
		ip2Loc  string
		wg      sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.cloudflare.com/cdn-cgi/trace", nil)
		if err != nil {
			cfErr = err
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			cfErr = err
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			cfErr = fmt.Errorf("cf trace HTTP %d", resp.StatusCode)
			return
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "loc=") {
				cfLoc = normalizeCountryCode(strings.TrimPrefix(line, "loc="))
			} else if strings.HasPrefix(line, "ip=") {
				cfIP = strings.TrimSpace(strings.TrimPrefix(line, "ip="))
			} else if strings.HasPrefix(line, "warp=") {
				cfWarp = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "warp=")))
			}
		}
	}()
	go func() {
		defer wg.Done()
		nonCFIP, awsErr = checkNonCFExitIP(ctx, client)
	}()
	go func() {
		defer wg.Done()
		ip2Loc = checkIP2LocationCountry(ctx, client)
	}()
	wg.Wait()

	isCFShared := (cfWarp != "" && cfWarp != "off") || isCloudflareSharedExitIP(cfIP)
	if awsErr == nil && nonCFIP != "" {
		if isCloudflareSharedExitIP(nonCFIP) {
			isCFShared = true
		} else if cfAddr, err1 := netip.ParseAddr(cfIP); err1 == nil {
			if awsAddr, err2 := netip.ParseAddr(nonCFIP); err2 == nil && cfAddr.Is4() && awsAddr.Is4() && cfAddr != awsAddr {
				isCFShared = true
			}
		}
	}

	// Reject broadcast/anycast IPs whose IP2Location country is unsupported (e.g. HK/CN/EG),
	// which Google Cloud / Antigravity API rejects even when web Gemini reports US.
	if ip2Loc != "" && !isAllowedAICountry(ip2Loc) {
		return ip2Loc, isCFShared, false, "ip2location geo-blocked (" + ip2Loc + ")"
	}

	// For Cloudflare Workers/WARP shared exits, cf-trace hits ProxyIP rather than the
	// actual Google egress IP, so allow them to be validated strictly by 3x Gemini vXmutd
	// and ranked below native/dedicated nodes via CFShared penalty.
	if isCFShared {
		return "", true, true, ""
	}

	if cfErr != nil {
		return "", false, false, cfErr.Error()
	}
	if cfLoc == "" {
		return "", false, false, "empty exit region"
	}
	if !isAllowedAICountry(cfLoc) {
		return cfLoc, false, false, "unsupported exit region " + cfLoc
	}
	return cfLoc, false, true, ""
}

func classifyNodeRegion(tag string) (string, string) {
	lower := " " + strings.ToLower(tag) + " "
	for _, r := range aiRegions {
		for _, kw := range r.Keywords {
			if strings.Contains(lower, kw) {
				return r.Slug, r.Label
			}
		}
	}
	return "other", "其他"
}

// HandleAIFilter serves GET/POST/DELETE /api/jbox/probe/ai-filter.
func (m *Manager) HandleAIFilter(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		m.aiFilter.mu.Lock()
		resp := map[string]any{
			"running":   m.aiFilter.running,
			"checked":   m.aiFilter.checked,
			"total":     m.aiFilter.total,
			"matched":   m.aiFilter.matched,
			"groups":    m.aiFilter.groups,
			"lastRunAt": m.aiFilter.lastRunAt,
			"lastError": m.aiFilter.lastError,
			"results":   m.aiFilter.results,
		}
		m.aiFilter.mu.Unlock()
		writeJSON(w, http.StatusOK, resp)

	case http.MethodDelete:
		m.aiFilter.mu.Lock()
		cancel := m.aiFilter.cancel
		running := m.aiFilter.running
		m.aiFilter.mu.Unlock()
		if running && cancel != nil {
			cancel()
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})

	case http.MethodPost:
		var req struct {
			All bool `json:"all"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req)
		if err := m.startAIFilter(req.All); err != nil {
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "已启动 Gemini & Antigravity 节点筛选"})

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// TriggerAIFilterAsync starts an AI node filter run in the background if AutoOnSub is enabled.
func (m *Manager) TriggerAIFilterAsync() {
	if !m.getAIFilterConfig().AutoOnSub {
		return
	}
	_ = m.startAIFilter(false)
}

// StartAIFilterLoop runs an initial check shortly after startup (if AI groups are missing)
// and periodically re-filters nodes according to AIFilterConfig.IntervalHours.
func (m *Manager) StartAIFilterLoop(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(45 * time.Second):
		cfg := m.getAIFilterConfig()
		if cfg.ScheduleAuto {
			if groups, err := m.store.ListGroups(); err == nil {
				hasAI := false
				for _, g := range groups {
					if g.ID == aiMainGroupID {
						hasAI = true
						break
					}
				}
				if !hasAI {
					_ = m.startAIFilter(false)
				}
			}
		}
	}

	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cfg := m.getAIFilterConfig()
			if !cfg.ScheduleAuto {
				continue
			}
			interval := time.Duration(cfg.IntervalHours) * time.Hour
			if lastRaw, ok, err := m.store.GetKV(aiFilterLastKVKey); err == nil && ok && lastRaw != "" {
				if ts, err := strconv.ParseInt(lastRaw, 10, 64); err == nil {
					if time.Since(time.Unix(ts, 0)) < interval {
						continue
					}
				}
			}
			_ = m.startAIFilter(false)
		}
	}
}

func (m *Manager) startAIFilter(includeAll bool) error {
	if m.ctrlConfig == nil {
		return fmt.Errorf("clash controller unavailable")
	}
	addr, secret := m.ctrlConfig()
	if addr == "" {
		return fmt.Errorf("kernel controller address is empty")
	}

	m.aiFilter.mu.Lock()
	if m.aiFilter.running {
		m.aiFilter.mu.Unlock()
		return fmt.Errorf("AI 节点筛选正在运行中")
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.aiFilter.running = true
	m.aiFilter.checked = 0
	m.aiFilter.total = 0
	m.aiFilter.matched = 0
	m.aiFilter.groups = nil
	m.aiFilter.lastError = ""
	m.aiFilter.results = nil
	m.aiFilter.cancel = cancel
	m.aiFilter.mu.Unlock()

	go m.runAIFilterWorker(ctx, addr, secret, includeAll)
	return nil
}

func (m *Manager) runAIFilterWorker(ctx context.Context, ctrlAddr, secret string, includeAll bool) {
	defer func() {
		m.aiFilter.mu.Lock()
		m.aiFilter.running = false
		m.aiFilter.lastRunAt = time.Now().UTC().Format(time.RFC3339)
		m.aiFilter.cancel = nil
		m.aiFilter.mu.Unlock()
	}()

	nodes, err := m.store.ListNodes(true)
	if err != nil {
		m.aiFilter.mu.Lock()
		m.aiFilter.lastError = err.Error()
		m.aiFilter.mu.Unlock()
		return
	}

	candidates := nodes

	m.aiFilter.mu.Lock()
	m.aiFilter.total = len(candidates)
	m.aiFilter.mu.Unlock()

	// If any subscription nodes are not yet loaded in the running kernel (e.g. just added),
	// restart the core first so all subscriptions participate in AI filtering.
	if fn := m.getOnAutoRestart(); fn != nil && m.hasUnloadedNodes(ctrlAddr, secret, candidates) {
		m.setAIFilterStatus("正在重启内核以加载新订阅节点...")
		fn()
		m.waitControllerReady(ctx, ctrlAddr, secret, 12*time.Second)
	}

	// Fast batch liveness pre-check across all nodes so dead nodes don't stall HTTPS checks.
	var aliveMap map[string]int
	hasAliveMap := false
	if !includeAll {
		if d, ok := m.probeGroupDelays(ctrlAddr, secret); ok {
			aliveMap = d
			hasAliveMap = true
		}
	}

	results := make([]AINodeResult, len(candidates))
	jobs := make(chan int, len(candidates))
	for i := range candidates {
		jobs <- i
	}
	close(jobs)

	var resMu sync.Mutex
	var wg sync.WaitGroup
	workers := aiProbeWorkers
	if len(candidates) < workers {
		workers = len(candidates)
	}
	if workers < 1 {
		workers = 1
	}

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			selector := fmt.Sprintf("__AI_PROBE_%d__", workerID)
			proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", aiProbeBasePort+workerID))
			probeTransport := &http.Transport{
				Proxy:             http.ProxyURL(proxyURL),
				DisableKeepAlives: true,
			}
			defer probeTransport.CloseIdleConnections()
			probeClient := &http.Client{
				Timeout:   6 * time.Second,
				Transport: probeTransport,
				CheckRedirect: func(req *http.Request, via []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}

			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				n := candidates[idx]
				_, label := classifyNodeRegion(n.Tag)
				res := AINodeResult{
					Tag:       n.Tag,
					Region:    label,
					Protocol:  n.Protocol,
					LatencyMs: n.LatencyMs,
				}
				if hasAliveMap && aliveMap[n.Tag] > 0 {
					res.LatencyMs = aliveMap[n.Tag]
				}

				if hasAliveMap && aliveMap[n.Tag] <= 0 {
					res.Reason = "offline"
				} else if err := m.switchProbeSelector(ctx, ctrlAddr, secret, selector, n.Tag); err != nil {
					res.Reason = "switch selector: " + err.Error()
				} else {
					probeTransport.CloseIdleConnections()
					var (
						loc        string
						isCFShared bool
						regOK      bool
						regReason  string
						gemOK      bool
						gemLoc     string
						gemJitter  int
						gemAvgMs   int
						gemReason  string
						agOK       bool
						agReason   string
						cwg        sync.WaitGroup
					)
					cwg.Add(3)
					go func() {
						defer cwg.Done()
						loc, isCFShared, regOK, regReason = checkExitRegion(ctx, probeClient)
					}()
					go func() {
						defer cwg.Done()
						gemOK, gemLoc, gemAvgMs, gemJitter, gemReason = checkGeminiAccess(ctx, probeClient)
					}()
					go func() {
						defer cwg.Done()
						agOK, agReason = checkAntigravityAccess(ctx, probeClient)
					}()
					cwg.Wait()

					res.CFShared = isCFShared
					if !regOK {
						res.Reason = "region: " + regReason
					} else if !isCFShared && loc != "" && gemLoc != "" && normalizeCountryCode(loc) != normalizeCountryCode(gemLoc) {
						res.Reason = fmt.Sprintf("region mismatch (exit=%s google=%s)", loc, gemLoc)
					} else {
						effectiveLoc := loc
						if gemLoc != "" {
							effectiveLoc = gemLoc
						}
						if _, rLabel, ok := mapCountryCodeToRegion(effectiveLoc); ok {
							res.Region = rLabel
						}
						res.Gemini = gemOK
						res.Antigravity = agOK
						res.JitterMs = gemJitter
						if res.LatencyMs <= 0 && gemAvgMs > 0 {
							res.LatencyMs = gemAvgMs
						}
						if !gemOK {
							res.Reason = "gemini: " + gemReason
						} else if !agOK {
							res.Reason = "antigravity: " + agReason
						}
					}
				}

				resMu.Lock()
				results[idx] = res
				resMu.Unlock()

				m.aiFilter.mu.Lock()
				m.aiFilter.checked++
				if res.Gemini && res.Antigravity {
					m.aiFilter.matched++
				}
				m.aiFilter.mu.Unlock()
			}
		}(w)
	}
	wg.Wait()

	if ctx.Err() != nil {
		m.aiFilter.mu.Lock()
		m.aiFilter.lastError = "已取消"
		m.aiFilter.mu.Unlock()
		return
	}

	cfg := m.getAIFilterConfig()
	renames := map[string]string{}
	usedTags := map[string]bool{}
	for _, n := range nodes {
		usedTags[n.Tag] = true
	}

	regionResults := map[string][]AINodeResult{}
	regionLabels := map[string]string{}
	for i := range results {
		res := &results[i]
		if res.Tag == "" {
			continue
		}
		slug, label := classifyNodeRegion(res.Region)
		if slug == "other" && res.Region != "" && res.Region != "其他" {
			for _, r := range aiRegions {
				if r.Label == res.Region {
					slug, label = r.Slug, r.Label
					break
				}
			}
		} else if res.Region != "" {
			label = res.Region
		}

		if cfg.RenameToRealRegion && slug != "other" && res.Reason != "offline" {
			newTag := formatRealRegionTag(res.Tag, slug, label)
			if newTag != res.Tag && !usedTags[newTag] {
				usedTags[newTag] = true
				renames[res.Tag] = newTag
				res.Tag = newTag
			}
		}

		if !res.Gemini || !res.Antigravity {
			continue
		}
		regionResults[slug] = append(regionResults[slug], *res)
		regionLabels[slug] = label
	}

	regionNodes := map[string][]string{}
	for slug, list := range regionResults {
		sort.Slice(list, func(i, j int) bool {
			si := aiNodeStabilityScore(list[i])
			sj := aiNodeStabilityScore(list[j])
			if si != sj {
				return si < sj
			}
			return list[i].Tag < list[j].Tag
		})
		tags := make([]string, 0, len(list))
		for _, item := range list {
			tags = append(tags, item.Tag)
		}
		regionNodes[slug] = tags
	}

	if len(renames) > 0 && m.store != nil {
		_ = m.store.RenameNodesByTag(renames)
	}

	m.aiFilter.mu.Lock()
	m.aiFilter.results = results
	m.aiFilter.mu.Unlock()

	createdGroups, err := m.syncAIGroups(regionNodes, regionLabels)
	m.aiFilter.mu.Lock()
	if err != nil {
		m.aiFilter.lastError = err.Error()
	} else {
		m.aiFilter.groups = createdGroups
	}
	m.aiFilter.mu.Unlock()

	if err == nil {
		if m.store != nil {
			_ = m.store.SetKV(aiFilterLastKVKey, strconv.FormatInt(time.Now().Unix(), 10))
		}
		if autoRestart := m.getOnAutoRestart(); m.getAIFilterConfig().AutoRestart && autoRestart != nil {
			autoRestart()
		} else if fn := m.getOnGroupsUpdated(); fn != nil {
			fn()
		}
	}
}

func (m *Manager) setAIFilterStatus(msg string) {
	m.aiFilter.mu.Lock()
	m.aiFilter.lastError = ""
	m.aiFilter.mu.Unlock()
	_ = msg
}

func (m *Manager) hasUnloadedNodes(addr, secret string, nodes []storage.Node) bool {
	if len(nodes) == 0 || addr == "" {
		return false
	}
	u := fmt.Sprintf("http://%s/proxies", addr)
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return false
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var payload struct {
		Proxies map[string]any `json:"proxies"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&payload) != nil {
		return false
	}
	for _, n := range nodes {
		if _, ok := payload.Proxies[n.Tag]; !ok {
			return true
		}
	}
	return false
}

func (m *Manager) waitControllerReady(ctx context.Context, addr, secret string, maxWait time.Duration) {
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return
		}
		u := fmt.Sprintf("http://%s/proxies", addr)
		if req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil); err == nil {
			if secret != "" {
				req.Header.Set("Authorization", "Bearer "+secret)
			}
			if resp, err := m.client.Do(req); err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return
				}
			}
		}
		time.Sleep(800 * time.Millisecond)
	}
}

func (m *Manager) switchProbeSelector(ctx context.Context, addr, secret, selector, tag string) error {
	u := fmt.Sprintf("http://%s/proxies/%s", addr, url.PathEscape(selector))
	body, _ := json.Marshal(map[string]string{"name": tag})
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func extractGeminiCountryCode(body string) string {
	const key = `"vXmutd":"`
	idx := strings.Index(body, key)
	if idx < 0 {
		return ""
	}
	sub := body[idx+len(key):]
	if len(sub) > 64 {
		sub = sub[:64]
	}
	for _, pat := range []string{`%.@.\"`, `%.@."`} {
		if p := strings.Index(sub, pat); p >= 0 {
			rest := sub[p+len(pat):]
			if len(rest) >= 2 && rest[0] >= 'A' && rest[0] <= 'Z' && rest[1] >= 'A' && rest[1] <= 'Z' {
				return rest[:2]
			}
		}
	}
	return ""
}

const geminiProbeAttempts = 3

type geminiProbeSample struct {
	ok        bool
	loc       string
	elapsedMs int
	reason    string
}

func evaluateGeminiSamples(samples []geminiProbeSample) (bool, string, string) {
	firstLoc := ""
	for _, s := range samples {
		if !s.ok {
			return false, s.loc, s.reason
		}
		loc := normalizeCountryCode(s.loc)
		if loc == "" {
			return false, "", "missing google country code"
		}
		if !isAllowedAICountry(loc) {
			return false, loc, "google geo-blocked (" + loc + ")"
		}
		if firstLoc == "" {
			firstLoc = loc
		} else if loc != firstLoc {
			return false, "", fmt.Sprintf("inconsistent google geo (%s/%s)", firstLoc, loc)
		}
	}
	if firstLoc == "" {
		return false, "", "missing google country code"
	}
	return true, firstLoc, ""
}

func summarizeGeminiTiming(samples []geminiProbeSample) (avgMs, jitterMs int) {
	if len(samples) == 0 {
		return 0, 0
	}
	minMs, maxMs, sum, count := 0, 0, 0, 0
	for _, s := range samples {
		if s.elapsedMs <= 0 {
			continue
		}
		if count == 0 || s.elapsedMs < minMs {
			minMs = s.elapsedMs
		}
		if s.elapsedMs > maxMs {
			maxMs = s.elapsedMs
		}
		sum += s.elapsedMs
		count++
	}
	if count == 0 {
		return 0, 0
	}
	return sum / count, maxMs - minMs
}

func checkGeminiOnce(ctx context.Context, client *http.Client) geminiProbeSample {
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://gemini.google.com/app", nil)
	if err != nil {
		return geminiProbeSample{reason: err.Error()}
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := client.Do(req)
	if err != nil {
		return geminiProbeSample{reason: err.Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if loc := strings.ToLower(resp.Header.Get("Location")); loc != "" {
			if strings.Contains(loc, "/faq") || strings.Contains(loc, "support.google.com/gemini") || strings.Contains(loc, "sorry/index") || strings.Contains(loc, "unavailable") {
				return geminiProbeSample{reason: "geo-blocked redirect"}
			}
		}
		return geminiProbeSample{reason: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	elapsed := int(time.Since(start).Milliseconds())
	body := string(raw)
	lower := strings.ToLower(body)
	for _, blocked := range []string{
		"not available in your country",
		"isn't currently supported",
		"is not supported in your region",
		"our systems have detected unusual traffic",
	} {
		if strings.Contains(lower, blocked) {
			return geminiProbeSample{elapsedMs: elapsed, reason: "blocked page content"}
		}
	}

	// Verify Google's own server-side GeoIP country code embedded in WIZ_global_data.vXmutd
	// and require the Gemini-eligible feature flag (45631641).
	googleLoc := normalizeCountryCode(extractGeminiCountryCode(body))
	if googleLoc == "" {
		return geminiProbeSample{elapsedMs: elapsed, reason: "missing google country code"}
	}
	if !isAllowedAICountry(googleLoc) {
		return geminiProbeSample{loc: googleLoc, elapsedMs: elapsed, reason: "google geo-blocked (" + googleLoc + ")"}
	}
	if !strings.Contains(body, "45631641") {
		return geminiProbeSample{loc: googleLoc, elapsedMs: elapsed, reason: "gemini feature flag missing"}
	}
	return geminiProbeSample{ok: true, loc: googleLoc, elapsedMs: elapsed}
}

func checkGeminiAccess(ctx context.Context, client *http.Client) (bool, string, int, int, string) {
	// Run 3 fresh-connection checks concurrently to catch dual-stack IPv4/IPv6 nodes
	// whose IPv4 is US while IPv6 is classified by Google as IR/RU/HK/ZZ.
	samples := make([]geminiProbeSample, geminiProbeAttempts)
	var wg sync.WaitGroup
	for i := 0; i < geminiProbeAttempts; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			samples[idx] = checkGeminiOnce(ctx, client)
		}(i)
	}
	wg.Wait()
	ok, loc, reason := evaluateGeminiSamples(samples)
	avgMs, jitterMs := summarizeGeminiTiming(samples)
	return ok, loc, avgMs, jitterMs, reason
}

func checkAntigravityAccess(ctx context.Context, client *http.Client) (bool, string) {
	targets := []string{
		"https://antigravity.google",
		"https://daily-cloudcode-pa.googleapis.com/",
	}
	errs := make([]string, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		go func(idx int, u string) {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			if err != nil {
				errs[idx] = err.Error()
				return
			}
			req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
			resp, err := client.Do(req)
			if err != nil {
				errs[idx] = err.Error()
				return
			}
			loc := strings.ToLower(resp.Header.Get("Location"))
			resp.Body.Close()
			if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnavailableForLegalReasons || resp.StatusCode >= 500 {
				errs[idx] = fmt.Sprintf("%s HTTP %d", u, resp.StatusCode)
				return
			}
			if strings.Contains(loc, "sorry/index") {
				errs[idx] = "captcha redirect"
			}
		}(i, target)
	}
	wg.Wait()
	for _, e := range errs {
		if e != "" {
			return false, e
		}
	}
	return true, ""
}

func (m *Manager) syncAIGroups(regionNodes map[string][]string, regionLabels map[string]string) ([]string, error) {
	existing, err := m.store.ListGroups()
	if err != nil {
		return nil, err
	}

	merged := make([]storage.Group, 0, len(existing)+len(regionNodes)+1)
	for _, g := range existing {
		if strings.HasPrefix(g.ID, aiRegionPrefix) || g.ID == aiMainGroupID {
			continue
		}
		merged = append(merged, g)
	}

	var mainMembers []string
	var groupNames []string

	orderedSlugs := make([]string, 0, len(aiRegions)+1)
	for _, r := range aiRegions {
		orderedSlugs = append(orderedSlugs, r.Slug)
	}
	orderedSlugs = append(orderedSlugs, "other")

	for _, slug := range orderedSlugs {
		members := regionNodes[slug]
		if len(members) == 0 {
			continue
		}
		label := regionLabels[slug]
		if label == "" {
			label = "其他"
		}
		gid := aiRegionPrefix + slug
		gname := "AI-" + label
		mainMembers = append(mainMembers, gname)

		merged = append(merged, storage.Group{
			ID:       gid,
			Name:     gname,
			Type:     "fallback",
			Mode:     "static",
			Enabled:  true,
			Interval: 300,
			Members:  members,
		})
	}

	if len(mainMembers) > 0 {
		merged = append(merged, storage.Group{
			ID:      aiMainGroupID,
			Name:    aiMainGroupName,
			Type:    "selector",
			Mode:    "static",
			Enabled: true,
			Members: mainMembers,
		})
		groupNames = append([]string{aiMainGroupName}, mainMembers...)
	}

	if err := m.store.ReplaceGroups(merged); err != nil {
		return nil, err
	}
	return groupNames, nil
}
