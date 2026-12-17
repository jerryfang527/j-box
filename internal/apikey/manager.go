package apikey

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"jbox/internal/storage"
)

const maxRequestBody = 64 << 10

// Manager owns API key storage, rate limiting, audit logging and the HTTP
// surface mounted at /api/jbox/api-keys and /api/jbox/api-key-groups.
type Manager struct {
	store      *Store
	audit      *AuditLog
	keyLimiter *KeyRateLimiter
	invalidIPs *InvalidIPLimiter

	// Now is injectable for tests; defaults to time.Now.
	Now func() time.Time
}

// NewManager builds the API key manager on top of the panel storage.
func NewManager(kv *storage.Store) (*Manager, error) {
	store, err := NewStore(kv)
	if err != nil {
		return nil, err
	}
	return &Manager{
		store:      store,
		audit:      NewAuditLog(kv),
		keyLimiter: NewKeyRateLimiter(),
		invalidIPs: NewInvalidIPLimiter(),
		Now:        time.Now,
	}, nil
}

func (m *Manager) now() time.Time {
	if m != nil && m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Store exposes the underlying key store.
func (m *Manager) Store() *Store { return m.store }

// Audit exposes the audit log.
func (m *Manager) Audit() *AuditLog { return m.audit }

// KeyLimiter exposes the per-key rate limiter.
func (m *Manager) KeyLimiter() *KeyRateLimiter { return m.keyLimiter }

// InvalidIPLimiter exposes the invalid-credential IP limiter.
func (m *Manager) InvalidIPLimiter() *InvalidIPLimiter { return m.invalidIPs }

// RegisterRoutes mounts every API key endpoint on mux.
func (m *Manager) RegisterRoutes(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	mux.HandleFunc("GET /api/jbox/api-keys", m.handleListKeys)
	mux.HandleFunc("POST /api/jbox/api-keys", m.handleCreateKey)
	mux.HandleFunc("POST /api/jbox/api-keys/disable-all", m.handleDisableAllKeys)
	mux.HandleFunc("GET /api/jbox/api-keys/audit", m.handleAuditQuery)
	mux.HandleFunc("GET /api/jbox/api-keys/whoami", m.handleWhoami)
	mux.HandleFunc("GET /api/jbox/api-keys/{id}", m.handleGetKey)
	mux.HandleFunc("PUT /api/jbox/api-keys/{id}", m.handleUpdateKey)
	mux.HandleFunc("PATCH /api/jbox/api-keys/{id}", m.handleUpdateKey)
	mux.HandleFunc("DELETE /api/jbox/api-keys/{id}", m.handleDeleteKey)
	mux.HandleFunc("POST /api/jbox/api-keys/{id}/rotate", m.handleRotateKey)

	mux.HandleFunc("GET /api/jbox/api-key-groups", m.handleListGroups)
	mux.HandleFunc("POST /api/jbox/api-key-groups", m.handleCreateGroup)
	mux.HandleFunc("GET /api/jbox/api-key-groups/{id}", m.handleGetGroup)
	mux.HandleFunc("PUT /api/jbox/api-key-groups/{id}", m.handleUpdateGroup)
	mux.HandleFunc("PATCH /api/jbox/api-key-groups/{id}", m.handleUpdateGroup)
	mux.HandleFunc("DELETE /api/jbox/api-key-groups/{id}", m.handleDeleteGroup)
}

// ---------- key handlers ----------

// handleListKeys serves GET /api/jbox/api-keys.
func (m *Manager) handleListKeys(w http.ResponseWriter, r *http.Request) {
	now := m.now()
	list := m.store.ListKeys(now)
	writeJSON(w, http.StatusOK, map[string]any{
		"list":                list,
		"items":               list,
		"total":               len(list),
		"maxKeys":             MaxKeys,
		"passwordAuthEnabled": true,
	})
}

// handleCreateKey serves POST /api/jbox/api-keys and returns the secret once.
func (m *Manager) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	var in CreateKeyInput
	if err := decodeJSONBody(w, r, &in); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
		return
	}
	now := m.now()
	item, secret, err := m.store.CreateKey(in, now)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	m.audit.RecordLifecycle(EventKeyCreated, item.ID, item.Name, item.GroupID, item.GroupName,
		ExtractClientIP(r), r.Method, r.URL.Path, http.StatusCreated)
	writeJSON(w, http.StatusCreated, map[string]any{"item": item, "secret": secret, "key": secret})
}

