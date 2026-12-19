package collector

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jbox/internal/engine"
	"jbox/internal/storage"
)

// UnlockResult represents a single platform's unlock test result.
type UnlockResult struct {
	Platform  string `json:"platform"`
	Status    string `json:"status"`
	Region    string `json:"region,omitempty"`
	Detail    string `json:"detail,omitempty"`
	CheckedAt string `json:"checkedAt"`
}

// Unlock status constants.
const (
	UnlockStatusUnlocked   = "unlocked"
	UnlockStatusRestricted = "restricted"
	UnlockStatusBlocked    = "blocked"
	UnlockStatusFailed     = "failed"
	UnlockStatusUntested   = "untested"
)

// unlockLedgerFile is the JSON format persisted in KV storage.
type unlockLedgerFile struct {
	Records map[string]NodeUnlockRecord `json:"records"`
	NodeUnlockRecord
}

// NodeUnlockRecord holds all platform results for one node.
type NodeUnlockRecord struct {
	NodeID    string         `json:"nodeId"`
	NodeTag   string         `json:"nodeTag"`
	Results   []UnlockResult `json:"results"`
	UpdatedAt string         `json:"updatedAt"`
}

type bandwidthSample struct {
	Mbps   float64 `json:"mbps"`
	Failed bool    `json:"failed"`
	At     int64   `json:"at"`
}

type bandwidthEntry struct {
	Mbps    float64           `json:"mbps"`
	Failed  bool              `json:"failed"`
	Pending bool              `json:"pending"`
	At      int64             `json:"at"`
	History []bandwidthSample `json:"history"`
}

// Service provides system, traffic, backup, update, and client-app endpoints.
type Service struct {
	rootDir          string
	store            *storage.Store
	bwMu             sync.Mutex
	bwMeasurements   map[string]*bandwidthEntry
	upd              updateState
	OnBackupImported func()
	ProfileProvider  func() engine.Profile
	clientMu         sync.Mutex
	cpuSnap          atomic.Pointer[cpuSnapshot]

	// rollbackBinDir overrides rootDir/bin for rollback tests.
	rollbackBinDir string
	// restartPanel triggers a graceful panel restart; nil-safe and overridable
	// so rollback tests never touch systemd.
	restartPanel func()

	// terminalsMu guards the short-lived active terminal count cache.
	terminalsMu    sync.Mutex
	terminalsAt    time.Time
	terminalsCount int
}

// cpuSnapshot caches the latest background CPU sample so request handlers
// never block on a sleep-based sampling window.
type cpuSnapshot struct {
	total float64
	cores []map[string]any
}

// NewService creates a collector Service.
func NewService(rootDir string, store *storage.Store) *Service {
	s := &Service{
		rootDir:        rootDir,
		store:          store,
		bwMeasurements: make(map[string]*bandwidthEntry),
		restartPanel:   defaultPanelRestart,
	}
	return s
}

// defaultPanelRestart asks systemd to restart the panel after a short delay so
// the HTTP response of the triggering request can flush first.
func defaultPanelRestart() {
	if runtime.GOOS != "linux" {
		return
	}
	time.Sleep(800 * time.Millisecond)
	_ = exec.Command("systemctl", "restart", "jbox-panel").Run()
}

// HandleSystemResources serves GET /api/jbox/system/resources.
func (s *Service) HandleSystemResources(w http.ResponseWriter, r *http.Request) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	memTotal, memAvail, memUsed, obMem := readLinuxMemory(int64(ms.Alloc))
	cpuTotal, cores := s.currentCPUUsage(runtime.NumCPU())

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"cpus":            runtime.NumCPU(),
		"panelMemMB":      float64(ms.Alloc) / (1024 * 1024),
		"goroutines":      runtime.NumGoroutine(),
		"timestamp":       time.Now().UTC().Format(time.RFC3339),
		"at":              time.Now().UnixMilli(),
		"activeTerminals": s.activeTerminals(),
		"cpu": map[string]any{
			"usage": cpuTotal,
			"cores": cores,
		},
		"memory": map[string]any{
			"total":     memTotal,
			"available": memAvail,
			"used":      memUsed,
			"jbox":      obMem,
		},
	})
}

func readLinuxMemory(fallbackPanel int64) (total, available, used, jbox int64) {
	if runtime.GOOS != "linux" {
		return 8 << 30, 4 << 30, 4 << 30, fallbackPanel
	}
	b, err := os.ReadFile("/proc/meminfo")
	if err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			kb, _ := strconv.ParseInt(fields[1], 10, 64)
			switch fields[0] {
			case "MemTotal:":
				total = kb * 1024
			case "MemAvailable:":
				available = kb * 1024
			}
		}
	}
	if total > 0 && available <= total {
		used = total - available
	}
	// Sum RSS of jbox-panel, sing-box, mihomo in bytes. Read /proc/<pid>/status
	// directly — BusyBox on OpenWrt does not support `ps -o rss= -C ...`.
	jbox = sumProcRSS("jbox-panel", "sing-box", "mihomo")
	if jbox == 0 {
		jbox = fallbackPanel
	}
	return total, available, used, jbox
}

// sumProcRSS walks /proc and sums VmRSS of every process whose Name matches.
func sumProcRSS(names ...string) int64 {
	want := make(map[string]struct{}, len(names))
	for _, n := range names {
		want[n] = struct{}{}
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	var sum int64
	for _, e := range entries {
		if !isNumericName(e.Name()) {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "status"))
		if err != nil {
			continue
		}
		var (
			name   string
			rssKB  int64
			hasRSS bool
		)
		for _, line := range strings.Split(string(b), "\n") {
			switch {
			case strings.HasPrefix(line, "Name:"):
				name = strings.TrimSpace(strings.TrimPrefix(line, "Name:"))
			case strings.HasPrefix(line, "VmRSS:"):
				fields := strings.Fields(strings.TrimPrefix(line, "VmRSS:"))
				if len(fields) >= 1 {
					rssKB, _ = strconv.ParseInt(fields[0], 10, 64)
					hasRSS = true
				}
			}
		}
		if hasRSS {
			if _, ok := want[name]; ok {
				sum += rssKB * 1024
			}
		}
	}
	return sum
}

func isNumericName(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// StartCPUSampler samples /proc/stat every 2s in the background and caches the
// latest CPU usage so HandleSystemResources can answer without a 120ms sleep.
// On non-Linux hosts it is a no-op (static usage is reported instead).
func (s *Service) StartCPUSampler(ctx context.Context) {
	if runtime.GOOS != "linux" {
		return
	}
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		var prev map[string]cpuSample
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			cur := sampleProcStat()
			if prev != nil {
				numCPU := runtime.NumCPU()
				total := 0.0
				if t1, ok := prev["cpu"]; ok {
					if t2, ok2 := cur["cpu"]; ok2 {
						total = cpuDeltaPct(t1, t2)
					}
				}
				cores := make([]map[string]any, 0, numCPU)
				for i := 0; i < numCPU; i++ {
					k := "cpu" + strconv.Itoa(i)
					u := total
					if c1, ok1 := prev[k]; ok1 {
						if c2, ok2 := cur[k]; ok2 {
							u = cpuDeltaPct(c1, c2)
						}
					}
					cores = append(cores, map[string]any{"id": "CPU" + strconv.Itoa(i), "usage": u})
				}
				s.cpuSnap.Store(&cpuSnapshot{total: total, cores: cores})
			}
			prev = cur
		}
	}()
}

