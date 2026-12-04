package contentfilter

import (
	"encoding/json"
	"net/http"

	"github.com/google/uuid"

	"jbox/internal/storage"
)

// Service manages content filter / URL rewrite rule lists.
type Service struct {
	store *storage.Store
}

// NewService creates a contentfilter Service.
func NewService(store *storage.Store) *Service {
	return &Service{store: store}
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
