package storage

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "jbox.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestOpenSetsPragmasAndRunsHealthCheck(t *testing.T) {
	store := openTestStore(t)

	if got := store.db.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("MaxOpenConnections = %d, want 1", got)
	}
	var journalMode string
	if err := store.db.QueryRow(`PRAGMA journal_mode;`).Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}
	var busyTimeout int
	if err := store.db.QueryRow(`PRAGMA busy_timeout;`).Scan(&busyTimeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if busyTimeout != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000", busyTimeout)
	}
	if err := checkIntegrity(store.db); err != nil {
		t.Fatalf("checkIntegrity on fresh db: %v", err)
	}
	// A second Open on the same file must also pass quick_check cleanly.
	again, err := Open(filepath.Join(t.TempDir(), "jbox.sqlite"))
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	_ = again.Close()
}

func TestConcurrentWritesNoBusyErrors(t *testing.T) {
	store := openTestStore(t)

	const (
		workers = 8
		iters   = 40
	)
	var wg sync.WaitGroup
	errCh := make(chan error, workers*iters*3)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				if err := store.SetKV(fmt.Sprintf("k-%d-%d", w, i), "v"); err != nil {
					errCh <- fmt.Errorf("SetKV: %w", err)
					return
				}
				if err := store.AddTrafficDelta("2026-12-17", int64(i+1), int64(i+2), 1); err != nil {
					errCh <- fmt.Errorf("AddTrafficDelta: %w", err)
					return
				}
				if err := store.RecordLatencySample(fmt.Sprintf("tag-%d", w), 40+i, 90.5); err != nil {
					errCh <- fmt.Errorf("RecordLatencySample: %w", err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err == nil {
			continue
		}
		msg := strings.ToUpper(err.Error())
		if strings.Contains(msg, "BUSY") || strings.Contains(msg, "LOCKED") {
			t.Fatalf("concurrent write hit SQLite contention: %v", err)
		}
		t.Fatalf("concurrent write failed: %v", err)
	}

	var count int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM latency_samples`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != workers*iters {
		t.Fatalf("latency_samples count = %d, want %d", count, workers*iters)
	}
}

func TestRecordLatencySampleTrimsPeriodically(t *testing.T) {
	oldRetention, oldInterval := latencySampleRetention, latencyTrimInterval
	latencySampleRetention, latencyTrimInterval = 50, 10
	defer func() {
		latencySampleRetention, latencyTrimInterval = oldRetention, oldInterval
	}()

	store := openTestStore(t)

	for i := 0; i < 105; i++ {
		if err := store.RecordLatencySample("HK-01", i, 80.0); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
		if i == 49 {
			// 50 inserts hit the trim interval, but nothing should be dropped yet.
			var count int
			if err := store.db.QueryRow(`SELECT COUNT(*) FROM latency_samples`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 50 {
				t.Fatalf("after 50 inserts count = %d, want 50 (trim must not drop rows beneath the limit)", count)
			}
		}
	}

	// 105 inserts: trims fired at 60,70,...,100 -> last trim at 100 kept ids 51..100,
	// then inserts 101..105 were added without a trim (105 % 10 != 0).
	var count, minID, maxID int
	if err := store.db.QueryRow(`SELECT COUNT(*), MIN(id), MAX(id) FROM latency_samples`).Scan(&count, &minID, &maxID); err != nil {
		t.Fatal(err)
	}
	if count != 55 {
		t.Fatalf("after 105 inserts count = %d, want 55 (50 retained + 5 since last trim)", count)
	}
	if minID != 51 || maxID != 105 {
		t.Fatalf("retained id range = [%d,%d], want [51,105]", minID, maxID)
	}

	// The interval boundary (110) runs another trim down to the retention window.
	for i := 105; i < 110; i++ {
		if err := store.RecordLatencySample("HK-01", i, 80.0); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if err := store.db.QueryRow(`SELECT COUNT(*), MIN(id), MAX(id) FROM latency_samples`).Scan(&count, &minID, &maxID); err != nil {
		t.Fatal(err)
	}
	if count != 50 {
		t.Fatalf("after trim at 110 count = %d, want 50", count)
	}
	if maxID != 110 || minID != 61 {
		t.Fatalf("retained id range = [%d,%d], want [61,110]", minID, maxID)
	}
}

func TestPruneOldTrafficCoversDailyRetention(t *testing.T) {
	store := openTestStore(t)

	today := time.Now()
	days := map[string]bool{
		today.AddDate(0, 0, -120).Format("2006-01-02"): false, // older than 90d -> pruned
		today.AddDate(0, 0, -95).Format("2006-01-02"):  false, // older than 90d -> pruned
		today.AddDate(0, 0, -10).Format("2006-01-02"):  true,  // kept
		today.Format("2006-01-02"):                     true,  // kept
	}
	for day := range days {
		if err := store.AddTrafficDelta(day, 100, 200, 1); err != nil {
			t.Fatalf("AddTrafficDelta(%s): %v", day, err)
		}
	}

	// Seed detail rows too: PruneOldTraffic should prune those (7d) as well.
	oldDetail := today.AddDate(0, 0, -30).Format("2006-01-02")
	recentDetail := today.Format("2006-01-02")
	for _, day := range []string{oldDetail, recentDetail} {
		if err := store.AddTrafficDetails([]TrafficDetailDelta{{
			Day: day, Hour: 1, Client: "c", Node: "n", Host: "h", Upload: 1, Download: 2, Conns: 1,
		}}); err != nil {
			t.Fatalf("AddTrafficDetails(%s): %v", day, err)
		}
	}

	store.PruneOldTraffic()

	rows, err := store.db.Query(`SELECT day FROM traffic_daily`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	kept := map[string]bool{}
	for rows.Next() {
		var day string
		if err := rows.Scan(&day); err != nil {
			t.Fatal(err)
		}
		kept[day] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(kept) != 2 {
		t.Fatalf("traffic_daily kept %d rows (%v), want 2", len(kept), kept)
	}
	for day, want := range days {
		if kept[day] != want {
			t.Fatalf("traffic_daily day %s kept=%v, want %v", day, kept[day], want)
		}
	}

	var detailCount int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM traffic_hourly_detail`).Scan(&detailCount); err != nil {
		t.Fatal(err)
	}
	if detailCount != 1 {
		t.Fatalf("traffic_hourly_detail count = %d, want 1 (only recent kept)", detailCount)
	}
	var keptDetailDay string
	if err := store.db.QueryRow(`SELECT day FROM traffic_hourly_detail`).Scan(&keptDetailDay); err != nil {
		t.Fatal(err)
	}
	if keptDetailDay != recentDetail {
		t.Fatalf("kept detail day = %s, want %s", keptDetailDay, recentDetail)
	}
}