// currentCPUUsage returns the cached background sample when available and
// falls back to a zero-usage placeholder until the first 2s tick completes.
func (s *Service) currentCPUUsage(numCPU int) (float64, []map[string]any) {
	if runtime.GOOS != "linux" {
		cores := make([]map[string]any, 0, numCPU)
		for i := 0; i < numCPU; i++ {
			cores = append(cores, map[string]any{"id": "CPU" + strconv.Itoa(i), "usage": 1.0})
		}
		return 1.0, cores
	}
	if snap := s.cpuSnap.Load(); snap != nil {
		return snap.total, snap.cores
	}
	cores := make([]map[string]any, 0, numCPU)
	for i := 0; i < numCPU; i++ {
		cores = append(cores, map[string]any{"id": "CPU" + strconv.Itoa(i), "usage": 0.0})
	}
	return 0.0, cores
}

type cpuSample struct{ total, idle uint64 }

func sampleProcStat() map[string]cpuSample {
	res := make(map[string]cpuSample)
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return res
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "cpu") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		var sum, idle uint64
		for i, f := range fields[1:] {
			v, _ := strconv.ParseUint(f, 10, 64)
			sum += v
			if i == 3 || i == 4 { // idle + iowait
				idle += v
			}
		}
		res[fields[0]] = cpuSample{total: sum, idle: idle}
	}
	return res
}

func cpuDeltaPct(a, b cpuSample) float64 {
	dt := float64(b.total - a.total)
	if dt <= 0 {
		return 0
	}
	di := float64(b.idle - a.idle)
	pct := (1.0 - di/dt) * 100.0
	if pct < 0 {
		return 0
	}
	return float64(int(pct*10)) / 10.0
}

