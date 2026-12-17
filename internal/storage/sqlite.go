package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps the SQLite database used by jbox-panel.
type Store struct {
	db            *sql.DB
	latencyWrites atomic.Int64
}

// AutoUpdateConfig represents a subscription's periodic update schedule.
type AutoUpdateConfig struct {
	Enabled bool   `json:"enabled"`
	Days    int    `json:"days"`
	Hour    int    `json:"hour"`
	Mode    string `json:"mode,omitempty"`
	Hours   int    `json:"hours,omitempty"`
}

// Subscription represents a proxy subscription source.
type Subscription struct {
	ID            string           `json:"id"`
	Name          string           `json:"name"`
	URL           string           `json:"url"`
	Enabled       bool             `json:"enabled"`
	AutoUpdate    AutoUpdateConfig `json:"autoUpdate"`
	NodeCount     int              `json:"nodeCount"`
	UpdatedAt     string           `json:"updatedAt"`
	LastError     string           `json:"lastError,omitempty"`
	Meta          map[string]any   `json:"meta,omitempty"`
	RenameOptions map[string]any   `json:"renameOptions,omitempty"`
}

// Node represents a parsed proxy node.
type Node struct {
	ID           string         `json:"id"`
	SubID        string         `json:"subId"`
	Subscription string         `json:"subscription"`
	Name         string         `json:"name"`
	Tag          string         `json:"tag"`
	Protocol     string         `json:"protocol"`
	Server       string         `json:"server"`
	Port         int            `json:"port"`
	Extra        map[string]any `json:"extra,omitempty"`
	LatencyMs    int            `json:"latencyMs"`
	QualityScore float64        `json:"qualityScore"`
}

// Group represents a proxy selector / urltest / fallback / built-in group.
type Group struct {
	ID                 string         `json:"id"`
	Name               string         `json:"name"`
	Kind               string         `json:"kind,omitempty"` // "direct", "block", or ""
	Type               string         `json:"type"`           // selector, urltest, fallback, loadbalance
	Mode               string         `json:"mode,omitempty"` // "dynamic" or "static"
	Enabled            bool           `json:"enabled"`
	Dynamic            bool           `json:"dynamic,omitempty"`
	Icon               string         `json:"icon,omitempty"`
	IconScale          int            `json:"iconScale"`
	Interval           any            `json:"interval,omitempty"`
	Tolerance          int            `json:"tolerance,omitempty"`
	IdleTimeout        string         `json:"idleTimeout,omitempty"`
	KeywordMode        string         `json:"keywordMode,omitempty"`
	Keywords           []string       `json:"keywords"`
	ExcludeKeywords    []string       `json:"excludeKeywords,omitempty"`
	SubscriptionIDs    []string       `json:"subscriptionIds,omitempty"`
	TestURL            string         `json:"testUrl,omitempty"`
	ExpectedStatus     string         `json:"expectedStatus,omitempty"`
	Bandwidth          bool           `json:"bandwidth,omitempty"`
	BusinessPreference bool           `json:"businessPreference,omitempty"`
	Members            []string       `json:"members"`
	Outbounds          []string       `json:"outbounds,omitempty"`
	Raw                map[string]any `json:"raw,omitempty"`
}

// ContentFilter represents a Surge/Clash/AdBlock rewrite or filter rule list.
type ContentFilter struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Dialect   string `json:"dialect"` // surge, clash, hosts
	SourceURL string `json:"sourceUrl,omitempty"`
	Content   string `json:"content"`
	Enabled   bool   `json:"enabled"`
	UpdatedAt string `json:"updatedAt"`
}

// DNSFilterRecord represents a DNS filter rule or query record.
type DNSFilterRecord struct {
	ID        int64  `json:"id"`
	Domain    string `json:"domain"`
	Result    string `json:"result"` // allow, block, rewrite
	Target    string `json:"target,omitempty"`
	Hits      int64  `json:"hits"`
	UpdatedAt string `json:"updatedAt"`
}

