package wanexit

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

const maxRequestBody = 1 << 20 // 1 MiB

// RegisterRoutes mounts the wan-exits API on mux.
func (m *Manager) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+RoutePrefix+"/interfaces", m.handleGetInterfaces)
	mux.HandleFunc("GET "+RoutePrefix+"/status", m.handleGetStatus)
	mux.HandleFunc("GET "+RoutePrefix+"/nodes/preferred", m.handleGetNodePreferred)
	mux.HandleFunc("PUT "+RoutePrefix+"/nodes/preferred", m.handlePutNodePreferred)
	mux.HandleFunc("GET "+RoutePrefix+"/subscriptions/{id}", m.handleGetSubscription)
	mux.HandleFunc("PUT "+RoutePrefix+"/subscriptions/{id}", m.handlePutSubscription)
	mux.HandleFunc("POST "+RoutePrefix+"/subscriptions/{id}/check", m.handleCheckSubscription)
	mux.HandleFunc("POST "+RoutePrefix+"/subscriptions/{id}/reset", m.handleResetSubscription)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeMessage(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"message": msg})
}

// handleGetInterfaces serves GET /api/jbox/wan-exits/interfaces.
func (m *Manager) handleGetInterfaces(w http.ResponseWriter, r *http.Request) {
	resp := m.GetInterfaces(r.Context())
	writeJSON(w, http.StatusOK, resp)
}

// handleGetStatus serves GET /api/jbox/wan-exits/status.
func (m *Manager) handleGetStatus(w http.ResponseWriter, r *http.Request) {
	resp, err := m.GetStatus(r.Context())
	if err != nil {
		writeMessage(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleGetNodePreferred serves GET /api/jbox/wan-exits/nodes/preferred.
func (m *Manager) handleGetNodePreferred(w http.ResponseWriter, r *http.Request) {
	entries, err := m.GetNodePreferred()
	if err != nil {
		writeMessage(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"preferred": entries,
		"count":     len(entries),
	})
}

// handlePutNodePreferred serves PUT /api/jbox/wan-exits/nodes/preferred.
func (m *Manager) handlePutNodePreferred(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SubID        string `json:"subId"`
		NodeTag      string `json:"nodeTag"`
		PreferredWan string `json:"preferredWan"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeMessage(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.SubID) == "" || strings.TrimSpace(req.NodeTag) == "" {
		writeMessage(w, http.StatusBadRequest, "subId and nodeTag are required")
		return
	}
	// Ensure discovery snapshot exists so interface validation is meaningful.
	_ = m.RefreshDiscovery(r.Context())
	entry, cleared, err := m.SetNodePreferred(req.SubID, req.NodeTag, req.PreferredWan)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidArgument):
			writeMessage(w, http.StatusBadRequest, "subId and nodeTag are required")
		case errors.Is(err, ErrUnknownInterface):
			writeMessage(w, http.StatusBadRequest, "unknown interface: "+strings.TrimSpace(req.PreferredWan))
		default:
			writeMessage(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	resp := map[string]any{
		"ok":    true,
		"saved": true,
		"node":  entry,
	}
	if cleared {
		resp["cleared"] = true
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleGetSubscription serves GET /api/jbox/wan-exits/subscriptions/{id}.
func (m *Manager) handleGetSubscription(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeMessage(w, http.StatusBadRequest, "subscription id is required")
		return
	}
	cfg, ok, err := m.GetSubscriptionConfig(id)
	if err != nil {
		writeMessage(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":         id,
		"configured": ok,
		"config":     cfg,
	})
}

// handlePutSubscription serves PUT /api/jbox/wan-exits/subscriptions/{id}.
func (m *Manager) handlePutSubscription(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeMessage(w, http.StatusBadRequest, "subscription id is required")
		return
	}
	var cfg SubscriptionConfig
	if err := decodeJSONBody(w, r, &cfg); err != nil {
		writeMessage(w, http.StatusBadRequest, "invalid request body")
		return
	}
	_ = m.RefreshDiscovery(r.Context())
	saved, err := m.UpdateSubscriptionConfig(id, cfg)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidArgument):
			writeMessage(w, http.StatusBadRequest, "invalid subscription config")
		case errors.Is(err, ErrUnknownInterface):
			writeMessage(w, http.StatusBadRequest, "unknown interface in config")
		default:
			writeMessage(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"saved":  true,
		"id":     id,
		"config": saved,
	})
}

// handleCheckSubscription serves POST /api/jbox/wan-exits/subscriptions/{id}/check.
func (m *Manager) handleCheckSubscription(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeMessage(w, http.StatusBadRequest, "subscription id is required")
		return
	}
	_ = m.RefreshDiscovery(r.Context())
	res, err := m.CheckSubscription(id)
	if err != nil {
		writeMessage(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"id":        res.ID,
		"bound":     res.Bound,
		"interface": res.Interface,
		"available": res.Available,
		"status":    res.Status,
		"checkedAt": res.CheckedAt,
		"message":   res.Message,
	})
}

// handleResetSubscription serves POST /api/jbox/wan-exits/subscriptions/{id}/reset.
func (m *Manager) handleResetSubscription(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeMessage(w, http.StatusBadRequest, "subscription id is required")
		return
	}
	existed, clearedNodes, err := m.ResetSubscription(id)
	if err != nil {
		writeMessage(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                   true,
		"id":                   id,
		"reset":                existed,
		"clearedNodePreferred": clearedNodes,
		"config":               SubscriptionConfig{},
	})
}

// decodeJSONBody reads a bounded JSON body. An empty body is treated as an
// error for PUT endpoints (callers validate required fields).
func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return io.EOF
	}
	body := http.MaxBytesReader(w, r.Body, maxRequestBody)
	dec := json.NewDecoder(body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}
