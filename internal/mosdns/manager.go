package mosdns

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"jbox/internal/storage"
)

const kvConfigKey = "__internal_mosdns_config"
const kvRuleMetaKey = "__internal_mosdns_rule_meta"

var adblockDomainRe = regexp.MustCompile(`^\|\|([^/^\s]+)\^$`)

var ruleUpdateMirrors = []string{
	"https://ghfast.top/",
	"https://gh-proxy.com/",
}

type ruleSource struct {
	Name     string
	Filename string
	URL      string
	MinLines int
	Mode     string // "raw" or "adblock"
}

var defaultRuleSources = []ruleSource{
	{
		Name:     "adlist",
		Filename: "adlist.txt",
		URL:      "https://raw.githubusercontent.com/hagezi/dns-blocklists/main/adblock/light.txt",
		MinLines: 10000,
		Mode:     "adblock",
	},
	{
		Name:     "geosite_cn",
		Filename: "geosite_cn.txt",
		URL:      "https://raw.githubusercontent.com/Loyalsoldier/v2ray-rules-dat/release/direct-list.txt",
		MinLines: 50000,
		Mode:     "raw",
	},
	{
		Name:     "geoip_cn",
		Filename: "geoip_cn.txt",
		URL:      "https://raw.githubusercontent.com/Hackl0us/GeoIP2-CN/release/CN-ip-cidr.txt",
		MinLines: 1000,
		Mode:     "raw",
	},
	{
		Name:     "geosite_noncn",
		Filename: "geosite_noncn.txt",
		URL:      "https://raw.githubusercontent.com/Loyalsoldier/v2ray-rules-dat/release/proxy-list.txt",
		MinLines: 10000,
		Mode:     "raw",
	},
}

// MetricsSnapshot holds parsed Prometheus counters from MosDNS /metrics.
type MetricsSnapshot struct {
	Available    bool    `json:"available"`
	TotalQueries int64   `json:"totalQueries"`
	ErrorQueries int64   `json:"errorQueries"`
	CacheQueries int64   `json:"cacheQueries"`
	CacheHits    int64   `json:"cacheHits"`
	CacheLazyHit int64   `json:"cacheLazyHits"`
	CacheSize    int64   `json:"cacheSize"`
	CacheHitRate float64 `json:"cacheHitRate"`
	AvgLatencyMs float64 `json:"avgLatencyMs"`
}

// RuleFileStat describes a managed MosDNS rule file on disk.
type RuleFileStat struct {
	Name      string `json:"name"`
	Filename  string `json:"filename"`
	Lines     int    `json:"lines"`
	SizeBytes int64  `json:"sizeBytes"`
	UpdatedAt string `json:"updatedAt"`
}

// QueryLogEntry represents one structured DNS query record parsed from mosdns.log.
type QueryLogEntry struct {
	Time    string `json:"time"`
	Client  string `json:"client"`
	Domain  string `json:"domain"`
	QType   string `json:"qtype"`
	Action  string `json:"action"` // local, remote, block_ad, block_custom, block_qtype65, block_ipv6
	Tag     string `json:"tag"`
	RCode   int    `json:"rcode"`
	Elapsed string `json:"elapsed"`
	Blocked bool   `json:"blocked"`
}

// LogSummary summarizes recent parsed DNS queries.
type LogSummary struct {
	Total       int `json:"total"`
	Local       int `json:"local"`
	Remote      int `json:"remote"`
	Blocked     int `json:"blocked"`
	BlockedAd   int `json:"blockedAd"`
	BlockedUser int `json:"blockedCustom"`
	BlockedQ65  int `json:"blockedQtype65"`
}

type ruleUpdateMeta struct {
	LastUpdateAt    string `json:"lastUpdateAt"`
	LastUpdateError string `json:"lastUpdateError"`
	UpdatedCount    int    `json:"updatedCount"`
}

// Manager manages the built-in MosDNS daemon, config, rules, metrics, and query logs.
type Manager struct {
	rootDir      string
	platform     string
	store        *storage.Store
	getMixedPort func() int

	mu       sync.Mutex
	updating bool
	devRun   bool
}

