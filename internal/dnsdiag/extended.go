package dnsdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"jbox/internal/storage"
)

const (
	defaultRegionProbeURL = "https://cloudflare.com/cdn-cgi/trace"
	defaultRegionFallback = "CN"
	dnsFilterConfigKey    = "__internal_dns_filter_config"
	defaultPreviewLimit   = 50
	maxPreviewLimit       = 200
)

// Region probing knobs are variables so tests can shrink the timeout / TTL.
var (
	regionProbeTimeout = 5 * time.Second
	regionCacheTTL     = 10 * time.Minute
)

type regionCacheEntry struct {
	region string
	at     time.Time
}

// HandleDNSFilter serves GET/POST /api/jbox/dns-filter and /apply.
func (m *Manager) HandleDNSFilter(w http.ResponseWriter, r *http.Request) {
	const key = dnsFilterConfigKey
	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req != nil {
			b, _ := json.Marshal(req)
			_ = m.store.SetKV(key, string(b))
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	raw, ok, _ := m.store.GetKV(key)
	if !ok || raw == "" {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "lists": []any{}})
		return
	}
	var out any
	_ = json.Unmarshal([]byte(raw), &out)
	writeJSON(w, http.StatusOK, out)
}

// previewQuery holds parsed /dns-filter/preview parameters.
type previewQuery struct {
	search string
	result string
	limit  int
}

// parsePreviewQuery reads search/result/limit from the URL query and, for
// POST/PUT requests, also from a JSON or form-encoded body. Body values take
// precedence when non-empty.
func parsePreviewQuery(r *http.Request) previewQuery {
	var out previewQuery
	q := r.URL.Query()
	out.search = q.Get("search")
	out.result = q.Get("result")
	if v := q.Get("limit"); v != "" {
		out.limit, _ = strconv.Atoi(v)
	}
	if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
		if r.Body != nil {
			body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err == nil {
				body = bytes.TrimSpace(body)
				if len(body) > 0 {
					if body[0] == '{' {
						var obj map[string]any
						if json.Unmarshal(body, &obj) == nil {
							if s, ok := obj["search"].(string); ok && s != "" {
								out.search = s
							}
							if s, ok := obj["result"].(string); ok && s != "" {
								out.result = s
							}
							switch v := obj["limit"].(type) {
							case float64:
								if v > 0 {
									out.limit = int(v)
								}
							case string:
								if n, err := strconv.Atoi(v); err == nil && n > 0 {
									out.limit = n
								}
							}
						}
					} else if vals, err := url.ParseQuery(string(body)); err == nil {
						if s := vals.Get("search"); s != "" {
							out.search = s
						}
						if s := vals.Get("result"); s != "" {
							out.result = s
						}
						if s := vals.Get("limit"); s != "" {
							if n, err := strconv.Atoi(s); err == nil && n > 0 {
								out.limit = n
							}
						}
					}
				}
			}
		}
	}
	if out.limit <= 0 {
		out.limit = defaultPreviewLimit
	}
	if out.limit > maxPreviewLimit {
		out.limit = maxPreviewLimit
	}
	return out
}

// HandlePreview serves GET/POST /api/jbox/dns-filter/preview.
func (m *Manager) HandlePreview(w http.ResponseWriter, r *http.Request) {
	pq := parsePreviewQuery(r)

	records := []storage.DNSFilterRecord{}
	var total, blocked, allowed int
	var err error

	if m.LiveLogProvider != nil {
		recs, liveTotal, liveBlocked, liveAllowed := m.LiveLogProvider(pq.search, pq.result, pq.limit)
		if liveTotal > 0 {
			if len(recs) > pq.limit {
				recs = recs[:pq.limit]
			}
			if recs == nil {
				recs = []storage.DNSFilterRecord{}
			}
			records = recs
			total, blocked, allowed = liveTotal, liveBlocked, liveAllowed
		}
	}
	if total == 0 && m.store != nil {
		var recs []storage.DNSFilterRecord
		recs, total, err = m.store.ListDNSFilterRecords(pq.search, pq.result, 1, pq.limit)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if recs == nil {
			recs = []storage.DNSFilterRecord{}
		}
		records = recs
		switch pq.result {
		case "block":
			blocked, allowed = total, 0
		case "allow":
			blocked, allowed = 0, total
		default:
			_, blocked, err = m.store.ListDNSFilterRecords(pq.search, "block", 1, 1)
			if err != nil {
				blocked = 0
			}
			if blocked > total {
				blocked = total
			}
			allowed = total - blocked
		}
	}

	rules := []any{}
	ruleCount := 0
	if m.store != nil {
		if raw, ok, kvErr := m.store.GetKV(dnsFilterConfigKey); kvErr == nil && ok && strings.TrimSpace(raw) != "" {
			all := extractRuleEntries(raw)
			ruleCount = len(all)
			if ruleCount > maxPreviewLimit {
				rules = all[:maxPreviewLimit]
			} else if all != nil {
				rules = all
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"records":   records,
		"total":     total,
		"blocked":   blocked,
		"allowed":   allowed,
		"rules":     rules,
		"ruleCount": ruleCount,
	})
}

// extractRuleEntries parses the stored DNS filter config JSON and returns
// rule entries from the known rule-bearing fields. It is intentionally
// tolerant of different config shapes.
func extractRuleEntries(raw string) []any {
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return []any{}
	}
	var out []any
	var walk func(v any, depth int)
	appendValue := func(v any) {
		switch t := v.(type) {
		case string:
			for _, line := range strings.Split(t, "\n") {
				line = strings.TrimSpace(line)
				if line != "" {
					out = append(out, line)
				}
			}
		case nil:
		default:
			out = append(out, t)
		}
	}
	ruleKeys := map[string]bool{
		"rules": true, "customrules": true, "custom_rules": true,
		"entries": true, "domains": true, "blocklist": true,
		"allowlist": true, "rulelist": true, "rule_list": true,
	}
	walk = func(v any, depth int) {
		if depth > 5 {
			return
		}
		switch t := v.(type) {
		case []any:
			for _, item := range t {
				walk(item, depth+1)
			}
		case map[string]any:
			for k, val := range t {
				lk := strings.ToLower(k)
				if ruleKeys[lk] {
					if arr, ok := val.([]any); ok {
						for _, item := range arr {
							if obj, ok := item.(map[string]any); ok {
								walk(obj, depth+1)
								continue
							}
							appendValue(item)
						}
					} else {
						appendValue(val)
					}
					continue
				}
				if lk == "lists" || lk == "list" {
					if arr, ok := val.([]any); ok {
						for _, item := range arr {
							if obj, ok := item.(map[string]any); ok {
								// Prefer explicit rule fields inside each list; fall back
								// to embedded content text.
								before := len(out)
								walk(obj, depth+1)
								if len(out) == before {
									if content, ok := obj["content"].(string); ok {
										appendValue(content)
									}
								}
								continue
							}
							appendValue(item)
						}
					}
					continue
				}
			}
		}
	}
	walk(parsed, 0)
	if out == nil {
		out = []any{}
	}
	return out
}

