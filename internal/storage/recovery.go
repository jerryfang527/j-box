package storage

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"

	_ "modernc.org/sqlite"
)

const (
	// corruptBackupDirName is the directory (next to the database file) where
	// corrupted database files are moved for evidence.
	corruptBackupDirName = "corrupt-backups"
	// maxCorruptBackups is how many corrupt-backup snapshots are kept.
	maxCorruptBackups = 5
)

// salvagedData holds rows rescued from a corrupted database before it is
// moved aside and recreated.
type salvagedData struct {
	kv             []salvagedKV
	subscriptions  []salvagedSubscription
	nodes          []salvagedNode
	groups         []salvagedGroup
	contentFilters []salvagedContentFilter
}

type salvagedKV struct {
	key, value, updatedAt string
}

type salvagedSubscription struct {
	id, name, url            string
	enabled, autoUpdate      int
	autoUpdateJSON, metaJSON string
	nodeCount                int
	rawContent, lastError    string
	updatedAt                string
}

type salvagedNode struct {
	id, subID, tag, protocol, server string
	port                             int
	extraJSON                        string
	latencyMs                        int
	qualityScore                     float64
}

type salvagedGroup struct {
	id, name, groupType, outboundsJSON string
}

type salvagedContentFilter struct {
	id, name, dialect, sourceURL, content string
	enabled                               int
	updatedAt                             string
}

func (d *salvagedData) count() int {
	if d == nil {
		return 0
	}
	return len(d.kv) + len(d.subscriptions) + len(d.nodes) + len(d.groups) + len(d.contentFilters)
}

// OpenWithRecovery opens the SQLite database at dbPath and verifies it with
// PRAGMA quick_check. If the file is corrupt (or cannot be opened), it salvages
// whatever rows it can from the damaged file, moves the corrupt files into
// corrupt-backups/<timestamp>/, recreates a clean database, re-inserts the
// salvaged rows, and prunes old backups. The second return value reports
// whether automatic recovery was triggered.
func OpenWithRecovery(dbPath string) (*Store, bool, error) {
	if !hasPlausibleSQLiteHeader(dbPath) {
		log.Printf("storage: %s does not have a valid SQLite header; attempting recovery", dbPath)
		recovered, recErr := recoverStore(dbPath)
		if recErr != nil {
			return nil, false, recErr
		}
		return recovered, true, nil
	}

	store, err := Open(dbPath)
	if err == nil {
		if healthErr := checkIntegrity(store.db); healthErr == nil {
			return store, false, nil
		} else {
			log.Printf("storage: %s failed integrity check: %v; attempting recovery", dbPath, healthErr)
			_ = store.Close()
		}
	} else {
		log.Printf("storage: open %s failed: %v; attempting recovery", dbPath, err)
	}

	recovered, recErr := recoverStore(dbPath)
	if recErr != nil {
		if err != nil {
			return nil, false, fmt.Errorf("open failed (%v) and recovery failed: %w", err, recErr)
		}
		return nil, false, recErr
	}
	return recovered, true, nil
}

// hasPlausibleSQLiteHeader reports whether dbPath is missing, empty (a fresh
// database is valid to SQLite) or starts with the SQLite file magic. Running
// this check before Open preserves -wal/-shm evidence, because SQLite deletes
// those sidecar files when it fails to open a non-database file.
func hasPlausibleSQLiteHeader(dbPath string) bool {
	f, err := os.Open(dbPath)
	if err != nil {
		return true // let Open create/report it
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return true
	}
	if st.Size() == 0 {
		return true
	}
	var hdr [16]byte
	n, err := f.Read(hdr[:])
	if err != nil && n == 0 {
		return true
	}
	if n >= len(sqliteMagic) {
		return string(hdr[:len(sqliteMagic)]) == sqliteMagic
	}
	return false
}

const sqliteMagic = "SQLite format 3\x00"

// recoverStore performs the salvage -> move -> recreate -> prune sequence.
func recoverStore(dbPath string) (*Store, error) {
	salvaged := salvageAppStorage(dbPath)
	backupDir, err := moveCorruptFiles(dbPath, time.Now().UTC())
	if err != nil {
		log.Printf("storage: move corrupt files for %s: %v", dbPath, err)
	}
	if backupDir != "" {
		pruneOldBackups(filepath.Join(filepath.Dir(dbPath), corruptBackupDirName))
	}
	store, err := recreateWithSalvaged(dbPath, salvaged)
	if err != nil {
		return nil, err
	}
	log.Printf("storage: recovered %s (backup=%s, salvaged=%d rows)", dbPath, backupDir, salvaged.count())
	return store, nil
}