// NewManager creates a MosDNS Manager.
func NewManager(rootDir, platform string, store *storage.Store, getMixedPort func() int) *Manager {
	return &Manager{
		rootDir:      rootDir,
		platform:     platform,
		store:        store,
		getMixedPort: getMixedPort,
	}
}

func (m *Manager) dataDir() string    { return filepath.Join(m.rootDir, "data", "mosdns") }
func (m *Manager) rulesDir() string   { return filepath.Join(m.dataDir(), "rules") }
func (m *Manager) seedDir() string    { return filepath.Join(m.rootDir, "etc", "mosdns-seed") }
func (m *Manager) configPath() string { return filepath.Join(m.rootDir, "etc", "mosdns", "config.yaml") }
func (m *Manager) logPath() string    { return filepath.Join(m.dataDir(), "mosdns.log") }
func (m *Manager) binaryPath() string { return filepath.Join(m.rootDir, "bin", "mosdns") }

func (m *Manager) ctlScript() (string, bool) {
	p := filepath.Join(m.rootDir, "debian", "bin", "jbox-mosdns-ctl")
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		return p, true
	}
	return "", false
}

func (m *Manager) mixedPort() int {
	if m.getMixedPort != nil {
		if p := m.getMixedPort(); p > 0 {
			return p
		}
	}
	return 7890
}

// GetConfig loads the saved MosDNS config or defaults.
func (m *Manager) GetConfig() Config {
	cfg := DefaultConfig()
	if m.store != nil {
		if raw, ok, err := m.store.GetKV(kvConfigKey); err == nil && ok && raw != "" {
			_ = json.Unmarshal([]byte(raw), &cfg)
		}
	}
	cfg.normalize()
	return cfg
}

// SaveConfig persists config, writes rule/YAML files, and reconciles service state.
func (m *Manager) SaveConfig(cfg Config) error {
	cfg.normalize()
	if m.store != nil {
		b, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		if err := m.store.SetKV(kvConfigKey, string(b)); err != nil {
			return err
		}
	}
	if err := m.WriteFiles(cfg); err != nil {
		return err
	}
	if cfg.Enabled {
		_, _ = m.Control("enable")
		_, err := m.Control("restart")
		return err
	}
	_, _ = m.Control("stop")
	_, _ = m.Control("disable")
	return nil
}

// EnsureSetup initializes seed rules and config.yaml on panel startup.
func (m *Manager) EnsureSetup() error {
	cfg := m.GetConfig()
	return m.WriteFiles(cfg)
}

// WriteFiles ensures seed rule files exist, writes custom lists, and generates config.yaml.
func (m *Manager) WriteFiles(cfg Config) error {
	cfg.normalize()
	if err := os.MkdirAll(m.rulesDir(), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.configPath()), 0o755); err != nil {
		return err
	}

	// Copy bundled seed rules if target rule files do not exist yet.
	for _, src := range defaultRuleSources {
		dst := filepath.Join(m.rulesDir(), src.Filename)
		if info, err := os.Stat(dst); err != nil || info.Size() == 0 {
			seed := filepath.Join(m.seedDir(), src.Filename)
			if data, rerr := os.ReadFile(seed); rerr == nil && len(data) > 0 {
				_ = os.WriteFile(dst, data, 0o644)
			} else if err != nil {
				_ = os.WriteFile(dst, []byte{}, 0o644)
			}
		}
	}

	writeTextList := func(filename, raw string) error {
		lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
		var cleaned []string
		for _, ln := range lines {
			ln = strings.TrimSpace(ln)
			if ln == "" || strings.HasPrefix(ln, "#") {
				continue
			}
			cleaned = append(cleaned, ln)
		}
		content := ""
		if len(cleaned) > 0 {
			content = strings.Join(cleaned, "\n") + "\n"
		}
		return os.WriteFile(filepath.Join(m.rulesDir(), filename), []byte(content), 0o644)
	}

	if err := writeTextList("whitelist.txt", cfg.Whitelist); err != nil {
		return err
	}
	if err := writeTextList("blacklist.txt", cfg.Blacklist); err != nil {
		return err
	}
	if err := writeTextList("hosts.txt", cfg.Hosts); err != nil {
		return err
	}

	yml, err := BuildConfigYAML(cfg, m.dataDir(), m.mixedPort())
	if err != nil {
		return err
	}
	tmpPath := m.configPath() + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(yml), 0o644); err != nil {
		return err
	}
	return os.Rename(tmpPath, m.configPath())
}

