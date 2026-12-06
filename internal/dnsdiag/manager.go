package dnsdiag

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"time"

	"jbox/internal/storage"
)

// Manager handles DNS filtering records and upstream DNS diagnostics.
type Manager struct {
	store           *storage.Store
	OnFlushCache    func() error
	LiveLogProvider func(search, result string, limit int) ([]storage.DNSFilterRecord, int, int, int)
}

// NewManager creates a dnsdiag Manager.
func NewManager(store *storage.Store) *Manager {
	return &Manager{store: store}
}

// HandleRecords serves GET /api/jbox/dns-filter/records.
func (m *Manager) HandleRecords(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	search := q.Get("search")
	result := q.Get("result")
	page, _ := strconv.Atoi(q.Get("page"))
	pageSize, _ := strconv.Atoi(q.Get("pageSize"))
	if m.LiveLogProvider != nil {
		if pageSize <= 0 || pageSize > 200 {
			pageSize = 50
		}
		if page < 1 {
			page = 1
		}
		liveRecs, total, _, _ := m.LiveLogProvider(search, result, page*pageSize)
		if total > 0 {
			start := (page - 1) * pageSize
			if start >= len(liveRecs) {
				liveRecs = []storage.DNSFilterRecord{}
			} else {
				end := start + pageSize
				if end > len(liveRecs) {
					end = len(liveRecs)
				}
				liveRecs = liveRecs[start:end]
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"records": liveRecs,
				"total":   total,
			})
			return
		}
	}
	records, total, err := m.store.ListDNSFilterRecords(search, result, page, pageSize)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"records": records,
		"total":   total,
	})
}

// HandleSummary serves GET /api/jbox/dns-filter/summary.
func (m *Manager) HandleSummary(w http.ResponseWriter, r *http.Request) {
	if m.LiveLogProvider != nil {
		_, total, blocked, allowed := m.LiveLogProvider("", "", 1)
		if total > 0 {
			writeJSON(w, http.StatusOK, map[string]any{
				"total":   total,
				"blocked": blocked,
				"allowed": allowed,
			})
			return
		}
	}
	records, total, _ := m.store.ListDNSFilterRecords("", "", 1, 200)
	blocked := 0
	for _, rec := range records {
		if rec.Result == "block" {
			blocked++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total":   total,
		"blocked": blocked,
		"allowed": total - blocked,
	})
}

// HandleUpstreamTest serves POST /api/jbox/dns/upstream-test.
func (m *Manager) HandleUpstreamTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Server string `json:"server"`
		Domain string `json:"domain"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Server == "" {
		req.Server = "223.5.5.5:53"
	}
	if req.Domain == "" {
		req.Domain = "www.baidu.com"
	}

	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			d := net.Dialer{Timeout: 3 * time.Second}
			return d.DialContext(ctx, "udp", req.Server)
		},
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	ips, err := resolver.LookupHost(ctx, req.Domain)
	cancel()
	latencyMs := int(time.Since(start).Milliseconds())

	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        false,
			"server":    req.Server,
			"latencyMs": latencyMs,
			"error":     err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"server":    req.Server,
		"latencyMs": latencyMs,
		"ips":       ips,
	})
}

// HandleFlushCache serves POST /api/jbox/dns/flush-cache.
func (m *Manager) HandleFlushCache(w http.ResponseWriter, r *http.Request) {
	if m.OnFlushCache != nil {
		if err := m.OnFlushCache(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