// HandleTimezone serves GET/PUT /api/jbox/system/timezone.
func (s *Service) HandleTimezone(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut || r.Method == http.MethodPost {
		var req struct {
			Zone     string `json:"zone"`
			Timezone string `json:"timezone"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		tz := strings.TrimSpace(req.Zone)
		if tz == "" {
			tz = strings.TrimSpace(req.Timezone)
		}
		if tz == "" {
			tz = "Asia/Shanghai"
		}
		loc, lerr := time.LoadLocation(tz)
		if lerr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "invalid timezone: " + tz,
				"zone":  tz,
				"ok":    false,
			})
			return
		}
		_ = s.store.SetKV("__internal_timezone", tz)
		// Keep the running process consistent with the stored zone so all
		// subsequently formatted timestamps use the new timezone.
		_ = os.Setenv("TZ", tz)
		time.Local = loc
		writeJSON(w, http.StatusOK, buildTimezonePayload(tz))
		return
	}
	tz, ok, _ := s.store.GetKV("__internal_timezone")
	if !ok || tz == "" {
		tz = "Asia/Shanghai"
	}
	writeJSON(w, http.StatusOK, buildTimezonePayload(tz))
}

func buildTimezonePayload(zone string) map[string]any {
	offset := "+08:00"
	if loc, err := time.LoadLocation(zone); err == nil {
		_, sec := time.Now().In(loc).Zone()
		sign := "+"
		if sec < 0 {
			sign = "-"
			sec = -sec
		}
		h := sec / 3600
		m := (sec % 3600) / 60
		offset = sign + pad2(h) + ":" + pad2(m)
	}
	zones := []string{
		"Asia/Shanghai",
		"Asia/Hong_Kong",
		"Asia/Taipei",
		"Asia/Tokyo",
		"Asia/Seoul",
		"Asia/Singapore",
		"UTC",
		"Europe/London",
		"Europe/Berlin",
		"America/New_York",
		"America/Los_Angeles",
	}
	countries := map[string]string{
		"Asia/Shanghai":       "CN",
		"Asia/Hong_Kong":      "HK",
		"Asia/Taipei":         "TW",
		"Asia/Tokyo":          "JP",
		"Asia/Seoul":          "KR",
		"Asia/Singapore":      "SG",
		"Europe/London":       "GB",
		"Europe/Berlin":       "DE",
		"America/New_York":    "US",
		"America/Los_Angeles": "US",
	}
	return map[string]any{
		"zone":      zone,
		"local":     zone,
		"platform":  "systemd",
		"timezone":  zone,
		"offset":    offset,
		"zones":     zones,
		"countries": countries,
	}
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// HandleDiagnostics lives in diagnostics.go (scrubbed diagnostics bundle).

// HandleOverviewLinks serves GET /api/jbox/overview-links and /api/jbox/display-links.
func (s *Service) HandleOverviewLinks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"left":    []any{},
		"right":   []any{},
		"links":   []any{},
		"version": 1,
	})
}

// HandleTutorialVideos serves GET/POST /api/jbox/tutorial-videos.
func (s *Service) HandleTutorialVideos(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"videos": []any{}, "items": []any{}})
}

// HandleUpdateStatus serves GET /api/jbox/update/status.
func (s *Service) HandleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	ver := s.currentVersion()
	geoDate := "2026-11-30T03:39:14Z"
	sbVer := "1.14.4-jbox-66"
	mhVer := "v1.19.34-jbox.27"
	if b, err := os.ReadFile(filepath.Join(s.rootDir, "meta.json")); err == nil {
		var meta map[string]any
		if json.Unmarshal(b, &meta) == nil {
			if v, ok := meta["geoDate"].(string); ok && v != "" {
				geoDate = v
			}
			if v, ok := meta["singboxVersion"].(string); ok && v != "" {
				sbVer = v
			}
			if v, ok := meta["mihomoVersion"].(string); ok && v != "" {
				mhVer = v
			}
		}
	}
	updRunning, updStage, updMsg, updLogs := s.getUpdateStatusSnapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"version":        ver,
		"builtAt":        geoDate,
		"channel":        map[string]any{"mode": "direct", "prefix": ""},
		"geoDate":        geoDate,
		"geoVersion":     "12f5451acf88c4b7e49ec0cca0b20f9cde36bfa7",
		"logTail":        updLogs,
		"singboxVersion": sbVer,
		"mihomoVersion":  mhVer,
		"geoCounts": map[string]int{
			"geosite": 2026,
			"geoip":   260,
		},
		"status": map[string]any{
			"running": updRunning,
			"stage":   updStage,
			"message": updMsg,
		},
	})
}

// HandleTraffic serves /api/jbox/traffic/{day,month,drill,usage}.
func (s *Service) HandleTraffic(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	today := now.Format("2006-01-02")
	q := r.URL.Query()
	excludeDirect := q.Get("direct") == "0"

	type aggItem struct {
		Key   string `json:"key"`
		Up    int64  `json:"up"`
		Down  int64  `json:"down"`
		Conns int64  `json:"conns"`
	}
	type connEntry struct {
		hour     int
		client   string
		node     string
		host     string
		isDirect bool
		up       int64
		down     int64
		conns    int64
	}

	// foldAggMap collapses a host aggregation map to the top keepN hosts by
	// traffic plus a single "__other__" bucket, keeping totals intact. It
	// returns the folded upload/download bytes (0/0 when nothing was folded).
	foldAggMap := func(m map[string]*aggItem, keepN int) (int64, int64) {
		if keepN <= 0 || len(m) <= keepN {
			return 0, 0
		}
		totals := make(map[string]int64, len(m))
		for k, v := range m {
			totals[k] = v.Up + v.Down
		}
		keep := topHostsByTraffic(totals, keepN)
		other := &aggItem{Key: collapseOtherHostKey}
		for k, v := range m {
			if keep[k] {
				continue
			}
			other.Up += v.Up
			other.Down += v.Down
			other.Conns += v.Conns
			delete(m, k)
		}
		if other.Up == 0 && other.Down == 0 && other.Conns == 0 {
			return 0, 0
		}
		m[collapseOtherHostKey] = other
		return other.Up, other.Down
	}

	// Resolve the live kernel Clash API endpoint from the current profile
	// instead of hard-coding 127.0.0.1:9090, and always send the secret.
	ctrlAddr, ctrlSec := "127.0.0.1:9090", ""
	if s.ProfileProvider != nil {
		p := s.ProfileProvider()
		if a := strings.TrimSpace(p.ControllerAddr); a != "" {
			ctrlAddr = a
		}
		ctrlSec = p.ControllerSec
	}
	ctrlURL := ctrlAddr
	if !strings.Contains(ctrlURL, "://") {
		ctrlURL = "http://" + ctrlURL
	}
	ctrlURL = strings.TrimSuffix(ctrlURL, "/") + "/connections"

	// Helper to snapshot live Clash /connections as a fallback when no SQLite detail rows exist yet.
	fetchLive := func() ([]connEntry, int64, int64, int64) {
		var out []connEntry
		var lUp, lDown, lConns int64
		req, err := http.NewRequest(http.MethodGet, ctrlURL, nil)
		if err != nil {
			return out, 0, 0, 0
		}
		if ctrlSec != "" {
			req.Header.Set("Authorization", "Bearer "+ctrlSec)
		}
		resp, err := (&http.Client{Timeout: 1500 * time.Millisecond}).Do(req)
		if err != nil {
			return out, 0, 0, 0
		}
		defer resp.Body.Close()
		var connData struct {
			UploadTotal   int64 `json:"uploadTotal"`
			DownloadTotal int64 `json:"downloadTotal"`
			Connections   []struct {
				Upload   int64    `json:"upload"`
				Download int64    `json:"download"`
				Chains   []string `json:"chains"`
				Metadata struct {
					SourceIP string `json:"sourceIP"`
					Host     string `json:"host"`
					DestIP   string `json:"destinationIP"`
				} `json:"metadata"`
			} `json:"connections"`
		}
		if json.NewDecoder(resp.Body).Decode(&connData) != nil {
			return out, 0, 0, 0
		}
		lUp = connData.UploadTotal
		lDown = connData.DownloadTotal
		lConns = int64(len(connData.Connections))
		curH := now.Hour()
		out = make([]connEntry, 0, len(connData.Connections))
		for _, c := range connData.Connections {
			nodeKey, isDir := normalizeTrafficNode(c.Chains)
			if excludeDirect && isDir {
				continue
			}
			hostKey := strings.TrimSpace(c.Metadata.Host)
			if hostKey == "" {
				hostKey = strings.TrimSpace(c.Metadata.DestIP)
			}
			out = append(out, connEntry{
				hour:     curH,
				client:   strings.TrimSpace(c.Metadata.SourceIP),
				node:     nodeKey,
				host:     hostKey,
				isDirect: isDir,
				up:       c.Upload,
				down:     c.Download,
				conns:    1,
			})
		}
		return out, lUp, lDown, lConns
	}

	loadDayEntries := func(day string) ([]connEntry, bool) {
		rows, err := s.store.ListTrafficDetailsByDay(day, excludeDirect)
		if err == nil && len(rows) > 0 {
			out := make([]connEntry, 0, len(rows))
			for _, r := range rows {
				out = append(out, connEntry{
					hour:     r.Hour,
					client:   r.Client,
					node:     r.Node,
					host:     r.Host,
					isDirect: r.IsDirect,
					up:       r.Upload,
					down:     r.Download,
					conns:    r.Conns,
				})
			}
			return out, true
		}
		if day == today {
			live, _, _, _ := fetchLive()
			return live, false
		}
		return nil, false
	}

	sortAgg := func(m map[string]*aggItem, limit int) ([]aggItem, int) {
		rows := make([]aggItem, 0, len(m))
		for _, v := range m {
			rows = append(rows, *v)
		}
		sort.Slice(rows, func(i, j int) bool {
			ti := rows[i].Up + rows[i].Down
			tj := rows[j].Up + rows[j].Down
			if ti != tj {
				return ti > tj
			}
			return rows[i].Key < rows[j].Key
		})
		totalCount := len(rows)
		if limit > 0 && len(rows) > limit {
			rows = rows[:limit]
		}
		return rows, totalCount
	}

	if strings.HasSuffix(r.URL.Path, "/usage") {
		writeJSON(w, http.StatusOK, s.trafficUsageStats())
		return
	}

	if strings.HasSuffix(r.URL.Path, "/drill") {
		day := q.Get("day")
		if day == "" {
			day = q.Get("date")
		}
		if day == "" {
			day = today
		}
		kind := q.Get("kind")
		key := q.Get("key")
		by := q.Get("by")
		limit := 200
		if lStr := q.Get("limit"); lStr != "" {
			if n, err := strconv.Atoi(lStr); err == nil && n > 0 {
				limit = n
			}
		}
		var hourVal any
		filterHour := -1
		if hStr := q.Get("hour"); hStr != "" {
			if hNum, err := strconv.Atoi(hStr); err == nil && hNum >= 0 && hNum <= 23 {
				hourVal = hNum
				filterHour = hNum
			}
		}
		entries, _ := loadDayEntries(day)
		dimVal := func(e connEntry, dim string) string {
			switch dim {
			case "client":
				return e.client
			case "node":
				return e.node
			case "host":
				return e.host
			default:
				return ""
			}
		}
		drillMap := map[string]*aggItem{}
		var sumUp, sumDown int64
		for _, e := range entries {
			if filterHour >= 0 && e.hour != filterHour {
				continue
			}
			if dimVal(e, kind) != key {
				continue
			}
			target := dimVal(e, by)
			if target == "" {
				continue
			}
			it, ok := drillMap[target]
			if !ok {
				it = &aggItem{Key: target}
				drillMap[target] = it
			}
			it.Up += e.up
			it.Down += e.down
			it.Conns += e.conns
			sumUp += e.up
			sumDown += e.down
		}
		drillCount := len(drillMap)
		if by == "host" {
			foldAggMap(drillMap, usageCollapseMaxHosts)
		}
		rows, _ := sortAgg(drillMap, limit)
		totalCount := drillCount
		if by != "host" {
			totalCount = len(drillMap)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"by":     by,
			"count":  totalCount,
			"day":    day,
			"hour":   hourVal,
			"key":    key,
			"kind":   kind,
			"direct": map[string]any{"excluded": excludeDirect, "tag": "直连"},
			"rows":   rows,
			"sum":    map[string]int64{"up": sumUp, "down": sumDown},
		})
		return
	}

	if strings.HasSuffix(r.URL.Path, "/month") {
		month := q.Get("month")
		if month == "" {
			month = now.Format("2006-01")
		}
		dbDays, _ := s.store.ListTrafficMonth(month)
		dbMap := map[string]storage.TrafficDay{}
		for _, d := range dbDays {
			dbMap[d.Day] = d
		}
		detailMap, _ := s.store.ListTrafficMonthDetails(month, excludeDirect)

		var liveUp, liveDown, liveConns int64
		if _, hasTodayDetail := detailMap[today]; !hasTodayDetail && strings.HasPrefix(today, month+"-") {
			liveEntries, lUp, lDown, lConns := fetchLive()
			if excludeDirect {
				for _, e := range liveEntries {
					liveUp += e.up
					liveDown += e.down
					liveConns += e.conns
				}
			} else {
				liveUp, liveDown, liveConns = lUp, lDown, lConns
			}
		}

		daysOut := make([]map[string]any, 0, 31)
		var sumUp, sumDown, sumConns int64
		var activeDays int
		for d := 1; d <= 31; d++ {
			dayStr := month + "-" + pad2(d)
			var u, dn, c int64
			if det, ok := detailMap[dayStr]; ok {
				u, dn, c = det.Upload, det.Download, det.Conns
			} else if rec, ok := dbMap[dayStr]; ok {
				u, dn, c = rec.Upload, rec.Download, rec.Conns
			}
			if dayStr == today && (liveUp > 0 || liveDown > 0 || liveConns > 0) {
				if liveUp > u {
					u = liveUp
				}
				if liveDown > dn {
					dn = liveDown
				}
				if liveConns > c {
					c = liveConns
				}
			}
			if u > 0 || dn > 0 || c > 0 {
				activeDays++
				sumUp += u
				sumDown += dn
				sumConns += c
			}
			daysOut = append(daysOut, map[string]any{
				"day":   dayStr,
				"up":    u,
				"down":  dn,
				"conns": c,
			})
		}
		if activeDays == 0 {
			activeDays = 1
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"month":   month,
			"today":   today,
			"avgDays": activeDays,
			"avg":     map[string]int64{"up": sumUp / int64(activeDays), "down": sumDown / int64(activeDays)},
			"total":   map[string]int64{"up": sumUp, "down": sumDown, "conns": sumConns},
			"direct":  map[string]any{"excluded": excludeDirect, "tag": "直连"},
			"days":    daysOut,
		})
		return
	}

	day := q.Get("date")
	if day == "" {
		day = q.Get("day")
	}
	if day == "" {
		day = today
	}
	limit := 500
	if lStr := q.Get("limit"); lStr != "" {
		if n, err := strconv.Atoi(lStr); err == nil && n > 0 {
			limit = n
		}
	}
	filterHour := -1
	if hStr := q.Get("hour"); hStr != "" {
		if hNum, err := strconv.Atoi(hStr); err == nil && hNum >= 0 && hNum <= 23 {
			filterHour = hNum
		}
	}

	entries, _ := loadDayEntries(day)
	hourUp := make([]int64, 24)
	hourDown := make([]int64, 24)
	hourConns := make([]int64, 24)
	clientMap := map[string]*aggItem{}
	nodeMap := map[string]*aggItem{}
	hostMap := map[string]*aggItem{}
	var totalUp, totalDown, totalConns int64

	for _, e := range entries {
		if e.hour >= 0 && e.hour < 24 {
			hourUp[e.hour] += e.up
			hourDown[e.hour] += e.down
			hourConns[e.hour] += e.conns
		}
		if filterHour >= 0 && e.hour != filterHour {
			continue
		}
		totalUp += e.up
		totalDown += e.down
		totalConns += e.conns

		if e.client != "" {
			it, ok := clientMap[e.client]
			if !ok {
				it = &aggItem{Key: e.client}
				clientMap[e.client] = it
			}
			it.Up += e.up
			it.Down += e.down
			it.Conns += e.conns
		}
		if e.node != "" {
			nit, ok := nodeMap[e.node]
			if !ok {
				nit = &aggItem{Key: e.node}
				nodeMap[e.node] = nit
			}
			nit.Up += e.up
			nit.Down += e.down
			nit.Conns += e.conns
		}
		if e.host != "" {
			hit, ok := hostMap[e.host]
			if !ok {
				hit = &aggItem{Key: e.host}
				hostMap[e.host] = hit
			}
			hit.Up += e.up
			hit.Down += e.down
			hit.Conns += e.conns
		}
	}

	hours := make([]map[string]any, 24)
	curH := now.Hour()
	for h := 0; h < 24; h++ {
		hours[h] = map[string]any{"hour": h, "up": hourUp[h], "down": hourDown[h], "conns": hourConns[h]}
	}
	clients, clientsCount := sortAgg(clientMap, limit)
	nodes, _ := sortAgg(nodeMap, limit)
	hostsCount := len(hostMap)
	otherUp, otherDown := foldAggMap(hostMap, usageCollapseMaxHosts)
	hosts, _ := sortAgg(hostMap, limit)

	writeJSON(w, http.StatusOK, map[string]any{
		"day":                day,
		"today":              today,
		"nowHour":            curH,
		"hourDetailKeepDays": 7,
		"hours":              hours,
		"clients":            clients,
		"clientsCount":       clientsCount,
		"nodes":              nodes,
		"hosts":              hosts,
		"hostsCount":         hostsCount,
		"direct":             map[string]any{"excluded": excludeDirect, "tag": "直连"},
		"other":              map[string]int64{"up": otherUp, "down": otherDown},
		"total":              map[string]int64{"up": totalUp, "down": totalDown, "conns": totalConns},
	})
}

// HandleBandwidth serves /api/jbox/bandwidth and /api/jbox/bandwidth/{nodes,subscriptions}/{id}.
func (s *Service) HandleBandwidth(w http.ResponseWriter, r *http.Request) {
	if s.bwMeasurements == nil {
		s.bwMeasurements = make(map[string]*bandwidthEntry)
	}

	if r.Method == http.MethodPost {
		path := strings.TrimPrefix(r.URL.Path, "/api/jbox/bandwidth")
		var targets []string
		nodes, _ := s.store.ListNodes(true)
		if strings.HasPrefix(path, "/nodes/") {
			tag := strings.TrimPrefix(path, "/nodes/")
			if tag != "" {
				targets = append(targets, tag)
			}
		} else if strings.HasPrefix(path, "/subscriptions/") {
			subID := strings.TrimPrefix(path, "/subscriptions/")
			for _, n := range nodes {
				if n.SubID == subID {
					targets = append(targets, n.Tag)
				}
			}
		}

		now := time.Now().UnixMilli()
		// Real throughput measurement through the local proxy mixed port,
		// bounded by a small worker pool and a per-attempt timeout.
		sem := make(chan struct{}, bandwidthMeasureConcurrency)
		var wg sync.WaitGroup
		for _, tag := range targets {
			wg.Add(1)
			go func(tag string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				mbps, failed := s.measureThroughProxy(r.Context())
				s.bwMu.Lock()
				entry, ok := s.bwMeasurements[tag]
				if !ok {
					entry = &bandwidthEntry{}
					s.bwMeasurements[tag] = entry
				}
				entry.Mbps = mbps
				entry.Failed = failed
				entry.Pending = false
				entry.At = now
				entry.History = append(entry.History, bandwidthSample{Mbps: mbps, Failed: failed, At: now})
				if len(entry.History) > 20 {
					entry.History = entry.History[len(entry.History)-20:]
				}
				s.bwMu.Unlock()
			}(tag)
		}
		wg.Wait()

		writeJSON(w, http.StatusOK, map[string]any{
			"queued":                len(targets),
			"joined":                0,
			"requestedAt":           now,
			"pendingBySubscription": map[string]any{},
		})
		return
	}

	// GET: report only genuinely measured entries. No fabricated estimates.
	s.bwMu.Lock()
	snapshot := make(map[string]*bandwidthEntry, len(s.bwMeasurements))
	for k, v := range s.bwMeasurements {
		histCopy := make([]bandwidthSample, len(v.History))
		copy(histCopy, v.History)
		snapshot[k] = &bandwidthEntry{
			Mbps:    v.Mbps,
			Failed:  v.Failed,
			Pending: v.Pending,
			At:      v.At,
			History: histCopy,
		}
	}
	s.bwMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"measurements":          snapshot,
		"running":               false,
		"pendingBySubscription": map[string]any{},
	})
}

// bandwidthMeasureConcurrency caps concurrent real throughput measurements.
const bandwidthMeasureConcurrency = 2

const (
	bandwidthMeasureTimeout    = 15 * time.Second
	bandwidthMeasureMaxPayload = 16 << 20
)

// speedTestURL is the payload downloaded through the local proxy mixed port to
// measure real throughput. Override with JBOX_SPEEDTEST_URL (tests).
func speedTestURL() string {
	if u := os.Getenv("JBOX_SPEEDTEST_URL"); u != "" {
		return u
	}
	return "https://speed.cloudflare.com/__down?bytes=8000000"
}

// measureThroughProxy downloads a small payload through the local proxy mixed
// port and computes real Mbps from bytes transferred / elapsed time. It returns
// (0, true) when the measurement fails (proxy unreachable, timeout, ...).
func (s *Service) measureThroughProxy(ctx context.Context) (float64, bool) {
	mixedPort := 0
	if s.ProfileProvider != nil {
		mixedPort = s.ProfileProvider().MixedPort
	}
	if mixedPort <= 0 {
		return 0, true
	}
	proxyURL, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", mixedPort))
	if err != nil {
		return 0, true
	}
	ctx, cancel := context.WithTimeout(ctx, bandwidthMeasureTimeout)
	defer cancel()
	transport := &http.Transport{
		Proxy:                 http.ProxyURL(proxyURL),
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		ResponseHeaderTimeout: 8 * time.Second,
	}
	client := &http.Client{Transport: transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, speedTestURL(), nil)
	if err != nil {
		return 0, true
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, true
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, true
	}
	start := time.Now()
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, bandwidthMeasureMaxPayload))
	elapsed := time.Since(start).Seconds()
	if err != nil && n == 0 {
		return 0, true
	}
	if elapsed <= 0 || n < 64*1024 {
		// Too little data to produce a meaningful figure — report failure
		// instead of an inflated number.
		return 0, true
	}
	mbps := float64(n) * 8 / 1e6 / elapsed
	return float64(int(mbps*10)) / 10, false
}

// HandleBackupExport serves GET /api/jbox/backup.
func (s *Service) HandleBackupExport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	incSubs := q.Get("subscriptions") != "0"
	incChain := q.Get("chainProxies") != "0"
	incClientRoutes := q.Get("clientRoutes") != "0"
	incServers := q.Get("servers") != "0"

	allKV, _ := s.store.GetAllKV()
	profileObj := map[string]any{}
	if rawProf, ok, err := s.store.GetKV("__internal_profile_json"); err == nil && ok && rawProf != "" {
		_ = json.Unmarshal([]byte(rawProf), &profileObj)
	}
	if !incChain {
		delete(profileObj, "chainProxies")
	}
	if !incClientRoutes {
		delete(profileObj, "clientRoutes")
	}
	if !incServers {
		delete(profileObj, "servers")
	}

	safeKV := make(map[string]string, len(allKV)+6)
	for k, v := range allKV {
		if k == "__internal_profile_json" || strings.HasPrefix(k, "auth_") || strings.HasPrefix(k, "__internal_auth") {
			continue
		}
		safeKV[k] = v
	}
	for _, ik := range []string{
		"__internal_mosdns_config",
		"__internal_dns_filter_config",
		"__internal_target_routing",
		"__internal_sub_shares",
		"__internal_timezone",
	} {
		if v, ok, err := s.store.GetKV(ik); err == nil && ok && v != "" {
			safeKV[ik] = v
		}
	}

	groups, _ := s.store.ListGroups()
	rawGroups := make([]any, 0, len(groups))
	for _, g := range groups {
		if g.Raw != nil {
			rawGroups = append(rawGroups, g.Raw)
		} else {
			rawGroups = append(rawGroups, g)
		}
	}

	var subs []storage.Subscription
	var nodes []storage.Node
	if incSubs {
		subs, _ = s.store.ListSubscriptions()
		nodes, _ = s.store.ListNodes(false)
	}
	if subs == nil {
		subs = []storage.Subscription{}
	}
	if nodes == nil {
		nodes = []storage.Node{}
	}

	filters, _ := s.store.ListContentFilters()
	if filters == nil {
		filters = []storage.ContentFilter{}
	}
	rulesets, _ := s.store.ListRulesets()
	if rulesets == nil {
		rulesets = []storage.Ruleset{}
	}

	liveSel := s.collectLiveSelections()
	if len(liveSel) > 0 {
		if b, err := json.Marshal(liveSel); err == nil {
			safeKV["__internal_proxy_selections"] = string(b)
		}
		if routing, ok := profileObj["routing"].(map[string]any); ok {
			if pols, ok := routing["policies"].([]any); ok {
				for _, item := range pols {
					if pm, ok := item.(map[string]any); ok {
						if name, _ := pm["name"].(string); name != "" {
							if chosen := strings.TrimSpace(liveSel[name]); chosen != "" {
								pm["outbound"] = chosen
							}
						}
					}
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"format":        "jbox-backup",
		"version":       1,
		"exportedAt":    time.Now().UTC().Format(time.RFC3339),
		"profile":       profileObj,
		"storage":       safeKV,
		"selections":    liveSel,
		"subscriptions": subs,
		"nodes":         nodes,
		"groups":        rawGroups,
		"contentFilter": filters,
		"rulesets":      rulesets,
	})
}

// collectLiveSelections merges persisted __internal_proxy_selections with the
// currently running kernel's Clash API /proxies selector "now" values.
func (s *Service) collectLiveSelections() map[string]string {
	out := map[string]string{}
	if raw, ok, err := s.store.GetKV("__internal_proxy_selections"); err == nil && ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	profile := engine.DefaultProfile()
	if s.ProfileProvider != nil {
		profile = s.ProfileProvider()
	}
	addr := strings.TrimSpace(profile.ControllerAddr)
	if addr == "" {
		addr = "127.0.0.1:9090"
	}
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/proxies", nil)
	if err == nil {
		if profile.ControllerSec != "" {
			req.Header.Set("Authorization", "Bearer "+profile.ControllerSec)
		}
		if resp, err := client.Do(req); err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var body struct {
					Proxies map[string]struct {
						Type string `json:"type"`
						Now  string `json:"now"`
					} `json:"proxies"`
				}
				if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body) == nil {
					for name, info := range body.Proxies {
						if strings.HasPrefix(name, "__") || strings.EqualFold(name, "GLOBAL") {
							continue
						}
						if strings.EqualFold(info.Type, "Selector") && strings.TrimSpace(info.Now) != "" {
							out[name] = strings.TrimSpace(info.Now)
						}
					}
				}
			}
		}
	}
	return out
}

// HandleBackupImport serves POST /api/jbox/backup/import.
func (s *Service) HandleBackupImport(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Format        string                  `json:"format"`
		Profile       map[string]any          `json:"profile"`
		Storage       map[string]string       `json:"storage"`
		Selections    map[string]string       `json:"selections"`
		Subscriptions []storage.Subscription  `json:"subscriptions"`
		Nodes         []storage.Node          `json:"nodes"`
		Groups        []map[string]any        `json:"groups"`
		ContentFilter []storage.ContentFilter `json:"contentFilter"`
		Rulesets      []storage.Ruleset       `json:"rulesets"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	importedProfile := false
	if len(payload.Profile) > 0 {
		if b, err := json.Marshal(payload.Profile); err == nil {
			_ = s.store.SetKV("__internal_profile_json", string(b))
			importedProfile = true
		}
	}

	for k, v := range payload.Storage {
		if k == "" || k == "__internal_profile_json" || strings.HasPrefix(k, "auth_") || strings.HasPrefix(k, "__internal_auth") {
			continue
		}
		_ = s.store.SetKV(k, v)
	}
	if len(payload.Selections) > 0 {
		if b, err := json.Marshal(payload.Selections); err == nil {
			_ = s.store.SetKV("__internal_proxy_selections", string(b))
		}
	}

	subMode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("subscriptions")))
	if subMode == "" {
		subMode = "replace"
	}
	importedSubs := 0
	importedNodes := 0
	if subMode != "skip" && len(payload.Subscriptions) > 0 {
		if subMode == "replace" {
			if existing, err := s.store.ListSubscriptions(); err == nil {
				for _, old := range existing {
					_ = s.store.DeleteSubscription(old.ID)
				}
			}
		}
		for _, sub := range payload.Subscriptions {
			if sub.ID == "" {
				continue
			}
			if err := s.store.UpsertSubscription(sub); err == nil {
				importedSubs++
			}
		}
		if len(payload.Nodes) > 0 {
			bySub := map[string][]storage.Node{}
			for _, n := range payload.Nodes {
				bySub[n.SubID] = append(bySub[n.SubID], n)
			}
			for sid, list := range bySub {
				if err := s.store.ReplaceSubNodes(sid, list); err == nil {
					importedNodes += len(list)
				}
			}
		}
	}

	importedGroups := 0
	if len(payload.Groups) > 0 {
		if err := s.store.ReplaceRawGroups(payload.Groups); err == nil {
			importedGroups = len(payload.Groups)
		}
	}

	importedCF := 0
	for _, cf := range payload.ContentFilter {
		if err := s.store.UpsertContentFilter(cf); err == nil {
			importedCF++
		}
	}

	importedRS := 0
	for _, rs := range payload.Rulesets {
		if err := s.store.UpsertRuleset(rs); err == nil {
			importedRS++
		}
	}

	if s.OnBackupImported != nil {
		go s.OnBackupImported()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"imported": map[string]any{
			"profile":       importedProfile,
			"subscriptions": importedSubs,
			"nodes":         importedNodes,
			"groups":        importedGroups,
			"contentFilter": importedCF,
			"rulesets":      importedRS,
		},
	})
}