// handleGetKey serves GET /api/jbox/api-keys/{id}.
func (m *Manager) handleGetKey(w http.ResponseWriter, r *http.Request) {
	item, err := m.store.GetKey(r.PathValue("id"), m.now())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

// handleUpdateKey serves PUT/PATCH /api/jbox/api-keys/{id}.
func (m *Manager) handleUpdateKey(w http.ResponseWriter, r *http.Request) {
	var patch KeyPatch
	if err := decodeJSONBody(w, r, &patch); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
		return
	}
	id := r.PathValue("id")
	item, err := m.store.UpdateKey(id, patch, m.now())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if patch.Enabled != nil && !*patch.Enabled {
		m.keyLimiter.ForgetKey(id)
	}
	m.audit.RecordLifecycle(EventKeyUpdated, item.ID, item.Name, item.GroupID, item.GroupName,
		ExtractClientIP(r), r.Method, r.URL.Path, http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

// handleDeleteKey serves DELETE /api/jbox/api-keys/{id}.
func (m *Manager) handleDeleteKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, _ := m.store.GetKey(id, m.now())
	if err := m.store.DeleteKey(id); err != nil {
		writeStoreError(w, err)
		return
	}
	m.keyLimiter.ForgetKey(id)
	m.audit.RecordLifecycle(EventKeyDeleted, existing.ID, existing.Name, existing.GroupID,
		existing.GroupName, ExtractClientIP(r), r.Method, r.URL.Path, http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

// handleRotateKey serves POST /api/jbox/api-keys/{id}/rotate.
func (m *Manager) handleRotateKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	item, secret, err := m.store.RotateKey(id, m.now())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	m.keyLimiter.ForgetKey(id)
	m.audit.RecordLifecycle(EventKeyRotated, item.ID, item.Name, item.GroupID, item.GroupName,
		ExtractClientIP(r), r.Method, r.URL.Path, http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{"item": item, "secret": secret, "key": secret})
}

// handleDisableAllKeys serves POST /api/jbox/api-keys/disable-all.
func (m *Manager) handleDisableAllKeys(w http.ResponseWriter, r *http.Request) {
	changed, err := m.store.DisableAll(m.now())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	m.keyLimiter.Reset()
	m.audit.RecordLifecycle(EventKeyDisableAll, "", "", "", "",
		ExtractClientIP(r), r.Method, r.URL.Path, http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "disabled": changed})
}

// handleAuditQuery serves GET /api/jbox/api-keys/audit.
func (m *Manager) handleAuditQuery(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(strings.TrimSpace(q.Get("page")))
	pageSize, _ := strconv.Atoi(strings.TrimSpace(q.Get("pageSize")))
	// `limit` is accepted as an alias for pageSize.
	if pageSize <= 0 {
		if limit, err := strconv.Atoi(strings.TrimSpace(q.Get("limit"))); err == nil {
			pageSize = limit
		}
	}
	resp, err := m.audit.Query(AuditQuery{
		Source:   strings.TrimSpace(q.Get("source")),
		KeyID:    strings.TrimSpace(q.Get("keyId")),
		GroupID:  strings.TrimSpace(q.Get("groupId")),
		Event:    strings.TrimSpace(q.Get("event")),
		Query:    strings.TrimSpace(q.Get("q")),
		Status:   atoiSafe(strings.TrimSpace(q.Get("status"))),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
		return
	}
	// Also expose a flat `entries` view for clients that ignore the tabs.
	entries := resp.Items
	if len(entries) == 0 && len(resp.Rejections) > 0 {
		entries = resp.Rejections
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"page":       resp.Page,
		"pageSize":   resp.PageSize,
		"total":      resp.Total,
		"source":     resp.Source,
		"items":      resp.Items,
		"rejections": resp.Rejections,
		"entries":    entries,
		"limit":      resp.PageSize,
	})
}

// handleWhoami serves GET /api/jbox/api-keys/whoami.
func (m *Manager) handleWhoami(w http.ResponseWriter, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"kind":       "session",
			"accessMode": "read_write",
			"modules":    modulesFor([]string{"admin"}),
			"scopes":     []string{"admin"},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind":       "api_key",
		"keyId":      principal.KeyID,
		"keyName":    principal.KeyName,
		"keyPrefix":  principal.KeyPrefix,
		"prefix":     principal.KeyPrefix,
		"groupId":    principal.GroupID,
		"groupName":  principal.GroupName,
		"accessMode": principal.AccessMode,
		"modules":    modulesFor(principal.Scopes),
		"scopes":     principal.Scopes,
		"expiresAt":  principal.ExpiresAt,
		"clientIp":   principal.ClientIP,
	})
}

// ---------- group handlers ----------

// handleListGroups serves GET /api/jbox/api-key-groups.
func (m *Manager) handleListGroups(w http.ResponseWriter, r *http.Request) {
	list := m.store.ListGroups()
	writeJSON(w, http.StatusOK, map[string]any{
		"list":                list,
		"items":               list,
		"total":               len(list),
		"maxGroups":           MaxGroups,
		"modules":             Modules(),
		"passwordAuthEnabled": true,
	})
}

