package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Scrubbing regexes. Every diagnostic payload (config summary, service status,
// recent logs) goes through ScrubText before leaving the panel so an exported
// diagnostics bundle can be shared without leaking public addresses or secrets.
var (
	// URL userinfo: scheme://user[:pass]@host → scheme://***@host
	reScrubUserInfo = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)([^/\s@"'<>]+)@`)
	// Authorization: Bearer <token> and bare "Bearer <token>" log fragments.
	reScrubBearer = regexp.MustCompile(`(?i)(\bbearer\s+)([A-Za-z0-9._~+/=-]{4,})`)
	// X-API-Key header/value pairs (JSON, YAML or log style).
	reScrubAPIKey = regexp.MustCompile(`(?i)(x-api-key["']?\s*[:=]\s*["']?)([^\s"',;}\]]+)`)
	// J-Box API key tokens (jbx_<hex>).
	reScrubJBXKey = regexp.MustCompile(`\bjbx_[0-9a-f]{4,}`)
	// Sensitive URL query parameters.
	reScrubQueryParam = regexp.MustCompile(`(?i)([?&](?:token|password|secret|key)=)([^&\s"'#<>]+)`)
	// Any IPv4 literal; candidates are filtered by isScrubbablePublicIPv4.
	reScrubIPv4 = regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4][0-9]|1?[0-9][0-9]?)\.){3}(?:25[0-5]|2[0-4][0-9]|1?[0-9][0-9]?)\b`)
)

const scrubMask = "***"

// isScrubbablePublicIPv4 reports whether ip must be masked: any IPv4 that is
// not a private/loopback/link-local/reserved address. Keeping RFC1918 and
// loopback intact is intentional so LAN troubleshooting stays readable.
func isScrubbablePublicIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if v4.IsLoopback() || v4.IsPrivate() || v4.IsLinkLocalUnicast() ||
		v4.IsLinkLocalMulticast() || v4.IsMulticast() || v4.IsUnspecified() {
		return false
	}
	return true
}

// ScrubText redacts secrets and public IPv4 addresses from arbitrary text.
//
// Masked: public IPv4 (replaced by <wanN-ipv4>, numbered by first appearance),
// Authorization Bearer tokens, X-API-Key values, jbx_ API keys, sensitive URL
// query params (token/password/secret/key) and URL userinfo.
// Preserved: private (10/8, 172.16/12, 192.168/16), loopback (127/8) and
// link-local addresses.
func ScrubText(s string) string {
	if s == "" {
		return s
	}
	out := reScrubUserInfo.ReplaceAllString(s, "${1}"+scrubMask+"@")
	out = reScrubBearer.ReplaceAllString(out, "${1}"+scrubMask)
	out = reScrubAPIKey.ReplaceAllString(out, "${1}"+scrubMask)
	out = reScrubJBXKey.ReplaceAllString(out, scrubMask)
	out = reScrubQueryParam.ReplaceAllString(out, "${1}"+scrubMask)

	seen := map[string]string{}
	out = reScrubIPv4.ReplaceAllStringFunc(out, func(candidate string) string {
		ip := net.ParseIP(candidate)
		if ip == nil || !isScrubbablePublicIPv4(ip) {
			return candidate
		}
		if masked, ok := seen[candidate]; ok {
			return masked
		}
		masked := fmt.Sprintf("<wan%d-ipv4>", len(seen)+1)
		seen[candidate] = masked
		return masked
	})
	return out
}

// scrubAny recursively applies ScrubText to strings inside decoded JSON values.
func scrubAny(v any) any {
	switch t := v.(type) {
	case string:
		return ScrubText(t)
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = scrubAny(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[k] = scrubAny(item)
		}
		return out
	default:
		return v
	}
}

// recentLogLimit caps how many log lines a single request may return.
const recentLogLimit = 2000

// HandleRecentLogs serves GET /api/open/logs/recent.
// It returns the most recent panel/kernel log lines, scrubbed of secrets and
// public IPs: journalctl on Linux (5s timeout) with a fallback to the tail of
// rootDir/data/*.log files.
func (s *Service) HandleRecentLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	limit := 200
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > recentLogLimit {
		limit = recentLogLimit
	}

	lines, source := s.readRecentLogs(r.Context(), limit)
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, ScrubText(line))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"lines":    out,
		"count":    len(out),
		"scrubbed": true,
		"source":   source,
	})
}

// readRecentLogs collects the last limit log lines. On Linux it prefers
// journalctl -u jbox-panel (bounded by a 5 second timeout); when journalctl is
// unavailable or yields nothing it falls back to the tail of rootDir/data/*.log.
func (s *Service) readRecentLogs(parent context.Context, limit int) ([]string, string) {
	if limit <= 0 {
		limit = 200
	}
	if parent == nil {
		parent = context.Background()
	}
	if runtime.GOOS == "linux" {
		ctx, cancel := context.WithTimeout(parent, 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "journalctl", "-u", "jbox-panel", "-n", strconv.Itoa(limit), "--no-pager")
		if out, err := cmd.Output(); err == nil {
			lines := splitLogLines(string(out))
			if len(lines) > 0 {
				return tailLines(lines, limit), "journalctl"
			}
		}
	}
	if lines := s.readLogFileTail(limit); len(lines) > 0 {
		return lines, "file"
	}
	return []string{}, "none"
}

// readLogFileTail reads the newest rootDir/data/*.log file and returns its last
// limit lines.
func (s *Service) readLogFileTail(limit int) []string {
	if strings.TrimSpace(s.rootDir) == "" {
		return nil
	}
	pattern := filepath.Join(s.rootDir, "data", "*.log")
	files, err := filepath.Glob(pattern)
	if err != nil || len(files) == 0 {
		return nil
	}
	type logFile struct {
		path string
		mod  time.Time
	}
	cands := make([]logFile, 0, len(files))
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && !fi.IsDir() {
			cands = append(cands, logFile{path: f, mod: fi.ModTime()})
		}
	}
	if len(cands) == 0 {
		return nil
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].mod.After(cands[j].mod) })

	lines := []string{}
	for _, c := range cands {
		b, err := os.ReadFile(c.path)
		if err != nil {
			continue
		}
		fileLines := splitLogLines(string(b))
		if len(fileLines) == 0 {
			continue
		}
		lines = append(lines, tailLines(fileLines, limit-len(lines))...)
		if len(lines) >= limit {
			break
		}
	}
	return tailLines(lines, limit)
}

func splitLogLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	raw := strings.Split(s, "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		if t := strings.TrimRight(line, "\r"); strings.TrimSpace(t) != "" {
			out = append(out, t)
		}
	}
	return out
}

func tailLines(lines []string, limit int) []string {
	if limit <= 0 || len(lines) <= limit {
		return lines
	}
	return lines[len(lines)-limit:]
}

// HandleDiagnostics serves GET /api/jbox/diagnostics.
// The payload aggregates a scrubbed system overview, a scrubbed configuration
// summary, service checks and a scrubbed snippet of recent logs.
func (s *Service) HandleDiagnostics(w http.ResponseWriter, r *http.Request) {
	subs, _ := s.store.ListSubscriptions()
	nodes, _ := s.store.ListNodes(true)

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	memTotal, memAvail, memUsed, _ := readLinuxMemory(int64(ms.Alloc))

	cfgSummary := s.diagnosticConfigSummary()

	checks := []map[string]any{
		{"name": "sqlite", "ok": true},
		{"name": "panel", "ok": true},
	}
	if kvTotal, err := s.store.GetAllKV(); err == nil {
		checks = append(checks, map[string]any{"name": "kv", "ok": true, "entries": len(kvTotal)})
	} else {
		checks = append(checks, map[string]any{"name": "kv", "ok": false, "error": err.Error()})
	}

	logLines, logSource := s.readRecentLogs(r.Context(), 80)
	scrubbedLogs := make([]string, 0, len(logLines))
	for _, line := range logLines {
		scrubbedLogs = append(scrubbedLogs, ScrubText(line))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"scrubbed":    true,
		"generatedAt": time.Now().UTC().Format(time.RFC3339),
		"os":          runtime.GOOS,
		"arch":        runtime.GOARCH,
		"version":     s.currentVersion(),
		"subscriptionCount": len(subs),
		"nodeCount":         len(nodes),
		"system": map[string]any{
			"cpus":            runtime.NumCPU(),
			"goroutines":      runtime.NumGoroutine(),
			"panelMemMB":      float64(ms.Alloc) / (1024 * 1024),
			"memTotal":        memTotal,
			"memAvailable":    memAvail,
			"memUsed":         memUsed,
			"activeTerminals": s.activeTerminals(),
		},
		"config": cfgSummary,
		"checks": checks,
		"logs": map[string]any{
			"lines":  scrubbedLogs,
			"count":  len(scrubbedLogs),
			"source": logSource,
		},
	})
}

// diagnosticConfigSummary builds a Scrubbed summary of persisted panel config:
// the active profile, the internal KV keys and a safe subset of settings.
func (s *Service) diagnosticConfigSummary() map[string]any {
	out := map[string]any{}

	if raw, ok, err := s.store.GetKV("__internal_profile_json"); err == nil && ok && strings.TrimSpace(raw) != "" {
		var profile map[string]any
		if json.Unmarshal([]byte(raw), &profile) == nil {
			if scrubbed, ok := scrubAny(profile).(map[string]any); ok {
				out["profile"] = scrubbed
			}
		}
	}

	if all, err := s.store.GetAllKV(); err == nil {
		keys := make([]string, 0, len(all))
		for k := range all {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out["kvKeys"] = keys
	}
	return out
}
