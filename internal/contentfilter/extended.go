package contentfilter

import (
	"encoding/json"
	"net/http"
	"time"

	"jbox/internal/storage"
)

const previewRuleLimit = 100

// HandlePreview serves POST /api/jbox/content-filter/preview.
func (s *Service) HandlePreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string `json:"content"`
		Dialect string `json:"dialect"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Dialect == "" {
		req.Dialect = "surge"
	}
	parsed := parseFilterRules(req.Content)
	parsed.Dialect = req.Dialect

	rules := parsed.Rules
	if len(rules) > previewRuleLimit {
		rules = rules[:previewRuleLimit]
	}
	hosts := parsed.Hostnames
	if len(hosts) > previewRuleLimit {
		hosts = hosts[:previewRuleLimit]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"dialect":       req.Dialect,
		"rules":         rules,
		"total":         parsed.Count,
		"hostnames":     hosts,
		"hostnameCount": len(parsed.Hostnames),
		"sha256":        parsed.SHA256,
		"size":          parsed.Size,
	})
}

// HandleSource serves GET/PUT/POST /api/jbox/content-filter/{id}/source.
// When no inline content is supplied it fetches and parses the remote source.
func (s *Service) HandleSource(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	items, _ := s.store.ListContentFilters()
	var item *storage.ContentFilter
	for i := range items {
		if items[i].ID == id {
			item = &items[i]
			break
		}
	}
	if item == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}

	switch r.Method {
	case http.MethodGet:
		if q := r.URL.Query().Get("refresh"); (q == "1" || q == "true") && item.SourceURL != "" {
			content, err := s.fetchSource(r.Context(), item.SourceURL)
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
				return
			}
			s.applyContent(item, content)
		}
		parsed := parseFilterRules(item.Content)
		writeJSON(w, http.StatusOK, map[string]any{
			"id":        item.ID,
			"content":   item.Content,
			"sourceUrl": item.SourceURL,
			"sha256":    parsed.SHA256,
			"size":      parsed.Size,
			"total":     parsed.Count,
			"hostnames": parsed.Hostnames,
			"meta":      s.loadFilterMeta(item.ID),
		})
	case http.MethodPut, http.MethodPost:
		var req struct {
			Content string `json:"content"`
			Refresh bool   `json:"refresh"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		content := req.Content
		if content == "" {
			if item.SourceURL == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "no content provided and sourceUrl is empty"})
				return
			}
			fetched, err := s.fetchSource(r.Context(), item.SourceURL)
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
				return
			}
			content = fetched
		}
		s.applyContent(item, content)
		parsed := parseFilterRules(item.Content)
		writeJSON(w, http.StatusOK, map[string]any{
			"id":        item.ID,
			"name":      item.Name,
			"dialect":   item.Dialect,
			"content":   item.Content,
			"sourceUrl": item.SourceURL,
			"enabled":   item.Enabled,
			"updatedAt": item.UpdatedAt,
			"sha256":    parsed.SHA256,
			"size":      parsed.Size,
			"total":     parsed.Count,
			"hostnames": parsed.Hostnames,
		})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// applyContent updates a filter item's content, parses metadata and persists.
func (s *Service) applyContent(item *storage.ContentFilter, content string) {
	item.Content = content
	item.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = s.store.UpsertContentFilter(*item)
	parsed := parseFilterRules(content)
	parsed.Dialect = item.Dialect
	s.saveFilterMeta(item.ID, parsed)
}

// defaultContentFilters returns the built-in default filter rule sets.
func defaultContentFilters() []storage.ContentFilter {
	now := time.Now().UTC().Format(time.RFC3339)
	return []storage.ContentFilter{
		{
			ID:        "default-ads",
			Name:      "默认广告过滤",
			Dialect:   "surge",
			Enabled:   true,
			UpdatedAt: now,
			Content: `# J-Box built-in ad filter set
DOMAIN-SUFFIX,doubleclick.net
DOMAIN-SUFFIX,googlesyndication.com
DOMAIN-SUFFIX,googleadservices.com
DOMAIN-SUFFIX,adservice.google.com
DOMAIN-SUFFIX,ads.doubleclick.net
DOMAIN-KEYWORD,adserver
||adnxs.com^
||criteo.com^
||taboola.com^
`,
		},
		{
			ID:        "default-tracking",
			Name:      "默认追踪过滤",
			Dialect:   "surge",
			Enabled:   true,
			UpdatedAt: now,
			Content: `# J-Box built-in tracking filter set
DOMAIN-SUFFIX,google-analytics.com
DOMAIN-SUFFIX,googletagmanager.com
DOMAIN-SUFFIX,hotjar.com
DOMAIN-SUFFIX,mixpanel.com
DOMAIN-SUFFIX,segment.io
DOMAIN-SUFFIX,branch.io
||appsflyer.com^
`,
		},
		{
			ID:        "default-malware",
			Name:      "默认恶意域名过滤",
			Dialect:   "surge",
			Enabled:   true,
			UpdatedAt: now,
			Content: `# J-Box built-in malware/cryptomining filter set
DOMAIN-SUFFIX,coinhive.com
DOMAIN-SUFFIX,coin-hive.com
DOMAIN-SUFFIX,cryptoloot.pro
DOMAIN-SUFFIX,jsecoin.com
||webminepool.com^
`,
		},
	}
}

// HandleRestoreDefaults serves POST /api/jbox/content-filter/restore-defaults.
func (s *Service) HandleRestoreDefaults(w http.ResponseWriter, r *http.Request) {
	existing, err := s.store.ListContentFilters()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	for _, it := range existing {
		if err := s.store.DeleteContentFilter(it.ID); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
	}
	defaults := defaultContentFilters()
	for _, it := range defaults {
		if err := s.store.UpsertContentFilter(it); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		parsed := parseFilterRules(it.Content)
		parsed.Dialect = it.Dialect
		s.saveFilterMeta(it.ID, parsed)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"restored": len(defaults),
		"items":    defaults,
	})
}