// Control executes start/stop/restart/enable/disable/status against jbox-mosdns-ctl.
func (m *Manager) Control(action string) (string, error) {
	if runtime.GOOS != "linux" {
		m.mu.Lock()
		defer m.mu.Unlock()
		switch action {
		case "start", "restart":
			m.devRun = true
			return "active", nil
		case "stop":
			m.devRun = false
			return "inactive", nil
		case "status":
			if m.devRun {
				return "active", nil
			}
			return "inactive", nil
		default:
			return "ok", nil
		}
	}
	if action == "start" || action == "restart" || action == "enable" {
		_ = m.WriteFiles(m.GetConfig())
		m.ensureSystemdUnit()
	}
	ctl, ok := m.ctlScript()
	if !ok {
		cmd := exec.Command("systemctl", action, "jbox-mosdns.service")
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	cmd := exec.Command(ctl, action)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (m *Manager) ensureSystemdUnit() {
	if runtime.GOOS != "linux" {
		return
	}
	dst := "/etc/systemd/system/jbox-mosdns.service"
	if _, err := os.Stat(dst); err == nil {
		return
	}
	src := filepath.Join(m.rootDir, "debian", "systemd", "jbox-mosdns.service")
	if data, err := os.ReadFile(src); err == nil {
		if os.WriteFile(dst, data, 0o644) == nil {
			_ = exec.Command("systemctl", "daemon-reload").Run()
		}
	}
}

// IsRunning reports whether jbox-mosdns is currently active.
func (m *Manager) IsRunning() bool {
	out, err := m.Control("status")
	return err == nil && (strings.TrimSpace(out) == "active" || strings.Contains(out, "running"))
}

// BinaryVersion returns the installed mosdns version string.
func (m *Manager) BinaryVersion() string {
	bin := m.binaryPath()
	if _, err := os.Stat(bin); err != nil {
		return "not-installed"
	}
	if runtime.GOOS != "linux" {
		return "v5.3.4 (linux-amd64 bundled)"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "version").CombinedOutput()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func (m *Manager) memoryMB() float64 {
	if runtime.GOOS != "linux" {
		return 0
	}
	out, err := exec.Command("pgrep", "-x", "mosdns").Output()
	if err != nil {
		return 0
	}
	pid := strings.Fields(string(out))
	if len(pid) == 0 {
		return 0
	}
	data, err := os.ReadFile("/proc/" + pid[0] + "/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, err := strconv.ParseFloat(fields[1], 64); err == nil {
					return math.Round(kb/1024*10) / 10
				}
			}
		}
	}
	return 0
}

