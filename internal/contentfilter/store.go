package contentfilter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"jbox/internal/netguard"
	"jbox/internal/storage"
)

const maxSourceBytes = 10 << 20 // 10 MiB

// Service manages content filter / URL rewrite rule lists.
type Service struct {
	store *storage.Store
	// AllowPrivateForTest disables SSRF private/loopback blocking so unit
	// tests can fetch from httptest servers. Never enable in production.
	AllowPrivateForTest bool
}

// NewService creates a contentfilter Service.
func NewService(store *storage.Store) *Service {
	return &Service{store: store}
}

// ParsedFilterRules is the normalized result of parsing a rule list source.
type ParsedFilterRules struct {
	Rules     []string `json:"rules"`
	Hostnames []string `json:"hostnames"`
	Count     int      `json:"count"`
	SHA256    string   `json:"sha256"`
	Size      int      `json:"size"`
	Dialect   string   `json:"dialect,omitempty"`
}

func (s *Service) guard() *netguard.Guard {
	if s.AllowPrivateForTest {
		g := netguard.NewGuard()
		g.AllowPrivateForTest()
		return g
	}
	return netguard.Default()
}

// fetchSource downloads a remote rule list, enforcing SSRF protection and a
// 10 MiB response cap.
func (s *Service) fetchSource(ctx context.Context, rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", errors.New("empty source URL")
	}
	g := s.guard()
	if err := g.ValidateURL(rawURL); err != nil {
		return "", err
	}
	transport := &http.Transport{
		DialContext:     g.SafeDialContext,
		MaxIdleConns:    10,
		IdleConnTimeout: 30 * time.Second,
	}
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "jbox-panel/contentfilter")
	req.Header.Set("Accept", "text/plain, */*")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("source returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSourceBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxSourceBytes {
		return "", fmt.Errorf("source exceeds %d byte limit", maxSourceBytes)
	}
	return string(data), nil
}

// parseFilterRules parses Surge / Clash / AdGuard / plain-domain rule lists,
// returning deduplicated rules and hostnames plus real sha256/size metadata.
func parseFilterRules(raw string) ParsedFilterRules {
	sum := sha256.Sum256([]byte(raw))
	out := ParsedFilterRules{
		Rules:     []string{},
		Hostnames: []string{},
		SHA256:    hex.EncodeToString(sum[:]),
		Size:      len(raw),
	}
	ruleSeen := map[string]struct{}{}
	hostSeen := map[string]struct{}{}

	addRule := func(rule string) {
		if rule == "" {
			return
		}
		if _, ok := ruleSeen[rule]; ok {
			return
		}
		ruleSeen[rule] = struct{}{}
		out.Rules = append(out.Rules, rule)
	}
	addHost := func(host string) {
		if host == "" {
			return
		}
		if _, ok := hostSeen[host]; ok {
			return
		}
		hostSeen[host] = struct{}{}
		out.Hostnames = append(out.Hostnames, host)
	}

	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "!") || strings.HasPrefix(line, ";") {
			continue
		}
		if idx := strings.Index(line, " #"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}

		// AdGuard: ||domain^ (with optional $modifiers / path).
		if strings.HasPrefix(line, "||") {
			body := line[2:]
			if idx := strings.IndexAny(body, "^$/*"); idx >= 0 {
				body = body[:idx]
			}
			host := normalizeHost(body)
			if !isValidHostname(host) {
				continue
			}
			addRule("||" + host + "^")
			addHost(host)
			continue
		}

		// Clash / Surge: DOMAIN,example.com[,policy]
		if strings.Contains(line, ",") {
			parts := strings.Split(line, ",")
			if len(parts) < 2 {
				continue
			}
			kind := strings.ToUpper(strings.TrimSpace(parts[0]))
			value := strings.TrimSpace(parts[1])
			switch kind {
			case "DOMAIN", "DOMAIN-SUFFIX":
				host := normalizeHost(value)
				if !isValidHostname(host) {
					continue
				}
				addRule(kind + "," + host)
				addHost(host)
			case "DOMAIN-KEYWORD":
				kw := strings.ToLower(value)
				if kw == "" {
					continue
				}
				addRule("DOMAIN-KEYWORD," + kw)
			case "DOMAIN-WILDCARD":
				host := normalizeHost(value)
				if !isValidHostname(host) {
					continue
				}
				addRule("DOMAIN-WILDCARD," + host)
				addHost(host)
			}
			continue
		}

		// Hosts format: "0.0.0.0 example.com" / "127.0.0.1 example.com".
		if fields := strings.Fields(line); len(fields) >= 2 {
			if net.ParseIP(fields[0]) != nil {
				host := normalizeHost(fields[1])
				if isValidHostname(host) {
					addRule("DOMAIN," + host)
					addHost(host)
				}
			}
			continue
		}

		// Plain domain line.
		host := normalizeHost(line)
		if isValidHostname(host) {
			addRule("DOMAIN," + host)
			addHost(host)
		}
	}
	out.Count = len(out.Rules)
	return out
}

