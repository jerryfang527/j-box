package apikey

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"jbox/internal/storage"
)

// Audit ring-buffer / persistence bounds.
const (
	// AuditMaxEntries caps the in-memory ring buffer.
	AuditMaxEntries = 1000
	// AuditPersistMax caps how many entries are written to KV.
	AuditPersistMax = AuditMaxEntries
	// auditDefaultPageSize is used when the query omits pageSize.
	auditDefaultPageSize = 20
	auditMaxPageSize     = 100
)

// Audit event names, matching the panel frontend's event filter list.
const (
	EventAPIWrite             = "api_write"
	EventAPIDenied            = "api_denied"
	EventKeyRevealed          = "key_revealed"
	EventServerSecretRevealed = "server_secret_revealed"
	EventKeyCreated           = "key_created"
	EventKeyUpdated           = "key_updated"
	EventKeyRotated           = "key_rotated"
	EventKeyDeleted           = "key_deleted"
	EventKeyDisableAll        = "key_disable_all"
	EventGroupCreated         = "group_created"
	EventGroupUpdated         = "group_updated"
	EventGroupDeleted         = "group_deleted"
)

// AuditSourcePersistent / AuditSourceRejections are the two query sources
// exposed by GET /api/jbox/api-keys/audit.
const (
	AuditSourcePersistent = "persistent"
	AuditSourceRejections = "rejections"
)

// AuditEntry is one audit record. Fields are named to match the panel UI.
type AuditEntry struct {
	ID        int64    `json:"id"`
	At        string   `json:"at"`
	Timestamp string   `json:"timestamp"`
	Event     string   `json:"event"`
	Action    string   `json:"action"`
	KeyID     string   `json:"keyId"`
	KeyName   string   `json:"keyName"`
	GroupID   string   `json:"groupId,omitempty"`
	GroupName string   `json:"groupName,omitempty"`
	ClientIP  string   `json:"clientIp"`
	Method    string   `json:"method"`
	Path      string   `json:"path"`
	Status    int      `json:"status"`
	Reason    string   `json:"reason,omitempty"`
	Detail    string   `json:"detail,omitempty"`
	Fields    []string `json:"fields,omitempty"`
}

// AuditQuery filters an audit read.
type AuditQuery struct {
	Source   string
	KeyID    string
	GroupID  string
	Event    string
	Query    string
	Status   int
	Page     int
	PageSize int
}

// AuditPage is the response body of GET /api/jbox/api-keys/audit.
type AuditPage struct {
	Page       int          `json:"page"`
	PageSize   int          `json:"pageSize"`
	Total      int          `json:"total"`
	Source     string       `json:"source"`
	Items      []AuditEntry `json:"items"`
	Rejections []AuditEntry `json:"rejections"`
}

// AuditLog keeps a bounded in-memory ring buffer plus a KV mirror.
type AuditLog struct {
	kv *storage.Store

	mu      sync.Mutex
	entries []AuditEntry
	nextID  int64
	seq     uint64
}

// NewAuditLog creates the audit log and restores persisted entries.
func NewAuditLog(kv *storage.Store) *AuditLog {
	a := &AuditLog{kv: kv, entries: make([]AuditEntry, 0, AuditMaxEntries)}
	a.load()
	return a
}

func (a *AuditLog) load() {
	if a.kv == nil {
		return
	}
	raw, ok, err := a.kv.GetKV(KVKeyAudit)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return
	}
	var entries []AuditEntry
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return
	}
	if len(entries) > AuditMaxEntries {
		entries = entries[len(entries)-AuditMaxEntries:]
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = entries
	for _, e := range entries {
		if e.ID > a.nextID {
			a.nextID = e.ID
		}
	}
}

// Record appends an entry, trimming the ring buffer and mirroring to KV.
// Entries with an empty event are ignored so callers can pass partial records.
func (a *AuditLog) Record(e AuditEntry) {
	if a == nil {
		return
	}
	now := time.Now().UTC()
	if e.Event == "" {
		return
	}
	a.mu.Lock()
	a.nextID++
	e.ID = a.nextID
	if e.At == "" {
		e.At = now.Format(time.RFC3339Nano)
	}
	if e.Timestamp == "" {
		e.Timestamp = e.At
	}
	if e.Action == "" {
		e.Action = e.Event
	}
	a.entries = append(a.entries, e)
	if len(a.entries) > AuditMaxEntries {
		trimmed := make([]AuditEntry, AuditMaxEntries)
		copy(trimmed, a.entries[len(a.entries)-AuditMaxEntries:])
		a.entries = trimmed
	}
	snapshot := make([]AuditEntry, len(a.entries))
	copy(snapshot, a.entries)
	a.seq++
	a.mu.Unlock()
	a.persist(snapshot)
}