// GetMetrics scrapes MosDNS Prometheus metrics from 127.0.0.1:<apiPort>/metrics.
func (m *Manager) GetMetrics() MetricsSnapshot {
	cfg := m.GetConfig()
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/metrics", cfg.APIPort))
	if err != nil {
		return MetricsSnapshot{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return MetricsSnapshot{}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return MetricsSnapshot{}
	}
	return parsePrometheusMetrics(string(body))
}

func parsePrometheusMetrics(text string) MetricsSnapshot {
	var snap MetricsSnapshot
	snap.Available = true
	var latSum, latCount float64

	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		metric, valStr := fields[0], fields[1]
		val, err := strconv.ParseFloat(valStr, 64)
		if err != nil {
			continue
		}
		switch {
		case strings.HasPrefix(metric, "mosdns_metrics_collector_query_total"):
			snap.TotalQueries = int64(val)
		case strings.HasPrefix(metric, "mosdns_metrics_collector_err_total"):
			snap.ErrorQueries = int64(val)
		case strings.HasPrefix(metric, "mosdns_metrics_collector_response_latency_millisecond_sum"):
			latSum = val
		case strings.HasPrefix(metric, "mosdns_metrics_collector_response_latency_millisecond_count"):
			latCount = val
		case strings.HasPrefix(metric, "mosdns_cache_query_total"):
			snap.CacheQueries = int64(val)
		case strings.HasPrefix(metric, "mosdns_cache_hit_total"):
			snap.CacheHits = int64(val)
		case strings.HasPrefix(metric, "mosdns_cache_lazy_hit_total"):
			snap.CacheLazyHit = int64(val)
		case strings.HasPrefix(metric, "mosdns_cache_size_current"):
			snap.CacheSize = int64(val)
		}
	}
	if snap.CacheQueries > 0 {
		rate := float64(snap.CacheHits) * 100 / float64(snap.CacheQueries)
		if rate > 100 {
			rate = 100
		}
		snap.CacheHitRate = math.Round(rate*10) / 10
	}
	if latCount > 0 {
		snap.AvgLatencyMs = math.Round((latSum/latCount)*100) / 100
	}
	return snap
}

// FlushCache clears the MosDNS lazy_cache via HTTP API (falling back to dump cleanup + restart).
func (m *Manager) FlushCache() error {
	cfg := m.GetConfig()
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/plugins/lazy_cache/flush", cfg.APIPort))
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
	}
	_ = os.Remove(filepath.Join(m.dataDir(), "cache.dump"))
	if m.IsRunning() {
		_, err = m.Control("restart")
		return err
	}
	return nil
}

// RuleStats returns line counts, sizes, and mtimes for all managed rule files.
func (m *Manager) RuleStats() []RuleFileStat {
	out := make([]RuleFileStat, 0, len(defaultRuleSources))
	for _, src := range defaultRuleSources {
		p := filepath.Join(m.rulesDir(), src.Filename)
		st := RuleFileStat{Name: src.Name, Filename: src.Filename}
		if info, err := os.Stat(p); err == nil {
			st.SizeBytes = info.Size()
			st.UpdatedAt = info.ModTime().Format("2006-01-02 15:04:05")
			st.Lines = countLines(p)
		}
		out = append(out, st)
	}
	return out
}

func countLines(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	n := 0
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) != "" {
			n++
		}
	}
	return n
}