// handleGetGroup serves GET /api/jbox/api-key-groups/{id}.
func (m *Manager) handleGetGroup(w http.ResponseWriter, r *http.Request) {
	item, err := m.store.GetGroup(r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

// handleCreateGroup serves POST /api/jbox/api-key-groups.
func (m *Manager) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	var in GroupInput
	if err := decodeJSONBody(w, r, &in); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
		return
	}
	item, err := m.store.CreateGroup(in, m.now())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	m.audit.RecordLifecycle(EventGroupCreated, "", "", item.ID, item.Name,
		ExtractClientIP(r), r.Method, r.URL.Path, http.StatusCreated)
	writeJSON(w, http.StatusCreated, map[string]any{"item": item})
}

// handleUpdateGroup serves PUT/PATCH /api/jbox/api-key-groups/{id}.
func (m *Manager) handleUpdateGroup(w http.ResponseWriter, r *http.Request) {
	var patch GroupPatch
	if err := decodeJSONBody(w, r, &patch); err != nil {
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
		return
	}
	item, err := m.store.UpdateGroup(r.PathValue("id"), patch, m.now())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	m.audit.RecordLifecycle(EventGroupUpdated, "", "", item.ID, item.Name,
		ExtractClientIP(r), r.Method, r.URL.Path, http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

// handleDeleteGroup serves DELETE /api/jbox/api-key-groups/{id}.
func (m *Manager) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, _ := m.store.GetGroup(id)
	unbound, err := m.store.DeleteGroup(id, m.now())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	m.audit.RecordLifecycle(EventGroupDeleted, "", "", existing.ID, existing.Name,
		ExtractClientIP(r), r.Method, r.URL.Path, http.StatusOK)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "unboundKeys": unbound})
}

// ---------- shared helpers ----------

// ModuleMeta describes one panel module for the permission picker.
type ModuleMeta struct {
	ID                      string `json:"id"`
	Category                string `json:"category"`
	SupportsWrite           bool   `json:"supportsWrite"`
	Sensitive               bool   `json:"sensitive"`
	HighRisk                bool   `json:"highRisk"`
	DefaultNonSensitiveRead bool   `json:"defaultNonSensitiveRead"`
}

// Modules returns the panel module registry used by the permission picker.
func Modules() []ModuleMeta {
	return []ModuleMeta{
		{ID: "overview", Category: "workspace", SupportsWrite: true, DefaultNonSensitiveRead: true},
		{ID: "proxies", Category: "workspace", SupportsWrite: true, DefaultNonSensitiveRead: true},
		{ID: "routes", Category: "workspace", SupportsWrite: true, DefaultNonSensitiveRead: true},
		{ID: "connections", Category: "workspace", SupportsWrite: true, DefaultNonSensitiveRead: true},
		{ID: "logs", Category: "workspace", DefaultNonSensitiveRead: true},
		{ID: "subscriptions", Category: "settings", SupportsWrite: true, Sensitive: true},
		{ID: "groups", Category: "settings", SupportsWrite: true, DefaultNonSensitiveRead: true},
		{ID: "routing", Category: "settings", SupportsWrite: true, DefaultNonSensitiveRead: true},
		{ID: "clients", Category: "settings", SupportsWrite: true, DefaultNonSensitiveRead: true},
		{ID: "chain", Category: "settings", SupportsWrite: true, Sensitive: true},
		{ID: "share", Category: "settings", SupportsWrite: true, Sensitive: true},
		{ID: "client_apps", Category: "settings", SupportsWrite: true, Sensitive: true},
		{ID: "dns", Category: "settings", SupportsWrite: true, DefaultNonSensitiveRead: true},
		{ID: "panel", Category: "settings", SupportsWrite: true, DefaultNonSensitiveRead: true},
		{ID: "kernel", Category: "settings", SupportsWrite: true, HighRisk: true, DefaultNonSensitiveRead: true},
		{ID: "backup", Category: "settings", SupportsWrite: true, Sensitive: true, HighRisk: true},
	}
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("request body is required")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

// writeStoreError maps store sentinels onto HTTP status codes.
func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeAPIError(w, http.StatusNotFound, "NOT_FOUND", "resource not found")
	case errors.Is(err, ErrConflict):
		writeAPIError(w, http.StatusConflict, "CONFLICT", err.Error())
	case errors.Is(err, ErrInvalid):
		writeAPIError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
	case errors.Is(err, ErrLimit):
		writeAPIError(w, http.StatusConflict, "LIMIT_REACHED", err.Error())
	default:
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
	}
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error":   code,
		"code":    code,
		"message": message,
		"status":  status,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func itoa(n int) string { return strconv.Itoa(n) }

// atoiSafe parses an optional integer query parameter, returning 0 on error.
func atoiSafe(s string) int {
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}
