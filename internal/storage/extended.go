package storage

import "time"

// TrafficDay represents aggregated daily upload/download/connection counts.
type TrafficDay struct {
	Day       string `json:"day"`
	Upload    int64  `json:"up"`
	Download  int64  `json:"down"`
	Conns     int64  `json:"conns"`
	UpdatedAt string `json:"updatedAt"`
}

// TrafficDetailDelta represents an incremental traffic record for a (day, hour, client, node, host) tuple.
type TrafficDetailDelta struct {
	Day      string
	Hour     int
	Client   string
	Node     string
	Host     string
	IsDirect bool
	Upload   int64
	Download int64
	Conns    int64
}

// TrafficDetailRow represents a stored hourly traffic breakdown row.
type TrafficDetailRow struct {
	Day      string
	Hour     int
	Client   string
	Node     string
	Host     string
	IsDirect bool
	Upload   int64
	Download int64
	Conns    int64
}

// LatencySample represents a historical node latency/score measurement.
type LatencySample struct {
	ID        int64   `json:"id"`
	Tag       string  `json:"tag"`
	LatencyMs int     `json:"latencyMs"`
	Score     float64 `json:"score"`
	SampledAt string  `json:"sampledAt"`
}

// Ruleset represents an imported/cached routing ruleset.
type Ruleset struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	Format     string `json:"format"`
	Behavior   string `json:"behavior"`
	EntryCount int    `json:"entryCount"`
	Content    string `json:"content,omitempty"`
	UpdatedAt  string `json:"updatedAt"`
}