// HandleFactoryReset serves POST /api/jbox/factory-reset.
func (s *Service) HandleFactoryReset(w http.ResponseWriter, r *http.Request) {
	kv, _ := s.store.GetAllKV()
	for k := range kv {
		_ = s.store.DeleteKV(k)
	}
	_ = s.store.ReplaceGroups(nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// HandleRollback serves POST /api/jbox/rollback.
// It locates the newest valid bin/jbox-panel.bak* backup, keeps the currently
// installed binary as bin/jbox-panel.pre-rollback and atomically swaps the
// backup back into place, then triggers a graceful panel restart.
func (s *Service) HandleRollback(w http.ResponseWriter, r *http.Request) {
	binDir := strings.TrimSpace(s.rollbackBinDir)
	if binDir == "" {
		binDir = filepath.Join(s.rootDir, "bin")
	}
	backupPath, ok := findLatestPanelBackup(binDir)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"ok":    false,
			"error": "未找到可用的面板回滚备份 (bin/jbox-panel.bak*)，无法执行回滚",
		})
		return
	}

	data, err := os.ReadFile(backupPath)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	live := filepath.Join(binDir, "jbox-panel")
	if current, rerr := os.ReadFile(live); rerr == nil && len(current) > 0 {
		prev := filepath.Join(binDir, "jbox-panel.pre-rollback")
		if werr := atomicWriteFile(prev, current, 0o755); werr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": werr.Error()})
			return
		}
	}
	if werr := atomicWriteFile(live, data, 0o755); werr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": werr.Error()})
		return
	}

	if s.restartPanel != nil {
		go s.restartPanel()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"target":     filepath.Base(backupPath),
		"restarting": true,
	})
}