// parseResolvConf extracts non-loopback nameserver IPs from resolv.conf
// content, ignoring comments and duplicates while preserving order.
func parseResolvConf(content string) []string {
	var servers []string
	seen := map[string]struct{}{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if idx := strings.IndexAny(line, "#;"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "nameserver" {
			continue
		}
		ipStr := strings.TrimSpace(fields[1])
		if idx := strings.IndexByte(ipStr, '%'); idx >= 0 {
			ipStr = ipStr[:idx]
		}
		ip := net.ParseIP(ipStr)
		if ip == nil {
			continue
		}
		if ip.IsLoopback() || ip.IsUnspecified() || strings.HasPrefix(ipStr, "127.") {
			continue
		}
		if _, dup := seen[ipStr]; dup {
			continue
		}
		seen[ipStr] = struct{}{}
		servers = append(servers, ipStr)
	}
	return servers
}

// HandleWAN serves GET /api/jbox/dns/wan.
func (m *Manager) HandleWAN(w http.ResponseWriter, r *http.Request) {
	var servers []string
	if data, err := os.ReadFile("/etc/resolv.conf"); err == nil {
		servers = parseResolvConf(string(data))
	}
	if len(servers) == 0 {
		servers = []string{"223.5.5.5", "119.29.29.29"}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"servers": servers,
	})
}

// HandleRegionDetect serves POST /api/jbox/dns/region-detect.
// It probes the real egress region via an HTTP trace endpoint, caches the
// result for regionCacheTTL, and falls back to "CN" with fallback=true only
// when the network probe fails.
func (m *Manager) HandleRegionDetect(w http.ResponseWriter, r *http.Request) {
	force := r.Method == http.MethodPost || r.Method == http.MethodPut
	region, cached, fallback := m.detectRegion(r.Context(), force)
	writeJSON(w, http.StatusOK, map[string]any{
		"region":   region,
		"cached":   cached,
		"fallback": fallback,
	})
}

// detectRegion returns (region, cached, fallback).
func (m *Manager) detectRegion(ctx context.Context, force bool) (string, bool, bool) {
	if !force {
		m.regionMu.Lock()
		if m.regionCache.region != "" && time.Since(m.regionCache.at) < regionCacheTTL {
			region := m.regionCache.region
			m.regionMu.Unlock()
			return region, true, false
		}
		m.regionMu.Unlock()
	}
	region, err := m.probeRegion(ctx)
	if err != nil || region == "" {
		log.Printf("dnsdiag: region probe failed, falling back to %s: %v", defaultRegionFallback, err)
		return defaultRegionFallback, false, true
	}
	m.regionMu.Lock()
	m.regionCache = regionCacheEntry{region: region, at: time.Now()}
	m.regionMu.Unlock()
	return region, false, false
}

// probeRegion fetches the configured trace URL and extracts "loc=<CC>".
func (m *Manager) probeRegion(ctx context.Context) (string, error) {
	probeURL := strings.TrimSpace(m.RegionProbeURL)
	if probeURL == "" {
		probeURL = defaultRegionProbeURL
	}
	timeout := regionProbeTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		return "", fmt.Errorf("build region probe request: %w", err)
	}
	client := m.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("region probe request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("region probe status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", fmt.Errorf("read region probe body: %w", err)
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "loc=") {
			continue
		}
		loc := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(line, "loc=")))
		if !isRegionCode(loc) {
			return "", fmt.Errorf("invalid region code %q", loc)
		}
		return loc, nil
	}
	return "", errors.New("loc field not found in region probe response")
}

func isRegionCode(s string) bool {
	if len(s) != 2 {
		return false
	}
	for _, c := range s {
		if c < 'A' || c > 'Z' {
			return false
		}
	}
	return true
}
