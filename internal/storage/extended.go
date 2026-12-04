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

// RecordLatencySample appends a node latency/score sample and trims old history (>5000 rows).
func (s *Store) RecordLatencySample(tag string, latencyMs int, score float64) error {
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.Exec(
		`INSERT INTO latency_samples(tag, latency_ms, score, sampled_at) VALUES(?, ?, ?, ?)`,
		tag, latencyMs, score, now,
	); err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM latency_samples WHERE id NOT IN (SELECT id FROM latency_samples ORDER BY id DESC LIMIT 5000)`)
	return nil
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