// findLatestPanelBackup returns the newest non-empty ELF backup named
// jbox-panel.bak* inside binDir, preferring the most recently modified file.
func findLatestPanelBackup(binDir string) (string, bool) {
	entries, err := os.ReadDir(binDir)
	if err != nil {
		return "", false
	}
	type candidate struct {
		path string
		mod  time.Time
	}
	var cands []candidate
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, "jbox-panel.bak") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		cands = append(cands, candidate{path: filepath.Join(binDir, name), mod: fi.ModTime()})
	}
	sort.Slice(cands, func(i, j int) bool {
		if !cands[i].mod.Equal(cands[j].mod) {
			return cands[i].mod.After(cands[j].mod)
		}
		return cands[i].path > cands[j].path
	})
	for _, c := range cands {
		if err := validateRollbackBinary(c.path); err == nil {
			return c.path, true
		}
	}
	return "", false
}

// validateRollbackBinary requires a non-empty file carrying the ELF magic
// (and a matching architecture on Linux hosts, via validateELFBinary).
func validateRollbackBinary(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.IsDir() || fi.Size() == 0 {
		return fmt.Errorf("%s: 备份为空", filepath.Base(path))
	}
	return validateELFBinary(path)
}

// atomicWriteFile writes data to a temp file in the destination directory and
// renames it over path so readers never observe a half-written binary.
func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".jbox-write-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// HandleBackgroundImage serves GET/POST/DELETE /api/background-image.
func (s *Service) HandleBackgroundImage(w http.ResponseWriter, r *http.Request) {
	imgPath := filepath.Join(s.rootDir, "data", "background-image.bin")
	switch r.Method {
	case http.MethodGet:
		if _, err := os.Stat(imgPath); err != nil {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, imgPath)
	case http.MethodPost, http.MethodPut:
		_ = os.MkdirAll(filepath.Dir(imgPath), 0o755)
		data, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := os.WriteFile(imgPath, data, 0o644); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case http.MethodDelete:
		_ = os.Remove(imgPath)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// PairedClient represents a device that has completed client sync pairing.
type PairedClient struct {
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Platform   string `json:"platform"`
	AppVersion string `json:"appVersion"`
	PairedAt   string `json:"pairedAt"`
	LastSyncAt string `json:"lastSyncAt"`
	LastIP     string `json:"lastIP"`
}

// ClientSyncBundle is the full configuration payload delivered to paired clients.
type ClientSyncBundle struct {
	SchemaVersion   int                          `json:"schemaVersion"`
	ExportedAt      string                       `json:"exportedAt"`
	RouterID        string                       `json:"routerId"`
	RouterName      string                       `json:"routerName"`
	Profile         engine.Profile               `json:"profile"`
	Selections      map[string]string            `json:"selections,omitempty"`
	Subscriptions   []storage.Subscription       `json:"subscriptions"`
	Nodes           []storage.Node               `json:"nodes"`
	Groups          []storage.Group              `json:"groups"`
	UnlockSnapshots map[string][]NodeUnlockBadge `json:"unlockSnapshots,omitempty"`
}

// NodeUnlockBadge represents a single node's unlock status badge
type NodeUnlockBadge struct {
	Platform  string `json:"platform"`
	Status    string `json:"status"`
	Region    string `json:"region,omitempty"`
	CheckedAt string `json:"checkedAt,omitempty"`
}

// generatePairingCode returns a 4-digit numeric pairing code.
func generatePairingCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "0000"
	}
	return fmt.Sprintf("%04d", n.Int64())
}

