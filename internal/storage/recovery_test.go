package storage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenWithRecoveryHealthy(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "jbox.sqlite")
	store, recovered, err := OpenWithRecovery(dbPath)
	if err != nil {
		t.Fatalf("OpenWithRecovery: %v", err)
	}
	defer func() { _ = store.Close() }()
	if recovered {
		t.Fatal("recovered = true for a healthy database, want false")
	}
	if err := store.SetKV("k", "v"); err != nil {
		t.Fatalf("SetKV: %v", err)
	}
	got, ok, err := store.GetKV("k")
	if err != nil || !ok || got != "v" {
		t.Fatalf("GetKV = (%q, %v, %v), want (\"v\", true, nil)", got, ok, err)
	}
	// No corrupt-backups dir should be created for a healthy open.
	if _, err := os.Stat(filepath.Join(filepath.Dir(dbPath), corruptBackupDirName)); !os.IsNotExist(err) {
		t.Fatalf("corrupt-backups dir exists for healthy database (err=%v)", err)
	}
}

func TestOpenWithRecoveryCorruptFile(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "jbox.sqlite")

	// Simulate a power-loss corrupted database: overwrite the file with
	// random-looking garbage bytes that are not a valid SQLite header.
	garbage := make([]byte, 8192)
	for i := range garbage {
		garbage[i] = byte((i*31 + 7) % 251)
	}
	// Ensure it does not accidentally start with the SQLite magic header.
	copy(garbage, []byte("JBOX-CORRUPT-GARBAGE"))
	if err := os.WriteFile(dbPath, garbage, 0o644); err != nil {
		t.Fatalf("write garbage db: %v", err)
	}
	if err := os.WriteFile(dbPath+"-wal", []byte("corrupt-wal-bytes"), 0o644); err != nil {
		t.Fatalf("write garbage wal: %v", err)
	}

	store, recovered, err := OpenWithRecovery(dbPath)
	if err != nil {
		t.Fatalf("OpenWithRecovery on corrupt db: %v", err)
	}
	defer func() { _ = store.Close() }()
	if !recovered {
		t.Fatal("recovered = false for corrupt database, want true")
	}

	// The new database must be fully usable.
	if err := store.SetKV("after-recovery", "ok"); err != nil {
		t.Fatalf("SetKV after recovery: %v", err)
	}
	if got, ok, err := store.GetKV("after-recovery"); err != nil || !ok || got != "ok" {
		t.Fatalf("GetKV after recovery = (%q, %v, %v), want (\"ok\", true, nil)", got, ok, err)
	}
	if err := checkIntegrity(store.db); err != nil {
		t.Fatalf("recreated db failed integrity check: %v", err)
	}

	// Corrupt files must have been moved into corrupt-backups/<timestamp>/.
	backupRoot := filepath.Join(dir, corruptBackupDirName)
	entries, err := os.ReadDir(backupRoot)
	if err != nil {
		t.Fatalf("read corrupt-backups: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("corrupt-backups entries = %d, want 1", len(entries))
	}
	backupDir := filepath.Join(backupRoot, entries[0].Name())
	movedDB, err := os.ReadFile(filepath.Join(backupDir, "jbox.sqlite"))
	if err != nil {
		t.Fatalf("read moved corrupt db: %v", err)
	}
	if string(movedDB[:len("JBOX-CORRUPT-GARBAGE")]) != "JBOX-CORRUPT-GARBAGE" {
		t.Fatal("moved corrupt backup does not contain the original corrupt bytes")
	}
	if _, err := os.Stat(filepath.Join(backupDir, "jbox.sqlite-wal")); err != nil {
		names, _ := os.ReadDir(backupDir)
		var got []string
		for _, e := range names {
			got = append(got, e.Name())
		}
		t.Fatalf("wal file not moved into backup: %v (dir contents: %v)", err, got)
	}
}

func TestPruneOldBackupsKeepsFiveNewest(t *testing.T) {
	root := filepath.Join(t.TempDir(), corruptBackupDirName)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	names := []string{
		"20260101-000001.000000000",
		"20260101-000002.000000000",
		"20260101-000003.000000000",
		"20260101-000004.000000000",
		"20260101-000005.000000000",
		"20260101-000006.000000000",
		"20260101-000007.000000000",
	}
	for _, name := range names {
		if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneOldBackups(root); err != nil {
		t.Fatalf("pruneOldBackups: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != maxCorruptBackups {
		t.Fatalf("remaining backups = %d, want %d", len(entries), maxCorruptBackups)
	}
	kept := map[string]bool{}
	for _, e := range entries {
		kept[e.Name()] = true
	}
	for _, oldest := range names[:2] {
		if kept[oldest] {
			t.Fatalf("oldest backup %s should have been pruned", oldest)
		}
	}
	for _, newest := range names[2:] {
		if !kept[newest] {
			t.Fatalf("newest backup %s should have been kept", newest)
		}
	}
	// Exactly five entries is a no-op.
	if err := pruneOldBackups(root); err != nil {
		t.Fatalf("pruneOldBackups at limit: %v", err)
	}
	entries, _ = os.ReadDir(root)
	if len(entries) != maxCorruptBackups {
		t.Fatalf("remaining backups after second prune = %d, want %d", len(entries), maxCorruptBackups)
	}
}

func TestSalvageAndRecreateRestoresRows(t *testing.T) {
	srcPath := filepath.Join(t.TempDir(), "src.sqlite")
	src, err := Open(srcPath)
	if err != nil {
		t.Fatalf("Open src: %v", err)
	}
	if err := src.SetKV("theme", "dark"); err != nil {
		t.Fatalf("SetKV: %v", err)
	}
	if err := src.UpsertSubscription(Subscription{ID: "sub1", Name: "Main", URL: "https://example.com/sub", Enabled: true, UpdatedAt: "2026-01-01T00:00:00Z"}); err != nil {
		t.Fatalf("UpsertSubscription: %v", err)
	}
	if err := src.UpsertContentFilter(ContentFilter{ID: "cf1", Name: "ads", Dialect: "clash", Content: "DOMAIN,a.com", Enabled: true}); err != nil {
		t.Fatalf("UpsertContentFilter: %v", err)
	}
	_ = src.Close()

	salvaged := salvageAppStorage(srcPath)
	if len(salvaged.kv) != 1 || len(salvaged.subscriptions) != 1 || len(salvaged.contentFilters) != 1 {
		t.Fatalf("salvaged counts = kv:%d subs:%d cf:%d, want 1/1/1",
			len(salvaged.kv), len(salvaged.subscriptions), len(salvaged.contentFilters))
	}

	dstPath := filepath.Join(t.TempDir(), "dst.sqlite")
	dst, err := recreateWithSalvaged(dstPath, salvaged)
	if err != nil {
		t.Fatalf("recreateWithSalvaged: %v", err)
	}
	defer func() { _ = dst.Close() }()

	if got, ok, err := dst.GetKV("theme"); err != nil || !ok || got != "dark" {
		t.Fatalf("restored kv = (%q, %v, %v)", got, ok, err)
	}
	subs, err := dst.ListSubscriptions()
	if err != nil || len(subs) != 1 || subs[0].ID != "sub1" {
		t.Fatalf("restored subs = %+v, err=%v", subs, err)
	}
	cfs, err := dst.ListContentFilters()
	if err != nil || len(cfs) != 1 || cfs[0].ID != "cf1" {
		t.Fatalf("restored content filters = %+v, err=%v", cfs, err)
	}
}