func (a *AuditLog) persist(entries []AuditEntry) {
	if a.kv == nil {
		return
	}
	if len(entries) > AuditPersistMax {
		entries = entries[len(entries)-AuditPersistMax:]
	}
	buf, err := json.Marshal(entries)
	if err != nil {
		return
	}
	_ = a.kv.SetKV(KVKeyAudit, string(buf))
}

// Len returns the current number of buffered entries.
func (a *AuditLog) Len() int {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.entries)
}

// Query returns a filtered page of audit entries, newest first.
func (a *AuditLog) Query(q AuditQuery) (AuditPage, error) {
	source := strings.TrimSpace(q.Source)
	if source == "" {
		source = AuditSourcePersistent
	}
	if source != AuditSourcePersistent && source != AuditSourceRejections {
		return AuditPage{}, fmt.Errorf("%w: source must be %q or %q", ErrInvalid,
			AuditSourcePersistent, AuditSourceRejections)
	}
	pageSize := q.PageSize
	if pageSize <= 0 {
		pageSize = auditDefaultPageSize
	}
	if pageSize > auditMaxPageSize {
		pageSize = auditMaxPageSize
	}
	page := q.Page
	if page <= 0 {
		page = 1
	}

	var snapshot []AuditEntry
	if a != nil {
		a.mu.Lock()
		snapshot = make([]AuditEntry, len(a.entries))
		copy(snapshot, a.entries)
		a.mu.Unlock()
	}
	// newest first
	sort.Slice(snapshot, func(i, j int) bool { return snapshot[i].ID > snapshot[j].ID })

	keyID := strings.TrimSpace(q.KeyID)
	groupID := strings.TrimSpace(q.GroupID)
	event := strings.ToLower(strings.TrimSpace(q.Event))
	text := strings.ToLower(strings.TrimSpace(q.Query))
	wantRejections := source == AuditSourceRejections

	filtered := make([]AuditEntry, 0, len(snapshot))
	for _, e := range snapshot {
		isRejection := isRejectionEntry(e)
		if wantRejections != isRejection {
			continue
		}
		if keyID != "" && e.KeyID != keyID {
			continue
		}
		if groupID != "" && e.GroupID != groupID {
			continue
		}
		if event != "" && !strings.EqualFold(e.Event, event) {
			continue
		}
		if q.Status != 0 && e.Status != q.Status {
			continue
		}
		if text != "" {
			hay := strings.ToLower(strings.Join([]string{
				e.KeyName, e.GroupName, e.ClientIP, e.Method, e.Path, e.Detail, e.Reason,
			}, " "))
			if !strings.Contains(hay, text) {
				continue
			}
		}
		filtered = append(filtered, e)
	}

	total := len(filtered)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	window := filtered[start:end]

	out := AuditPage{
		Page:       page,
		PageSize:   pageSize,
		Total:      total,
		Source:     source,
		Items:      []AuditEntry{},
		Rejections: []AuditEntry{},
	}
	if wantRejections {
		out.Rejections = append(out.Rejections, window...)
	} else {
		out.Items = append(out.Items, window...)
	}
	return out, nil
}

// isRejectionEntry classifies a record as a credential rejection rather than a
// lifecycle/mutation event.
func isRejectionEntry(e AuditEntry) bool {
	if e.Event == EventAPIDenied {
		return true
	}
	if e.Status == 401 || e.Status == 403 || e.Status == 429 {
		return true
	}
	if strings.EqualFold(e.Reason, "invalid_key") || strings.EqualFold(e.Reason, "rate_limited") ||
		strings.EqualFold(e.Reason, "ip_throttled") || strings.EqualFold(e.Reason, "scope_denied") ||
		strings.EqualFold(e.Reason, "expired") || strings.EqualFold(e.Reason, "disabled") {
		return true
	}
	return false
}

// RecordLifecycle logs a key/group lifecycle event.
func (a *AuditLog) RecordLifecycle(event, keyID, keyName, groupID, groupName, clientIP, method, path string, status int) {
	a.Record(AuditEntry{
		Event:     event,
		KeyID:     keyID,
		KeyName:   keyName,
		GroupID:   groupID,
		GroupName: groupName,
		ClientIP:  clientIP,
		Method:    method,
		Path:      path,
		Status:    status,
	})
}

// RecordRejection logs a denied request.
func (a *AuditLog) RecordRejection(keyID, keyName, clientIP, method, path, reason string, status int) {
	a.Record(AuditEntry{
		Event:    EventAPIDenied,
		KeyID:    keyID,
		KeyName:  keyName,
		ClientIP: clientIP,
		Method:   method,
		Path:     path,
		Status:   status,
		Reason:   reason,
		Detail:   reason,
	})
}