// ensureClientTokenAndCode guarantees __internal_client_token and
// __internal_client_pairing_code exist; when rotate is true both are renewed.
func (s *Service) ensureClientTokenAndCode(rotate bool) (string, string) {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	token, _, _ := s.store.GetKV("__internal_client_token")
	code, _, _ := s.store.GetKV("__internal_client_pairing_code")
	if rotate || token == "" || code == "" {
		buf := make([]byte, 12)
		_, _ = rand.Read(buf)
		token = hex.EncodeToString(buf)
		_ = s.store.SetKV("__internal_client_token", token)
		code = generatePairingCode()
		_ = s.store.SetKV("__internal_client_pairing_code", code)
	}
	return token, code
}

// ensureRouterID guarantees __internal_router_id exists and returns it.
func (s *Service) ensureRouterID() string {
	routerID, _, _ := s.store.GetKV("__internal_router_id")
	if routerID == "" {
		buf := make([]byte, 8)
		_, _ = rand.Read(buf)
		routerID = hex.EncodeToString(buf)
		_ = s.store.SetKV("__internal_router_id", routerID)
	}
	return routerID
}

// loadPairedClients reads the paired device list from KV storage.
func (s *Service) loadPairedClients() []PairedClient {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	return s.loadPairedClientsLocked()
}

