package dnsdiag

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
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
func (m *Manager) HandleRegionDetect(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"region": "CN",
	})
}
