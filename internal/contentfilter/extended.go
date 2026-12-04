package contentfilter

import (
	"encoding/json"
	"net/http"
)

// HandlePreview serves POST /api/jbox/content-filter/preview.
func (s *Service) HandlePreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string `json:"content"`
		Dialect string `json:"dialect"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"dialect": req.Dialect,
		"rules":   []any{},
	})
}

// HandleSource serves GET/PUT /api/jbox/content-filter/{id}/source.
func (s *Service) HandleSource(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	items, _ := s.store.ListContentFilters()
	for _, it := range items {
		if it.ID == id {
			if r.Method == http.MethodPut || r.Method == http.MethodPost {
				var req struct {
					Content string `json:"content"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				it.Content = req.Content
				_ = s.store.UpsertContentFilter(it)
				writeJSON(w, http.StatusOK, it)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"id": it.ID, "content": it.Content, "sourceUrl": it.SourceURL})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
}

// HandleRestoreDefaults serves POST /api/jbox/content-filter/restore-defaults.
func (s *Service) HandleRestoreDefaults(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