func extractAdblockDomains(raw string) string {
	var b strings.Builder
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if m := adblockDomainRe.FindStringSubmatch(line); len(m) == 2 {
			b.WriteString(m[1])
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func (m *Manager) downloadRule(ctx context.Context, rawURL string) ([]byte, error) {
	cfg := m.GetConfig()
	var proxyURL string
	if cfg.CustomProxy != "" {
		proxyURL = cfg.CustomProxy
		if !strings.Contains(proxyURL, "://") {
			proxyURL = "socks5://" + proxyURL
		}
	} else if cfg.UseLocalProxy {
		proxyURL = fmt.Sprintf("socks5://127.0.0.1:%d", m.mixedPort())
	}

	tryFetch := func(targetURL, pURL string) ([]byte, error) {
		tr := &http.Transport{}
		if pURL != "" {
			if parsed, err := url.Parse(pURL); err == nil {
				tr.Proxy = http.ProxyURL(parsed)
			}
		}
		client := &http.Client{Transport: tr, Timeout: 90 * time.Second}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "jbox-mosdns-updater")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	}

	var lastErr error
	if proxyURL != "" {
		if data, err := tryFetch(rawURL, proxyURL); err == nil {
			return data, nil
		} else {
			lastErr = err
		}
	}
	if data, err := tryFetch(rawURL, ""); err == nil {
		return data, nil
	} else {
		lastErr = err
	}
	for _, mirror := range ruleUpdateMirrors {
		if data, err := tryFetch(mirror+rawURL, ""); err == nil {
			return data, nil
		} else {
			lastErr = err
		}
	}
	return nil, lastErr
}

// UpdateRulesNow atomically downloads and validates all rule files, then restarts MosDNS.
func (m *Manager) UpdateRulesNow(ctx context.Context) (int, error) {
	m.mu.Lock()
	if m.updating {
		m.mu.Unlock()
		return 0, fmt.Errorf("规则更新正在进行中")
	}
	m.updating = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.updating = false
		m.mu.Unlock()
	}()

	if err := os.MkdirAll(m.rulesDir(), 0o755); err != nil {
		return 0, err
	}

	updated := 0
	var errs []string
	for _, src := range defaultRuleSources {
		data, err := m.downloadRule(ctx, src.URL)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", src.Name, err))
			continue
		}
		content := string(data)
		if src.Mode == "adblock" {
			content = extractAdblockDomains(content)
		}
		lines := 0
		for _, ln := range strings.Split(content, "\n") {
			if strings.TrimSpace(ln) != "" {
				lines++
			}
		}
		if lines < src.MinLines {
			errs = append(errs, fmt.Sprintf("%s: 仅 %d 行(低于阈值 %d)，保留原文件", src.Name, lines, src.MinLines))
			continue
		}
		target := filepath.Join(m.rulesDir(), src.Filename)
		tmp := target + ".tmp"
		if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", src.Name, err))
			continue
		}
		if err := os.Rename(tmp, target); err != nil {
			_ = os.Remove(tmp)
			errs = append(errs, fmt.Sprintf("%s: %v", src.Name, err))
			continue
		}
		updated++
	}

	meta := ruleUpdateMeta{
		LastUpdateAt:    time.Now().Format("2006-01-02 15:04:05"),
		LastUpdateError: strings.Join(errs, "; "),
		UpdatedCount:    updated,
	}
	if m.store != nil {
		if b, err := json.Marshal(meta); err == nil {
			_ = m.store.SetKV(kvRuleMetaKey, string(b))
		}
	}

	if updated > 0 && m.IsRunning() {
		_, _ = m.Control("restart")
	}
	if len(errs) > 0 && updated == 0 {
		return 0, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return updated, nil
}

func (m *Manager) getRuleMeta() ruleUpdateMeta {
	var meta ruleUpdateMeta
	if m.store != nil {
		if raw, ok, err := m.store.GetKV(kvRuleMetaKey); err == nil && ok && raw != "" {
			_ = json.Unmarshal([]byte(raw), &meta)
		}
	}
	return meta
}

// StartMaintenanceLoop periodically truncates oversized mosdns.log and updates rules when due.
func (m *Manager) StartMaintenanceLoop(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Truncate mosdns.log if > 20MB to keep disk usage bounded.
			if info, err := os.Stat(m.logPath()); err == nil && info.Size() > 20*1024*1024 {
				_ = os.Truncate(m.logPath(), 0)
			}
			cfg := m.GetConfig()
			if !cfg.Enabled || !cfg.AutoUpdate {
				continue
			}
			meta := m.getRuleMeta()
			interval := time.Duration(cfg.UpdateIntervalHours) * time.Hour
			due := true
			if meta.LastUpdateAt != "" {
				if t, err := time.ParseInLocation("2006-01-02 15:04:05", meta.LastUpdateAt, time.Local); err == nil {
					if time.Since(t) < interval {
						due = false
					}
				}
			}
			if due {
				uCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
				_, _ = m.UpdateRulesNow(uCtx)
				cancel()
			}
		}
	}
}

func qtypeName(qtype int) string {
	switch qtype {
	case 1:
		return "A"
	case 2:
		return "NS"
	case 5:
		return "CNAME"
	case 6:
		return "SOA"
	case 12:
		return "PTR"
	case 15:
		return "MX"
	case 16:
		return "TXT"
	case 28:
		return "AAAA"
	case 33:
		return "SRV"
	case 65:
		return "HTTPS"
	default:
		return fmt.Sprintf("TYPE%d", qtype)
	}
}