// loadPairedClientsLocked requires s.clientMu to be held by the caller.
func (s *Service) loadPairedClientsLocked() []PairedClient {
	raw, _, _ := s.store.GetKV("__internal_paired_clients")
	var clients []PairedClient
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &clients)
	}
	if clients == nil {
		clients = []PairedClient{}
	}
	return clients
}

// savePairedClients writes the paired device list to KV storage.
func (s *Service) savePairedClients(clients []PairedClient) {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	s.savePairedClientsLocked(clients)
}

// savePairedClientsLocked requires s.clientMu to be held by the caller.
func (s *Service) savePairedClientsLocked(clients []PairedClient) {
	if clients == nil {
		clients = []PairedClient{}
	}
	data, _ := json.Marshal(clients)
	_ = s.store.SetKV("__internal_paired_clients", string(data))
}

// clientSyncEnabled reports whether client sync is enabled (default true).
func (s *Service) clientSyncEnabled() bool {
	raw, _, _ := s.store.GetKV("__internal_client_enabled")
	return raw != "false"
}

// clientIPFromReq extracts the client IP from RemoteAddr (X-Forwarded-For is
// untrusted and deliberately ignored).
func clientIPFromReq(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// HandleClients serves GET /api/jbox/clients.
func (s *Service) HandleClients(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"clients": s.loadPairedClients()})
}

// HandleClientDelete serves DELETE /api/jbox/clients/{id}.
func (s *Service) HandleClientDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.clientMu.Lock()
	clients := s.loadPairedClientsLocked()
	out := make([]PairedClient, 0, len(clients))
	for _, c := range clients {
		if c.DeviceID != id {
			out = append(out, c)
		}
	}
	s.savePairedClientsLocked(out)
	s.clientMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// HandleClientConfig serves /api/jbox/client-config*.