// Open initializes the SQLite database and creates required tables.
func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite allows a single writer at a time. Serializing all access through one
	// pooled connection avoids SQLITE_BUSY races between concurrent requests.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	var busyTimeout int
	if err := db.QueryRow(`PRAGMA busy_timeout=5000;`).Scan(&busyTimeout); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("set busy_timeout: %w", err)
	}
	var journalMode string
	if err := db.QueryRow(`PRAGMA journal_mode=WAL;`).Scan(&journalMode); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("set journal_mode: %w", err)
	}
	if err := checkIntegrity(db); err != nil {
		log.Printf("storage: sqlite integrity check failed for %s: %v", dbPath, err)
	}

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// checkIntegrity runs PRAGMA quick_check and reports any non-"ok" result rows.
func checkIntegrity(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA quick_check;`)
	if err != nil {
		return fmt.Errorf("quick_check query: %w", err)
	}
	defer rows.Close()
	var problems []string
	for rows.Next() {
		var res string
		if scanErr := rows.Scan(&res); scanErr != nil {
			problems = append(problems, scanErr.Error())
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(res), "ok") {
			problems = append(problems, strings.TrimSpace(res))
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("quick_check rows: %w", err)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d problem(s) reported by quick_check: %s", len(problems), strings.Join(problems, "; "))
	}
	return nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS kv_storage (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS subscriptions (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			url TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			auto_update INTEGER NOT NULL DEFAULT 1,
			auto_update_json TEXT NOT NULL DEFAULT '{}',
			node_count INTEGER NOT NULL DEFAULT 0,
			raw_content TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		);`,
		`ALTER TABLE subscriptions ADD COLUMN auto_update_json TEXT NOT NULL DEFAULT '{}';`,
		`ALTER TABLE subscriptions ADD COLUMN meta_json TEXT NOT NULL DEFAULT '{}';`,
		`CREATE TABLE IF NOT EXISTS nodes (
			id TEXT PRIMARY KEY,
			sub_id TEXT NOT NULL,
			tag TEXT NOT NULL,
			protocol TEXT NOT NULL,
			server TEXT NOT NULL,
			port INTEGER NOT NULL,
			extra_json TEXT NOT NULL DEFAULT '{}',
			latency_ms INTEGER NOT NULL DEFAULT -1,
			quality_score REAL NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS groups (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			type TEXT NOT NULL,
			outbounds_json TEXT NOT NULL DEFAULT '[]'
		);`,
		`CREATE TABLE IF NOT EXISTS content_filters (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			dialect TEXT NOT NULL DEFAULT 'surge',
			source_url TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 1,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS dns_filter_records (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			domain TEXT NOT NULL,
			result TEXT NOT NULL,
			target TEXT NOT NULL DEFAULT '',
			hits INTEGER NOT NULL DEFAULT 1,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS traffic_daily (
			day TEXT PRIMARY KEY,
			upload INTEGER NOT NULL DEFAULT 0,
			download INTEGER NOT NULL DEFAULT 0,
			conns INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS traffic_hourly_detail (
			day TEXT NOT NULL,
			hour INTEGER NOT NULL,
			client TEXT NOT NULL,
			node TEXT NOT NULL,
			host TEXT NOT NULL,
			is_direct INTEGER NOT NULL DEFAULT 0,
			upload INTEGER NOT NULL DEFAULT 0,
			download INTEGER NOT NULL DEFAULT 0,
			conns INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (day, hour, client, node, host)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_traffic_hourly_day ON traffic_hourly_detail(day);`,
		`CREATE TABLE IF NOT EXISTS latency_samples (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			tag TEXT NOT NULL,
			latency_ms INTEGER NOT NULL,
			score REAL NOT NULL,
			sampled_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS rulesets (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			url TEXT NOT NULL,
			format TEXT NOT NULL DEFAULT 'srs',
			behavior TEXT NOT NULL DEFAULT 'domain',
			entry_count INTEGER NOT NULL DEFAULT 0,
			content TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		);`,
		authSessionsSchema,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			if len(stmt) >= 11 && stmt[:11] == "ALTER TABLE" {
				continue
			}
			return fmt.Errorf("migrate: %w", err)
		}
	}
	s.seedDefaultGroups()
	return nil
}