func normalizeHost(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.TrimPrefix(s, "*.")
	s = strings.TrimPrefix(s, ".")
	s = strings.TrimSuffix(s, ".")
	return s
}

func isValidHostname(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if net.ParseIP(host) != nil {
		return false
	}
	if !strings.Contains(host, ".") {
		return false
	}
	if strings.ContainsAny(host, " \t/*^|,:$") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, r := range label {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				continue
			}
			return false
		}
	}
	return true
}

func metaKey(id string) string { return "content_filter_meta:" + id }

// saveFilterMeta persists the parsed metadata for a filter list in KV storage.
func (s *Service) saveFilterMeta(id string, p ParsedFilterRules) {
	payload := map[string]any{
		"sha256":    p.SHA256,
		"size":      p.Size,
		"count":     p.Count,
		"hostnames": p.Hostnames,
		"updatedAt": time.Now().UTC().Format(time.RFC3339),
	}
	if b, err := json.Marshal(payload); err == nil {
		_ = s.store.SetKV(metaKey(id), string(b))
	}
}

// loadFilterMeta reads previously persisted metadata for a filter list.
func (s *Service) loadFilterMeta(id string) map[string]any {
	raw, ok, err := s.store.GetKV(metaKey(id))
	if err != nil || !ok || raw == "" {
		return nil
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		return nil
	}
	return meta
}

// HandleListOrCreate handles GET/POST /api/jbox/content-filter.
func (s *Service) HandleListOrCreate(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := s.store.ListContentFilters()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		sets := make([]any, 0, len(items))
		hostnames := make([]string, 0)
		for _, it := range items {
			sets = append(sets, it)
			hostnames = append(hostnames, parseFilterRules(it.Content).Hostnames...)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items":     items,
			"sets":      sets,
			"hostnames": hostnames,
			"sha256":    "",
			"size":      0,
			"version":   1,
		})
	case http.MethodPost:
		var req storage.ContentFilter
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if req.ID == "" {
			req.ID = uuid.NewString()
		}
		if req.Dialect == "" {
			req.Dialect = "surge"
		}
		if err := s.store.UpsertContentFilter(req); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		parsed := parseFilterRules(req.Content)
		parsed.Dialect = req.Dialect
		s.saveFilterMeta(req.ID, parsed)
		writeJSON(w, http.StatusOK, req)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// HandleByID handles DELETE/PUT /api/jbox/content-filter/{id}.
func (s *Service) HandleByID(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing id"})
		return
	}
	switch r.Method {
	case http.MethodDelete:
		if err := s.store.DeleteContentFilter(id); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case http.MethodPut:
		var req storage.ContentFilter
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		req.ID = id
		if err := s.store.UpsertContentFilter(req); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		parsed := parseFilterRules(req.Content)
		parsed.Dialect = req.Dialect
		s.saveFilterMeta(req.ID, parsed)
		writeJSON(w, http.StatusOK, req)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
