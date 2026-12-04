package dnsdiag

import (
	"encoding/json"
	"net/http"
)

// HandleDNSFilter serves GET/POST /api/jbox/dns-filter and /apply.
func (m *Manager) HandleDNSFilter(w http.ResponseWriter, r *http.Request) {
	const key = "__internal_dns_filter_config"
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

// HandlePreview serves GET/POST /api/jbox/dns-filter/preview.
func (m *Manager) HandlePreview(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"records": []any{},
		"total":   0,
	})
}

// HandleWAN serves GET /api/jbox/dns/wan.
func (m *Manager) HandleWAN(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"servers": []string{"223.5.5.5", "119.29.29.29"},
	})
}

// HandleRegionDetect serves POST /api/jbox/dns/region-detect.
func (m *Manager) HandleRegionDetect(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"region": "CN",
	})
}