// salvageAppStorage best-effort reads core tables from a corrupted database in
// read-only mode. Each table is read independently: a broken table is skipped
// without preventing the others from being salvaged.
func salvageAppStorage(dbPath string) *salvagedData {
	out := &salvagedData{}
	dsn := "file:" + dbPath + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		log.Printf("storage: salvage open %s: %v", dbPath, err)
		return out
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)

	salvageTable("kv_storage", func() { out.kv = salvageKV(db) })
	salvageTable("subscriptions", func() { out.subscriptions = salvageSubscriptions(db) })
	salvageTable("nodes", func() { out.nodes = salvageNodes(db) })
	salvageTable("groups", func() { out.groups = salvageGroups(db) })
	salvageTable("content_filters", func() { out.contentFilters = salvageContentFilters(db) })
	return out
}

// salvageTable isolates one table read so panics/errors stay local.
func salvageTable(name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("storage: salvage %s panicked: %v", name, r)
		}
	}()
	fn()
}

func salvageKV(db *sql.DB) []salvagedKV {
	rows, err := db.Query(`SELECT key, value, updated_at FROM kv_storage`)
	if err != nil {
		log.Printf("storage: salvage kv_storage: %v", err)
		return nil
	}
	defer rows.Close()
	var out []salvagedKV
	for rows.Next() {
		var r salvagedKV
		if err := rows.Scan(&r.key, &r.value, &r.updatedAt); err != nil {
			log.Printf("storage: salvage kv_storage row: %v", err)
			break
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		log.Printf("storage: salvage kv_storage rows: %v", err)
	}
	return out
}

func salvageSubscriptions(db *sql.DB) []salvagedSubscription {
	rows, err := db.Query(`SELECT id, name, url, enabled, auto_update, auto_update_json, COALESCE(meta_json, '{}'), node_count, COALESCE(raw_content, ''), last_error, updated_at FROM subscriptions`)
	if err != nil {
		log.Printf("storage: salvage subscriptions: %v", err)
		return nil
	}
	defer rows.Close()
	var out []salvagedSubscription
	for rows.Next() {
		var r salvagedSubscription
		if err := rows.Scan(&r.id, &r.name, &r.url, &r.enabled, &r.autoUpdate, &r.autoUpdateJSON, &r.metaJSON, &r.nodeCount, &r.rawContent, &r.lastError, &r.updatedAt); err != nil {
			log.Printf("storage: salvage subscriptions row: %v", err)
			break
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		log.Printf("storage: salvage subscriptions rows: %v", err)
	}
	return out
}

func salvageNodes(db *sql.DB) []salvagedNode {
	rows, err := db.Query(`SELECT id, sub_id, tag, protocol, server, port, COALESCE(extra_json, '{}'), latency_ms, quality_score FROM nodes`)
	if err != nil {
		log.Printf("storage: salvage nodes: %v", err)
		return nil
	}
	defer rows.Close()
	var out []salvagedNode
	for rows.Next() {
		var r salvagedNode
		if err := rows.Scan(&r.id, &r.subID, &r.tag, &r.protocol, &r.server, &r.port, &r.extraJSON, &r.latencyMs, &r.qualityScore); err != nil {
			log.Printf("storage: salvage nodes row: %v", err)
			break
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		log.Printf("storage: salvage nodes rows: %v", err)
	}
	return out
}

func salvageGroups(db *sql.DB) []salvagedGroup {
	rows, err := db.Query(`SELECT id, name, type, COALESCE(outbounds_json, '[]') FROM groups`)
	if err != nil {
		log.Printf("storage: salvage groups: %v", err)
		return nil
	}
	defer rows.Close()
	var out []salvagedGroup
	for rows.Next() {
		var r salvagedGroup
		if err := rows.Scan(&r.id, &r.name, &r.groupType, &r.outboundsJSON); err != nil {
			log.Printf("storage: salvage groups row: %v", err)
			break
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		log.Printf("storage: salvage groups rows: %v", err)
	}
	return out
}

func salvageContentFilters(db *sql.DB) []salvagedContentFilter {
	rows, err := db.Query(`SELECT id, name, dialect, source_url, content, enabled, updated_at FROM content_filters`)
	if err != nil {
		log.Printf("storage: salvage content_filters: %v", err)
		return nil
	}
	defer rows.Close()
	var out []salvagedContentFilter
	for rows.Next() {
		var r salvagedContentFilter
		if err := rows.Scan(&r.id, &r.name, &r.dialect, &r.sourceURL, &r.content, &r.enabled, &r.updatedAt); err != nil {
			log.Printf("storage: salvage content_filters row: %v", err)
			break
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		log.Printf("storage: salvage content_filters rows: %v", err)
	}
	return out
}

// moveCorruptFiles moves <dbPath> plus its -wal/-shm siblings into
// corrupt-backups/<timestamp>/ in the same directory. Missing files are
// skipped. Returns the backup directory ("" if nothing was moved).
func moveCorruptFiles(dbPath string, ts time.Time) (string, error) {
	base := filepath.Dir(dbPath)
	backupRoot := filepath.Join(base, corruptBackupDirName)
	stamp := ts.Format("20060102-150405.000000000")
	dest := filepath.Join(backupRoot, stamp)

	candidates := []string{dbPath, dbPath + "-wal", dbPath + "-shm"}
	var existing []string
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			existing = append(existing, p)
		}
	}
	if len(existing) == 0 {
		return "", nil
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return "", fmt.Errorf("create corrupt backup dir: %w", err)
	}
	moved := 0
	var firstErr error
	for _, p := range existing {
		target := filepath.Join(dest, filepath.Base(p))
		if err := moveFile(p, target); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("move %s: %w", p, err)
			}
			log.Printf("storage: move corrupt file %s: %v", p, err)
			continue
		}
		moved++
	}
	if moved == 0 {
		_ = os.Remove(dest)
		if firstErr != nil {
			return "", firstErr
		}
		return "", nil
	}
	return dest, firstErr
}

// moveFile renames src to dst, falling back to copy+remove if rename fails.
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return err
	}
	return os.Remove(src)
}