func (s *Service) HandleClientConfig(w http.ResponseWriter, r *http.Request) {
	token, code := s.ensureClientTokenAndCode(strings.HasSuffix(r.URL.Path, "/rotate"))
	enRaw, _, _ := s.store.GetKV("__internal_client_enabled")
	enabled := enRaw != "false"
	// The Open-Box frontend sends PUT for the enable toggle; PATCH kept for
	// backwards compatibility.
	if strings.HasSuffix(r.URL.Path, "/enabled") && (r.Method == http.MethodPut || r.Method == http.MethodPatch) {
		var req struct {
			Enabled bool `json:"enabled"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		enabled = req.Enabled
		_ = s.store.SetKV("__internal_client_enabled", strconv.FormatBool(enabled))
	}

	routerID := s.ensureRouterID()
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "jbox"
	}
	port := 7777
	if pRaw := os.Getenv("PORT"); pRaw != "" {
		if pv, err := strconv.Atoi(pRaw); err == nil && pv > 0 {
			port = pv
		}
	}
	lanAddrs := []string{}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok && !ipNet.IP.IsLoopback() {
				if ip4 := ipNet.IP.To4(); ip4 != nil {
					lanAddrs = append(lanAddrs, ip4.String())
				}
			}
		}
	}
	pairLink := ""
	if len(lanAddrs) > 0 {
		pairLink = fmt.Sprintf("jbox://pair?host=%s&port=%d&routerId=%s", lanAddrs[0], port, routerID)
	}
	lastSyncAt := ""
	for _, c := range s.loadPairedClients() {
		if c.LastSyncAt > lastSyncAt {
			lastSyncAt = c.LastSyncAt
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":      enabled,
		"token":        token,
		"routerId":     routerID,
		"routerName":   hostname,
		"panelPort":    port,
		"lanAddresses": lanAddrs,
		"pairCode":     code,
		"pairingCode":  code,
		"nonce":        code,
		"pairLink":     pairLink,
		"lastSyncAt":   lastSyncAt,
	})
}

// HandleClientSyncPair serves POST /api/jbox/client-sync/pair.
func (s *Service) HandleClientSyncPair(w http.ResponseWriter, r *http.Request) {
	if !s.clientSyncEnabled() {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "client sync disabled"})
		return
	}
	var req struct {
		PairingCode string `json:"pairingCode"`
		DeviceID    string `json:"deviceId"`
		DeviceName  string `json:"deviceName"`
		Platform    string `json:"platform"`
		AppVersion  string `json:"appVersion"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	token, code := s.ensureClientTokenAndCode(false)
	if subtle.ConstantTimeCompare([]byte(req.PairingCode), []byte(code)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid pairing code"})
		return
	}
	if req.DeviceID == "" {
		buf := make([]byte, 16)
		_, _ = rand.Read(buf)
		req.DeviceID = hex.EncodeToString(buf)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	ip := clientIPFromReq(r)
	s.clientMu.Lock()
	clients := s.loadPairedClientsLocked()
	found := false
	for i := range clients {
		if clients[i].DeviceID == req.DeviceID {
			clients[i].DeviceName = req.DeviceName
			clients[i].Platform = req.Platform
			clients[i].AppVersion = req.AppVersion
			clients[i].LastIP = ip
			found = true
		}
	}
	if !found {
		clients = append(clients, PairedClient{
			DeviceID:   req.DeviceID,
			DeviceName: req.DeviceName,
			Platform:   req.Platform,
			AppVersion: req.AppVersion,
			PairedAt:   now,
			LastSyncAt: now,
			LastIP:     ip,
		})
	}
	s.savePairedClientsLocked(clients)
	s.clientMu.Unlock()

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "jbox"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"token":         token,
		"routerId":      s.ensureRouterID(),
		"routerName":    hostname,
		"deviceId":      req.DeviceID,
		"schemaVersion": 1,
	})
}

// HandleClientSyncBundle serves GET /api/jbox/client-sync/bundle.
func (s *Service) HandleClientSyncBundle(w http.ResponseWriter, r *http.Request) {
	if !s.clientSyncEnabled() {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "client sync disabled"})
		return
	}
	token, _, _ := s.store.GetKV("__internal_client_token")
	given := ""
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		given = strings.TrimPrefix(auth, "Bearer ")
	}
	if given == "" {
		given = r.URL.Query().Get("token")
	}
	if token == "" || subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid client token"})
		return
	}
	if devID := r.URL.Query().Get("deviceId"); devID != "" {
		s.clientMu.Lock()
		clients := s.loadPairedClientsLocked()
		now := time.Now().UTC().Format(time.RFC3339)
		ip := clientIPFromReq(r)
		for i := range clients {
			if clients[i].DeviceID == devID {
				clients[i].LastSyncAt = now
				clients[i].LastIP = ip
			}
		}
		s.savePairedClientsLocked(clients)
		s.clientMu.Unlock()
	}

	profile := engine.DefaultProfile()
	if s.ProfileProvider != nil {
		profile = s.ProfileProvider()
	}
	profile.ControllerSec = "" // never leak panel/controller credentials to clients
	liveSel := s.collectLiveSelections()
	if len(liveSel) > 0 {
		profile.Selections = liveSel
		for _, item := range profile.Routing.Policies {
			if pm, ok := item.(map[string]any); ok {
				if name, _ := pm["name"].(string); name != "" {
					if chosen := strings.TrimSpace(liveSel[name]); chosen != "" {
						pm["outbound"] = chosen
					}
				}
			}
		}
	}
	subs, _ := s.store.ListSubscriptions()
	if subs == nil {
		subs = []storage.Subscription{}
	}
	nodes, _ := s.store.ListNodes(false)
	if nodes == nil {
		nodes = []storage.Node{}
	}
	groups, _ := s.store.ListGroups()
	if groups == nil {
		groups = []storage.Group{}
	}
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "jbox"
	}
	writeJSON(w, http.StatusOK, ClientSyncBundle{
		SchemaVersion:   1,
		ExportedAt:      time.Now().UTC().Format(time.RFC3339),
		RouterID:        s.ensureRouterID(),
		RouterName:      hostname,
		Profile:         profile,
		Selections:      liveSel,
		Subscriptions:   subs,
		Nodes:           nodes,
		Groups:          groups,
		UnlockSnapshots: buildUnlockSnapshots(nodes, s.store),
	})
}

// HandleClientApp serves /api/jbox/client-app/*.
func (s *Service) HandleClientApp(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"shareCodes": []any{},
		"country":    "",
	})
}

// HandleActivation serves GET/PUT/DELETE /api/jbox/activation.
func (s *Service) HandleActivation(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"activated": true,
		"status":    "active",
		"edition":   "custom",
		"left":      "",
		"right":     "",
		"defaults": map[string]string{
			"left":  "",
			"right": "",
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// buildUnlockSnapshots builds the unlock snapshots map for client sync bundle.
// It reads the unlock ledger and creates NodeUnlockBadge entries for unlocked nodes.
func buildUnlockSnapshots(nodes []storage.Node, store *storage.Store) map[string][]NodeUnlockBadge {
	if store == nil {
		return nil
	}
	var kvVal string
	kvVal, ok, _ := store.GetKV("__internal_unlock_ledger")
	if !ok || kvVal == "" {
		return nil
	}
	// JSON解析：unlockLedgerFile format with Records map
	var ledger unlockLedgerFile
	if err := json.Unmarshal([]byte(kvVal), &ledger); err != nil {
		return nil
	}
	// Build a map from node tag to node for quick lookup
	nodeTagMap := make(map[string]storage.Node)
	for _, n := range nodes {
		if n.Tag != "" {
			nodeTagMap[n.Tag] = n
		}
	}
	// Group badges by node tag (prefer the record's NodeTag; fall back to
	// the ledger map key which is keyed by NodeID).
	unlockSnapshots := make(map[string][]NodeUnlockBadge)
	for key, rec := range ledger.Records {
		tag := strings.TrimSpace(rec.NodeTag)
		if tag == "" {
			tag = strings.TrimSpace(key)
		}
		if tag == "" {
			continue
		}
		var badges []NodeUnlockBadge
		for _, r := range rec.Results {
			// Include unlocked, restricted, or any valid platform result
			if r.Status == UnlockStatusUnlocked || r.Status == UnlockStatusRestricted || r.Status == UnlockStatusBlocked {
				badge := NodeUnlockBadge{
					Platform:  r.Platform,
					Status:    r.Status,
					Region:    r.Region,
					CheckedAt: r.CheckedAt,
				}
				badges = append(badges, badge)
			}
		}
		if len(badges) > 0 {
			unlockSnapshots[tag] = badges
		}
	}
	return unlockSnapshots
}