// AddTrafficDelta increments daily upload/download/conns for the given day (YYYY-MM-DD).
func (s *Store) AddTrafficDelta(day string, upDelta, downDelta, connsDelta int64) error {
	if upDelta < 0 {
		upDelta = 0
	}
	if downDelta < 0 {
		downDelta = 0
	}
	if connsDelta < 0 {
		connsDelta = 0
	}
	_, err := s.db.Exec(
		`INSERT INTO traffic_daily(day, upload, download, conns, updated_at)
		 VALUES(?, ?, ?, ?, ?)
		 ON CONFLICT(day) DO UPDATE SET
		   upload = traffic_daily.upload + excluded.upload,
		   download = traffic_daily.download + excluded.download,
		   conns = traffic_daily.conns + excluded.conns,
		   updated_at = excluded.updated_at`,
		day, upDelta, downDelta, connsDelta, time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

// ListTrafficMonth returns all daily traffic rows for a YYYY-MM prefix.
func (s *Store) ListTrafficMonth(month string) ([]TrafficDay, error) {
	rows, err := s.db.Query(
		`SELECT day, upload, download, conns, updated_at FROM traffic_daily WHERE day LIKE ? ORDER BY day ASC`,
		month+"-%",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []TrafficDay
	for rows.Next() {
		var d TrafficDay
		if err := rows.Scan(&d.Day, &d.Upload, &d.Download, &d.Conns, &d.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	if list == nil {
		list = []TrafficDay{}
	}
	return list, rows.Err()
}

// AddTrafficDetails batch-upserts hourly per-client/node/host traffic deltas in one transaction.
func (s *Store) AddTrafficDetails(deltas []TrafficDetailDelta) error {
	if len(deltas) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO traffic_hourly_detail(day, hour, client, node, host, is_direct, upload, download, conns)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(day, hour, client, node, host) DO UPDATE SET
		  is_direct = excluded.is_direct,
		  upload = traffic_hourly_detail.upload + excluded.upload,
		  download = traffic_hourly_detail.download + excluded.download,
		  conns = traffic_hourly_detail.conns + excluded.conns`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, d := range deltas {
		if d.Upload < 0 {
			d.Upload = 0
		}
		if d.Download < 0 {
			d.Download = 0
		}
		if d.Conns < 0 {
			d.Conns = 0
		}
		if d.Upload == 0 && d.Download == 0 && d.Conns == 0 {
			continue
		}
		isDir := 0
		if d.IsDirect {
			isDir = 1
		}
		if _, err := stmt.Exec(d.Day, d.Hour, d.Client, d.Node, d.Host, isDir, d.Upload, d.Download, d.Conns); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// ListTrafficDetailsByDay returns all hourly detail rows for a given YYYY-MM-DD day.
func (s *Store) ListTrafficDetailsByDay(day string, excludeDirect bool) ([]TrafficDetailRow, error) {
	q := `SELECT day, hour, client, node, host, is_direct, upload, download, conns
		  FROM traffic_hourly_detail WHERE day = ?`
	if excludeDirect {
		q += ` AND is_direct = 0`
	}
	rows, err := s.db.Query(q, day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrafficDetailRow
	for rows.Next() {
		var r TrafficDetailRow
		var isDir int
		if err := rows.Scan(&r.Day, &r.Hour, &r.Client, &r.Node, &r.Host, &isDir, &r.Upload, &r.Download, &r.Conns); err != nil {
			return nil, err
		}
		r.IsDirect = isDir != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListTrafficMonthDetails aggregates daily totals from traffic_hourly_detail for a YYYY-MM month.
func (s *Store) ListTrafficMonthDetails(month string, excludeDirect bool) (map[string]TrafficDay, error) {
	q := `SELECT day, SUM(upload), SUM(download), SUM(conns)
		  FROM traffic_hourly_detail WHERE day LIKE ?`
	if excludeDirect {
		q += ` AND is_direct = 0`
	}
	q += ` GROUP BY day`
	rows, err := s.db.Query(q, month+"-%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]TrafficDay{}
	for rows.Next() {
		var d TrafficDay
		if err := rows.Scan(&d.Day, &d.Upload, &d.Download, &d.Conns); err != nil {
			return nil, err
		}
		out[d.Day] = d
	}
	return out, rows.Err()
}

// PruneTrafficDetails removes detail rows older than keepDays.
func (s *Store) PruneTrafficDetails(keepDays int) {
	if keepDays < 1 {
		keepDays = 7
	}
	cutoff := time.Now().AddDate(0, 0, -keepDays).Format("2006-01-02")
	_, _ = s.db.Exec(`DELETE FROM traffic_hourly_detail WHERE day < ?`, cutoff)
}

const (
	// trafficDetailRetentionDays is how long hourly traffic detail rows are kept.
	trafficDetailRetentionDays = 7
	// trafficDailyRetentionDays is how long aggregated daily traffic rows are kept.
	trafficDailyRetentionDays = 90
)

// Sample retention knobs are variables so tests can shrink the window.
var (
	// latencySampleRetention is the number of newest latency samples kept.
	latencySampleRetention = 5000
	// latencyTrimInterval is how often (in inserts) stale latency samples are trimmed.
	latencyTrimInterval = 100
)

// PruneTrafficDaily removes aggregated daily traffic rows older than keepDays.
func (s *Store) PruneTrafficDaily(keepDays int) {
	if keepDays < 1 {
		keepDays = trafficDailyRetentionDays
	}
	cutoff := time.Now().AddDate(0, 0, -keepDays).Format("2006-01-02")
	_, _ = s.db.Exec(`DELETE FROM traffic_daily WHERE day < ?`, cutoff)
}

// PruneOldTraffic removes expired traffic details (7 days) and daily aggregates (90 days).
func (s *Store) PruneOldTraffic() {
	s.PruneTrafficDetails(trafficDetailRetentionDays)
	s.PruneTrafficDaily(trafficDailyRetentionDays)
}

// RecordLatencySample appends a node latency/score sample. Retention trimming
// (>5000 rows) runs every latencyTrimInterval inserts via a bounded id-range
// delete instead of a full-table NOT IN scan on every write.
func (s *Store) RecordLatencySample(tag string, latencyMs int, score float64) error {
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.Exec(
		`INSERT INTO latency_samples(tag, latency_ms, score, sampled_at) VALUES(?, ?, ?, ?)`,
		tag, latencyMs, score, now,
	); err != nil {
		return err
	}
	every := int64(latencyTrimInterval)
	if every <= 0 {
		every = 1
	}
	if s.latencyWrites.Add(1)%every == 0 {
		s.trimLatencySamples()
	}
	return nil
}

// trimLatencySamples deletes everything older than the newest latencySampleRetention rows.
func (s *Store) trimLatencySamples() {
	_, _ = s.db.Exec(
		`DELETE FROM latency_samples WHERE id <= (
			SELECT id FROM latency_samples ORDER BY id DESC LIMIT 1 OFFSET ?
		)`,
		latencySampleRetention,
	)
}

// ListLatencySamples returns recent latency samples (optionally filtered by tag).
func (s *Store) ListLatencySamples(tag string, limit int) ([]LatencySample, error) {
	if limit <= 0 {
		limit = 500
	} else if limit > 5000 {
		limit = 5000
	}
	var rows interface {
		Next() bool
		Scan(dest ...any) error
		Close() error
		Err() error
	}
	var err error
	if tag != "" {
		rows, err = s.db.Query(
			`SELECT id, tag, latency_ms, score, sampled_at FROM latency_samples WHERE tag = ? ORDER BY id DESC LIMIT ?`,
			tag, limit,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT id, tag, latency_ms, score, sampled_at FROM latency_samples ORDER BY id DESC LIMIT ?`,
			limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []LatencySample
	for rows.Next() {
		var item LatencySample
		if err := rows.Scan(&item.ID, &item.Tag, &item.LatencyMs, &item.Score, &item.SampledAt); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	if list == nil {
		list = []LatencySample{}
	}
	return list, rows.Err()
}

// ListRulesets returns all saved rulesets (without full content body).
func (s *Store) ListRulesets() ([]Ruleset, error) {
	rows, err := s.db.Query(`SELECT id, name, url, format, behavior, entry_count, updated_at FROM rulesets ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Ruleset
	for rows.Next() {
		var r Ruleset
		if err := rows.Scan(&r.ID, &r.Name, &r.URL, &r.Format, &r.Behavior, &r.EntryCount, &r.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	if list == nil {
		list = []Ruleset{}
	}
	return list, rows.Err()
}

// UpsertRuleset saves or updates a ruleset.
func (s *Store) UpsertRuleset(r Ruleset) error {
	if r.UpdatedAt == "" {
		r.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.db.Exec(
		`INSERT INTO rulesets(id, name, url, format, behavior, entry_count, content, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   name=excluded.name, url=excluded.url, format=excluded.format,
		   behavior=excluded.behavior, entry_count=excluded.entry_count,
		   content=excluded.content, updated_at=excluded.updated_at`,
		r.ID, r.Name, r.URL, r.Format, r.Behavior, r.EntryCount, r.Content, r.UpdatedAt,
	)
	return err
}

// GetRulesetContent retrieves the cached content of a ruleset by ID.
func (s *Store) GetRulesetContent(id string) (Ruleset, error) {
	var r Ruleset
	err := s.db.QueryRow(
		`SELECT id, name, url, format, behavior, entry_count, content, updated_at FROM rulesets WHERE id = ?`, id,
	).Scan(&r.ID, &r.Name, &r.URL, &r.Format, &r.Behavior, &r.EntryCount, &r.Content, &r.UpdatedAt)
	return r, err
}