// pruneOldBackups keeps only the newest maxCorruptBackups entries under
// backupRoot, deleting older ones. Timestamp-named entries sort chronologically.
func pruneOldBackups(backupRoot string) error {
	entries, err := os.ReadDir(backupRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	if len(names) <= maxCorruptBackups {
		return nil
	}
	sort.Strings(names)
	excess := len(names) - maxCorruptBackups
	var firstErr error
	for _, name := range names[:excess] {
		if err := os.RemoveAll(filepath.Join(backupRoot, name)); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// recreateWithSalvaged initializes a fresh database at dbPath and inserts the
// salvaged rows in a single transaction.
func recreateWithSalvaged(dbPath string, salvaged *salvagedData) (*Store, error) {
	store, err := Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("recreate database: %w", err)
	}
	if salvaged == nil || salvaged.count() == 0 {
		return store, nil
	}
	tx, err := store.db.Begin()
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("begin salvage restore: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, r := range salvaged.kv {
		if _, err := tx.Exec(
			`INSERT OR REPLACE INTO kv_storage(key, value, updated_at) VALUES(?, ?, ?)`,
			r.key, r.value, r.updatedAt,
		); err != nil {
			log.Printf("storage: restore kv %q: %v", r.key, err)
		}
	}
	for _, r := range salvaged.subscriptions {
		if _, err := tx.Exec(
			`INSERT OR REPLACE INTO subscriptions(id, name, url, enabled, auto_update, auto_update_json, meta_json, node_count, raw_content, last_error, updated_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.id, r.name, r.url, r.enabled, r.autoUpdate, r.autoUpdateJSON, r.metaJSON, r.nodeCount, r.rawContent, r.lastError, r.updatedAt,
		); err != nil {
			log.Printf("storage: restore subscription %q: %v", r.id, err)
		}
	}
	for _, r := range salvaged.nodes {
		if _, err := tx.Exec(
			`INSERT OR REPLACE INTO nodes(id, sub_id, tag, protocol, server, port, extra_json, latency_ms, quality_score)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.id, r.subID, r.tag, r.protocol, r.server, r.port, r.extraJSON, r.latencyMs, r.qualityScore,
		); err != nil {
			log.Printf("storage: restore node %q: %v", r.id, err)
		}
	}
	for _, r := range salvaged.groups {
		if _, err := tx.Exec(
			`INSERT OR REPLACE INTO groups(id, name, type, outbounds_json) VALUES(?, ?, ?, ?)`,
			r.id, r.name, r.groupType, r.outboundsJSON,
		); err != nil {
			log.Printf("storage: restore group %q: %v", r.id, err)
		}
	}
	for _, r := range salvaged.contentFilters {
		if _, err := tx.Exec(
			`INSERT OR REPLACE INTO content_filters(id, name, dialect, source_url, content, enabled, updated_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?)`,
			r.id, r.name, r.dialect, r.sourceURL, r.content, r.enabled, r.updatedAt,
		); err != nil {
			log.Printf("storage: restore content filter %q: %v", r.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("commit salvage restore: %w", err)
	}
	return store, nil
}