func (s *Store) seedDefaultGroups() {
	var cnt int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM groups`).Scan(&cnt); err != nil {
		return
	}
	if cnt > 0 {
		// Upgrade legacy default groups missing icon/interval-string
		existing, _ := s.ListGroups()
		if len(existing) == 4 && existing[0].Icon == "" {
			_ = s.ReplaceGroups([]Group{
				{ID: "builtin-direct", Name: "直连", Kind: "direct", Type: "selector", Mode: "static", Enabled: true, Icon: "misc:dart", KeywordMode: "or", Keywords: []string{}, Members: []string{}},
				{ID: "all-auto", Name: "所有-自动", Type: "urltest", Mode: "dynamic", Enabled: true, Icon: "globe:earth-asia", IdleTimeout: "12h", Interval: "1800s", Tolerance: 100, KeywordMode: "or", Keywords: []string{}, SubscriptionIDs: []string{}, Members: []string{}},
				{ID: "all-manual", Name: "所有-手动", Type: "selector", Mode: "dynamic", Enabled: true, Icon: "globe:earth-meridians", KeywordMode: "or", Keywords: []string{}, Members: []string{}},
				{ID: "builtin-block", Name: "拒绝", Kind: "block", Type: "selector", Mode: "static", Enabled: true, Icon: "misc:cross", KeywordMode: "or", Keywords: []string{}, Members: []string{}},
			})
		}
		return
	}
	_ = s.ReplaceGroups([]Group{
		{ID: "builtin-direct", Name: "直连", Kind: "direct", Type: "selector", Mode: "static", Enabled: true, Icon: "misc:dart", KeywordMode: "or", Keywords: []string{}, Members: []string{}},
		{ID: "all-auto", Name: "所有-自动", Type: "urltest", Mode: "dynamic", Enabled: true, Icon: "globe:earth-asia", IdleTimeout: "12h", Interval: "1800s", Tolerance: 100, KeywordMode: "or", Keywords: []string{}, SubscriptionIDs: []string{}, Members: []string{}},
		{ID: "all-manual", Name: "所有-手动", Type: "selector", Mode: "dynamic", Enabled: true, Icon: "globe:earth-meridians", KeywordMode: "or", Keywords: []string{}, Members: []string{}},
		{ID: "builtin-block", Name: "拒绝", Kind: "block", Type: "selector", Mode: "static", Enabled: true, Icon: "misc:cross", KeywordMode: "or", Keywords: []string{}, Members: []string{}},
	})
}

// GetKV retrieves a value from kv_storage.
func (s *Store) GetKV(key string) (string, bool, error) {
	var val string
	err := s.db.QueryRow(`SELECT value FROM kv_storage WHERE key = ?`, key).Scan(&val)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

// SetKV upserts a key-value pair in kv_storage.
func (s *Store) SetKV(key, val string) error {
	_, err := s.db.Exec(
		`INSERT INTO kv_storage(key, value, updated_at) VALUES(?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		key, val, time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

// DeleteKV removes a key from kv_storage.
func (s *Store) DeleteKV(key string) error {
	_, err := s.db.Exec(`DELETE FROM kv_storage WHERE key = ?`, key)
	return err
}

// GetAllKV returns all key-value pairs (used by /api/storage).
func (s *Store) GetAllKV() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT key, value FROM kv_storage WHERE key NOT LIKE '__internal_%'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// ListSubscriptions returns all saved subscriptions.
func (s *Store) ListSubscriptions() ([]Subscription, error) {
	rows, err := s.db.Query(`SELECT id, name, url, enabled, auto_update, auto_update_json, COALESCE(meta_json, '{}'), node_count, last_error, updated_at FROM subscriptions ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Subscription
	for rows.Next() {
		var sub Subscription
		var en, au int
		var auJSON, metaJSON string
		if err := rows.Scan(&sub.ID, &sub.Name, &sub.URL, &en, &au, &auJSON, &metaJSON, &sub.NodeCount, &sub.LastError, &sub.UpdatedAt); err != nil {
			return nil, err
		}
		sub.Enabled = en != 0
		sub.AutoUpdate = AutoUpdateConfig{Enabled: au != 0, Days: 1, Hour: 4, Mode: "days"}
		if auJSON != "" && auJSON != "{}" {
			_ = json.Unmarshal([]byte(auJSON), &sub.AutoUpdate)
		}
		if metaJSON != "" && metaJSON != "{}" {
			_ = json.Unmarshal([]byte(metaJSON), &sub.Meta)
			if ro, ok := sub.Meta["renameOptions"].(map[string]any); ok {
				sub.RenameOptions = ro
			}
		}
		list = append(list, sub)
	}
	if list == nil {
		list = []Subscription{}
	}
	return list, rows.Err()
}

// UpsertSubscription saves or updates a subscription.
func (s *Store) UpsertSubscription(sub Subscription) error {
	en, au := 0, 0
	if sub.Enabled {
		en = 1
	}
	if sub.AutoUpdate.Enabled {
		au = 1
	}
	if sub.AutoUpdate.Days <= 0 {
		sub.AutoUpdate.Days = 1
	}
	if sub.AutoUpdate.Mode == "" {
		sub.AutoUpdate.Mode = "days"
	}
	auBytes, _ := json.Marshal(sub.AutoUpdate)
	if sub.RenameOptions != nil {
		if sub.Meta == nil {
			sub.Meta = map[string]any{}
		}
		sub.Meta["renameOptions"] = sub.RenameOptions
	}
	metaBytes := []byte("{}")
	if len(sub.Meta) > 0 {
		if b, err := json.Marshal(sub.Meta); err == nil {
			metaBytes = b
		}
	}
	if sub.UpdatedAt == "" {
		sub.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.db.Exec(
		`INSERT INTO subscriptions(id, name, url, enabled, auto_update, auto_update_json, meta_json, node_count, last_error, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   name=excluded.name, url=excluded.url, enabled=excluded.enabled,
		   auto_update=excluded.auto_update, auto_update_json=excluded.auto_update_json,
		   meta_json=excluded.meta_json, node_count=excluded.node_count,
		   last_error=excluded.last_error, updated_at=excluded.updated_at`,
		sub.ID, sub.Name, sub.URL, en, au, string(auBytes), string(metaBytes), sub.NodeCount, sub.LastError, sub.UpdatedAt,
	)
	return err
}

// DeleteSubscription removes a subscription and its nodes.
func (s *Store) DeleteSubscription(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM nodes WHERE sub_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM subscriptions WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ReplaceSubNodes replaces all nodes belonging to a subscription.
func (s *Store) ReplaceSubNodes(subID string, nodes []Node) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM nodes WHERE sub_id = ?`, subID); err != nil {
		return err
	}
	for _, n := range nodes {
		extraBytes, _ := json.Marshal(n.Extra)
		if _, err := tx.Exec(
			`INSERT INTO nodes(id, sub_id, tag, protocol, server, port, extra_json, latency_ms, quality_score)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			n.ID, subID, n.Tag, n.Protocol, n.Server, n.Port, string(extraBytes), n.LatencyMs, n.QualityScore,
		); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE subscriptions SET node_count = ?, updated_at = ? WHERE id = ?`,
		len(nodes), time.Now().UTC().Format(time.RFC3339), subID); err != nil {
		return err
	}
	return tx.Commit()
}

// ListNodes returns all enabled subscription nodes (or all if onlyEnabled is false).
func (s *Store) ListNodes(onlyEnabled bool) ([]Node, error) {
	q := `SELECT n.id, n.sub_id, COALESCE(s.name, ''), n.tag, n.protocol, n.server, n.port, n.extra_json, n.latency_ms, n.quality_score
	      FROM nodes n LEFT JOIN subscriptions s ON n.sub_id = s.id`
	if onlyEnabled {
		q += ` WHERE s.enabled = 1`
	}
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Node
	for rows.Next() {
		var n Node
		var extraStr string
		if err := rows.Scan(&n.ID, &n.SubID, &n.Subscription, &n.Tag, &n.Protocol, &n.Server, &n.Port, &extraStr, &n.LatencyMs, &n.QualityScore); err != nil {
			return nil, err
		}
		n.Name = n.Tag
		_ = json.Unmarshal([]byte(extraStr), &n.Extra)
		list = append(list, n)
	}
	if list == nil {
		list = []Node{}
	}
	return list, rows.Err()
}

// UpdateNodeMetrics updates latency and quality score for a node.
func (s *Store) UpdateNodeMetrics(tag string, latencyMs int, score float64) error {
	_, err := s.db.Exec(`UPDATE nodes SET latency_ms = ?, quality_score = ? WHERE tag = ?`, latencyMs, score, tag)
	return err
}

// RenameNodesByTag atomically renames node tags in nodes, latency_samples, and groups.
func (s *Store) RenameNodesByTag(renames map[string]string) error {
	if len(renames) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for oldTag, newTag := range renames {
		if oldTag == "" || newTag == "" || oldTag == newTag {
			continue
		}
		if _, err := tx.Exec(`UPDATE nodes SET tag = ? WHERE tag = ?`, newTag, oldTag); err != nil {
			return err
		}
		_, _ = tx.Exec(`UPDATE latency_samples SET tag = ? WHERE tag = ?`, newTag, oldTag)
	}

	// Keep existing proxy groups (e.g. user-created static groups) in sync with renamed node tags.
	rows, err := tx.Query(`SELECT id, outbounds_json FROM groups`)
	if err == nil {
		type grpUpdate struct {
			id   string
			json string
		}
		var updates []grpUpdate
		for rows.Next() {
			var gid, raw string
			if rows.Scan(&gid, &raw) != nil || raw == "" {
				continue
			}
			var obj map[string]any
			if json.Unmarshal([]byte(raw), &obj) != nil {
				continue
			}
			changed := false
			for _, key := range []string{"members", "outbounds"} {
				if arr, ok := obj[key].([]any); ok {
					for i, v := range arr {
						if sTag, ok := v.(string); ok {
							if nTag, hit := renames[sTag]; hit && nTag != "" {
								arr[i] = nTag
								changed = true
							}
						}
					}
				}
			}
			if lanes, ok := obj["lanes"].([]any); ok {
				for _, l := range lanes {
					if lm, ok := l.(map[string]any); ok {
						if arr, ok := lm["members"].([]any); ok {
							for i, v := range arr {
								if sTag, ok := v.(string); ok {
									if nTag, hit := renames[sTag]; hit && nTag != "" {
										arr[i] = nTag
										changed = true
									}
								}
							}
						}
					}
				}
			}
			if changed {
				if b, err := json.Marshal(obj); err == nil {
					updates = append(updates, grpUpdate{id: gid, json: string(b)})
				}
			}
		}
		_ = rows.Close()
		for _, u := range updates {
			_, _ = tx.Exec(`UPDATE groups SET outbounds_json = ? WHERE id = ?`, u.json, u.id)
		}
	}

	return tx.Commit()
}

// ListGroups returns all configured proxy groups.
func (s *Store) ListGroups() ([]Group, error) {
	rows, err := s.db.Query(`SELECT id, name, type, outbounds_json FROM groups`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Group
	for rows.Next() {
		var g Group
		var obStr string
		if err := rows.Scan(&g.ID, &g.Name, &g.Type, &obStr); err != nil {
			return nil, err
		}
		if len(obStr) > 0 && obStr[0] == '{' {
			g.Enabled = true
			_ = json.Unmarshal([]byte(obStr), &g)
		} else {
			_ = json.Unmarshal([]byte(obStr), &g.Outbounds)
			g.Enabled = true
			if g.Type == "direct" || g.Type == "block" {
				g.Kind = g.Type
			}
		}
		if g.Outbounds == nil {
			g.Outbounds = []string{}
		}
		if g.Members == nil {
			g.Members = []string{}
		}
		if g.Keywords == nil {
			g.Keywords = []string{}
		}
		if len(obStr) > 0 && obStr[0] == '{' {
			var raw map[string]any
			if json.Unmarshal([]byte(obStr), &raw) == nil {
				g.Raw = raw
			}
		}
		if g.Dynamic && g.Mode == "" {
			g.Mode = "dynamic"
		}
		list = append(list, g)
	}
	if list == nil {
		list = []Group{}
	}
	return list, rows.Err()
}

// ReplaceRawGroups replaces all proxy groups preserving all raw JSON fields.
func (s *Store) ReplaceRawGroups(rawGroups []map[string]any) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM groups`); err != nil {
		return err
	}
	for _, m := range rawGroups {
		id, _ := m["id"].(string)
		name, _ := m["name"].(string)
		gType, _ := m["type"].(string)
		metaBytes, _ := json.Marshal(m)
		if _, err := tx.Exec(`INSERT INTO groups(id, name, type, outbounds_json) VALUES(?, ?, ?, ?)`,
			id, name, gType, string(metaBytes)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReplaceGroups replaces all proxy groups.
func (s *Store) ReplaceGroups(groups []Group) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM groups`); err != nil {
		return err
	}
	for _, g := range groups {
		if g.Outbounds == nil {
			g.Outbounds = []string{}
		}
		metaBytes, _ := json.Marshal(g)
		if _, err := tx.Exec(`INSERT INTO groups(id, name, type, outbounds_json) VALUES(?, ?, ?, ?)`,
			g.ID, g.Name, g.Type, string(metaBytes)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListContentFilters returns all content filters.
func (s *Store) ListContentFilters() ([]ContentFilter, error) {
	rows, err := s.db.Query(`SELECT id, name, dialect, source_url, content, enabled, updated_at FROM content_filters`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []ContentFilter
	for rows.Next() {
		var cf ContentFilter
		var en int
		if err := rows.Scan(&cf.ID, &cf.Name, &cf.Dialect, &cf.SourceURL, &cf.Content, &en, &cf.UpdatedAt); err != nil {
			return nil, err
		}
		cf.Enabled = en != 0
		list = append(list, cf)
	}
	if list == nil {
		list = []ContentFilter{}
	}
	return list, rows.Err()
}

// UpsertContentFilter saves or updates a content filter.
func (s *Store) UpsertContentFilter(cf ContentFilter) error {
	en := 0
	if cf.Enabled {
		en = 1
	}
	if cf.UpdatedAt == "" {
		cf.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.db.Exec(
		`INSERT INTO content_filters(id, name, dialect, source_url, content, enabled, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   name=excluded.name, dialect=excluded.dialect, source_url=excluded.source_url,
		   content=excluded.content, enabled=excluded.enabled, updated_at=excluded.updated_at`,
		cf.ID, cf.Name, cf.Dialect, cf.SourceURL, cf.Content, en, cf.UpdatedAt,
	)
	return err
}

// DeleteContentFilter removes a content filter.
func (s *Store) DeleteContentFilter(id string) error {
	_, err := s.db.Exec(`DELETE FROM content_filters WHERE id = ?`, id)
	return err
}

// ListDNSFilterRecords queries DNS filter records with optional search/result filter.
func (s *Store) ListDNSFilterRecords(search, result string, page, pageSize int) ([]DNSFilterRecord, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 20
	}
	where := "1=1"
	var args []any
	if search != "" {
		where += " AND domain LIKE ?"
		args = append(args, "%"+search+"%")
	}
	if result != "" && result != "all" {
		where += " AND result = ?"
		args = append(args, result)
	}

	var total int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM dns_filter_records WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * pageSize
	argsWithPage := append(args, pageSize, offset)
	rows, err := s.db.Query(
		"SELECT id, domain, result, target, hits, updated_at FROM dns_filter_records WHERE "+where+" ORDER BY id DESC LIMIT ? OFFSET ?",
		argsWithPage...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var list []DNSFilterRecord
	for rows.Next() {
		var r DNSFilterRecord
		if err := rows.Scan(&r.ID, &r.Domain, &r.Result, &r.Target, &r.Hits, &r.UpdatedAt); err != nil {
			return nil, 0, err
		}
		list = append(list, r)
	}
	if list == nil {
		list = []DNSFilterRecord{}
	}
	return list, total, rows.Err()
}