func classifyLogTag(tag string) (string, bool) {
	switch tag {
	case "forward_local":
		return "local", false
	case "forward_remote":
		return "remote", false
	case "reject_adlist":
		return "block_ad", true
	case "reject_blacklist", "reject_blocklist":
		return "block_custom", true
	case "reject_qtype65":
		return "block_qtype65", true
	case "reject_ipv6":
		return "block_ipv6", true
	default:
		return "", false
	}
}

func parseLogLine(line string) (QueryLogEntry, bool) {
	parts := strings.SplitN(line, "\t", 5)
	if len(parts) < 5 {
		return QueryLogEntry{}, false
	}
	tsStr := parts[0]
	tag := strings.TrimSpace(parts[3])
	action, blocked := classifyLogTag(tag)
	if action == "" {
		return QueryLogEntry{}, false
	}
	var payload struct {
		Client  string `json:"client"`
		QName   string `json:"qname"`
		QType   int    `json:"qtype"`
		RCode   int    `json:"rcode"`
		Elapsed string `json:"elapsed"`
	}
	if err := json.Unmarshal([]byte(parts[4]), &payload); err != nil {
		return QueryLogEntry{}, false
	}
	if payload.QName == "" {
		return QueryLogEntry{}, false
	}
	if t, err := time.Parse("2006-01-02T15:04:05.000-0700", tsStr); err == nil {
		tsStr = t.Format("15:04:05")
	} else if len(tsStr) >= 19 {
		tsStr = tsStr[11:19]
	}
	client := strings.TrimPrefix(payload.Client, "::ffff:")
	domain := strings.TrimSuffix(payload.QName, ".")
	return QueryLogEntry{
		Time:    tsStr,
		Client:  client,
		Domain:  domain,
		QType:   qtypeName(payload.QType),
		Action:  action,
		Tag:     tag,
		RCode:   payload.RCode,
		Elapsed: payload.Elapsed,
		Blocked: blocked,
	}, true
}

// QueryLogs parses recent structured entries from mosdns.log with filtering and summary stats.
func (m *Manager) QueryLogs(search, actionFilter, clientFilter string, limit int) ([]QueryLogEntry, LogSummary, []map[string]any, []map[string]any) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	f, err := os.Open(m.logPath())
	if err != nil {
		return []QueryLogEntry{}, LogSummary{}, []map[string]any{}, []map[string]any{}
	}
	defer f.Close()

	// Read up to last 1.5 MB for fast tail inspection.
	const maxTailBytes = 1536 * 1024
	if info, err := f.Stat(); err == nil && info.Size() > maxTailBytes {
		_, _ = f.Seek(info.Size()-maxTailBytes, io.SeekStart)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxTailBytes+4096))
	if err != nil {
		return []QueryLogEntry{}, LogSummary{}, []map[string]any{}, []map[string]any{}
	}

	lines := strings.Split(string(raw), "\n")
	var summary LogSummary
	blockedCounts := map[string]int{}
	clientCounts := map[string]int{}
	matched := make([]QueryLogEntry, 0, limit)

	search = strings.ToLower(strings.TrimSpace(search))
	actionFilter = strings.TrimSpace(actionFilter)
	clientFilter = strings.TrimSpace(clientFilter)

	// Walk newest-first.
	for i := len(lines) - 1; i >= 0; i-- {
		entry, ok := parseLogLine(lines[i])
		if !ok {
			continue
		}
		summary.Total++
		switch entry.Action {
		case "local":
			summary.Local++
		case "remote":
			summary.Remote++
		case "block_ad":
			summary.Blocked++
			summary.BlockedAd++
			blockedCounts[entry.Domain]++
		case "block_custom":
			summary.Blocked++
			summary.BlockedUser++
			blockedCounts[entry.Domain]++
		case "block_qtype65":
			summary.Blocked++
			summary.BlockedQ65++
		case "block_ipv6":
			summary.Blocked++
		}
		if entry.Client != "" {
			clientCounts[entry.Client]++
		}

		if len(matched) >= limit {
			continue
		}
		if actionFilter != "" && actionFilter != "all" {
			if actionFilter == "blocked" {
				if !entry.Blocked {
					continue
				}
			} else if entry.Action != actionFilter {
				continue
			}
		}
		if clientFilter != "" && entry.Client != clientFilter {
			continue
		}
		if search != "" &&
			!strings.Contains(strings.ToLower(entry.Domain), search) &&
			!strings.Contains(strings.ToLower(entry.Client), search) {
			continue
		}
		matched = append(matched, entry)
	}

	topMap := func(m map[string]int, keyName string, topN int) []map[string]any {
		type kv struct {
			K string
			V int
		}
		arr := make([]kv, 0, len(m))
		for k, v := range m {
			arr = append(arr, kv{k, v})
		}
		sort.Slice(arr, func(i, j int) bool {
			if arr[i].V != arr[j].V {
				return arr[i].V > arr[j].V
			}
			return arr[i].K < arr[j].K
		})
		if len(arr) > topN {
			arr = arr[:topN]
		}
		out := make([]map[string]any, 0, len(arr))
		for _, it := range arr {
			out = append(out, map[string]any{keyName: it.K, "count": it.V})
		}
		return out
	}

	return matched, summary, topMap(blockedCounts, "domain", 8), topMap(clientCounts, "client", 8)
}

