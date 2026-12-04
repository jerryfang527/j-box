package kernel

import (
	"net/http"
)

// HandleMihomoCompat serves GET /api/jbox/kernel/mihomo/compatibility.
func (m *Manager) HandleMihomoCompat(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"compatible": true,
		"installed":  true,
		"warnings":   []string{},
	})
}

// HandleMihomoDelete serves DELETE /api/jbox/kernel/mihomo.
func (m *Manager) HandleMihomoDelete(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