// --- HTTP Handlers ---

// HandleConfig serves GET/PUT /api/jbox/mosdns/config.
func (m *Manager) HandleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, m.GetConfig())
	case http.MethodPut, http.MethodPost, http.MethodPatch:
		cfg := m.GetConfig()
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&cfg); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := m.SaveConfig(cfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "config": m.GetConfig()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": m.GetConfig(), "running": m.IsRunning()})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// HandleStatus serves GET /api/jbox/mosdns/status.
func (m *Manager) HandleStatus(w http.ResponseWriter, r *http.Request) {
	cfg := m.GetConfig()
	running := m.IsRunning()
	metrics := MetricsSnapshot{}
	if running {
		metrics = m.GetMetrics()
	}
	_, logSummary, topBlocked, topClients := m.QueryLogs("", "", "", 1)
	m.mu.Lock()
	updating := m.updating
	m.mu.Unlock()
	meta := m.getRuleMeta()

	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":         cfg.Enabled,
		"running":         running,
		"listenPort":      cfg.ListenPort,
		"apiPort":         cfg.APIPort,
		"version":         m.BinaryVersion(),
		"memoryMb":        m.memoryMB(),
		"metrics":         metrics,
		"logSummary":      logSummary,
		"topBlocked":      topBlocked,
		"topClients":      topClients,
		"rules":           m.RuleStats(),
		"updating":        updating,
		"lastUpdateAt":    meta.LastUpdateAt,
		"lastUpdateError": meta.LastUpdateError,
	})
}

// HandleAction serves POST /api/jbox/mosdns/action.
func (m *Manager) HandleAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	switch req.Action {
	case "start", "stop", "restart":
		out, err := m.Control(req.Action)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error(), "output": out})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "running": m.IsRunning(), "output": out})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported action"})
	}
}

// HandleFlushCache serves POST /api/jbox/mosdns/flush-cache.
func (m *Manager) HandleFlushCache(w http.ResponseWriter, r *http.Request) {
	if err := m.FlushCache(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// HandleUpdateRules serves POST /api/jbox/mosdns/update-rules.
func (m *Manager) HandleUpdateRules(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	updated, err := m.UpdateRulesNow(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "updated": updated, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": updated, "rules": m.RuleStats()})
}

// HandleLogs serves GET /api/jbox/mosdns/logs.
func (m *Manager) HandleLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	entries, summary, topBlocked, topClients := m.QueryLogs(q.Get("search"), q.Get("action"), q.Get("client"), limit)
	writeJSON(w, http.StatusOK, map[string]any{
		"records":    entries,
		"summary":    summary,
		"topBlocked": topBlocked,
		"topClients": topClients,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
