package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jbox/internal/engine"
	"jbox/internal/storage"
)

// Unlock status values returned by platform probes.
const (
	UnlockStatusUnlocked   = "unlocked"
	UnlockStatusRestricted = "restricted"
	UnlockStatusBlocked    = "blocked"
	UnlockStatusFailed     = "failed"
	UnlockStatusUntested   = "untested"
)

// UnlockPlatforms is the standard set of platforms checked by the unlock engine.
var UnlockPlatforms = []string{
	"netflix", "disney", "chatgpt", "claude", "gemini", "copilot", "grok", "tiktok",
}

var unlockPlatformNames = map[string]string{
	"netflix": "Netflix",
	"disney":  "Disney+",
	"chatgpt": "ChatGPT",
	"claude":  "Claude",
	"gemini":  "Gemini",
	"copilot": "Copilot",
	"grok":    "Grok",
	"tiktok":  "TikTok",
}

// unlockProbeEndpoints maps a platform ID to the URL probed to determine unlock
// status. It is a package variable so unit tests can point every platform at an
// httptest.Server instead of the real Internet.
var unlockProbeEndpoints = map[string]string{
	"netflix": "https://www.netflix.com/title/81280792",
	"disney":  "https://www.disneyplus.com/",
	"chatgpt": "https://chatgpt.com/cdn-cgi/trace",
	"claude":  "https://claude.ai/cdn-cgi/trace",
	"gemini":  "https://gemini.google.com/",
	"copilot": "https://copilot.microsoft.com/",
	"grok":    "https://grok.com/",
	"tiktok":  "https://www.tiktok.com/hk/notfound",
}

const (
	// unlockRequestTimeout bounds each individual platform probe.
	unlockRequestTimeout = 8 * time.Second
	unlockPlatformUA     = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) " +
		"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"

	kvUnlockLedgerKey      = "__internal_unlock_ledger"
	kvUnlockScheduleCfgKey = "__internal_unlock_schedule_cfg"

	unlockDefaultIntervalMinutes = 360 // 6h
	unlockMinIntervalMinutes     = 15
	unlockDefaultConcurrency     = 4
	unlockMaxConcurrency         = aiProbeWorkers
)

var (
	// unlockRateLimitBackoff is how long a platform is skipped after HTTP 429.
	// Overridable in tests.
	unlockRateLimitBackoff = 30 * time.Minute

	// unlockSchedulerTick is how often the scheduler re-evaluates due time.
	unlockSchedulerTick = 30 * time.Second

	// unlockBootCatchupDelay delays the first automatic run after start.
	unlockBootCatchupDelay = 5 * time.Minute

	errUnlockRunInProgress = errors.New("unlock run already in progress")

	unlockLocRe          = regexp.MustCompile(`(?m)(?:^|\n)loc=([A-Za-z]{2})`)
	unlockCountryJSONRe  = regexp.MustCompile(`"country(?:_?code)?"\s*:\s*"([A-Za-z]{2})"`)
	unlockNetflixLocRe   = regexp.MustCompile(`netflix\.com/([a-z]{2})[-a-z]*/`)
	unlockCountryHdrKeys = []string{"CF-IPCountry", "X-Country-Code", "X-Geo-Country"}
)

// UnlockResult is the outcome of probing a single platform.
type UnlockResult struct {
	Platform  string `json:"platform"`
	Status    string `json:"status"`
	Region    string `json:"region,omitempty"`
	Detail    string `json:"detail,omitempty"`
	CheckedAt string `json:"checkedAt"`

	// rateLimited marks a transient HTTP 429 so the caller can arm a backoff.
	// It is intentionally not persisted.
	rateLimited bool
}

// NodeUnlockRecord holds all platform results for one node.
type NodeUnlockRecord struct {
	NodeID    string         `json:"nodeId"`
	NodeTag   string         `json:"nodeTag"`
	Results   []UnlockResult `json:"results"`
	UpdatedAt string         `json:"updatedAt"`
}

// UnlockLedger persists per-node unlock results and per-platform rate-limit
// backoff deadlines in SQLite KV storage with an in-memory cache.
type UnlockLedger struct {
	mu      sync.RWMutex
	store   *storage.Store
	records map[string]NodeUnlockRecord
	backoff map[string]time.Time
}

type unlockLedgerFile struct {
	Records map[string]NodeUnlockRecord `json:"records"`
	Backoff map[string]time.Time        `json:"backoff,omitempty"`
}

// NewUnlockLedger builds a ledger and restores any persisted state.
func NewUnlockLedger(store *storage.Store) *UnlockLedger {
	l := &UnlockLedger{
		store:   store,
		records: map[string]NodeUnlockRecord{},
		backoff: map[string]time.Time{},
	}
	l.load()
	return l
}

func (l *UnlockLedger) load() {
	if l == nil || l.store == nil {
		return
	}
	raw, ok, err := l.store.GetKV(kvUnlockLedgerKey)
	if err != nil || !ok || raw == "" {
		return
	}
	var file unlockLedgerFile
	if json.Unmarshal([]byte(raw), &file) != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if file.Records != nil {
		l.records = file.Records
	}
	if file.Backoff != nil {
		l.backoff = file.Backoff
	}
}

func (l *UnlockLedger) saveLocked() error {
	if l == nil || l.store == nil {
		return nil
	}
	file := unlockLedgerFile{Records: l.records, Backoff: l.backoff}
	b, err := json.Marshal(file)
	if err != nil {
		return err
	}
	return l.store.SetKV(kvUnlockLedgerKey, string(b))
}

// Put stores (and persists) a node record.
func (l *UnlockLedger) Put(rec NodeUnlockRecord) error {
	if l == nil {
		return errors.New("nil unlock ledger")
	}
	key := strings.TrimSpace(rec.NodeID)
	if key == "" {
		key = strings.TrimSpace(rec.NodeTag)
	}
	if key == "" {
		return errors.New("unlock record requires nodeId or nodeTag")
	}
	if rec.UpdatedAt == "" {
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records[key] = rec
	return l.saveLocked()
}

// Get returns a record by node ID.
func (l *UnlockLedger) Get(nodeID string) (NodeUnlockRecord, bool) {
	if l == nil {
		return NodeUnlockRecord{}, false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	rec, ok := l.records[nodeID]
	return rec, ok
}

// FindByTag returns a record by node tag.
func (l *UnlockLedger) FindByTag(tag string) (NodeUnlockRecord, bool) {
	if l == nil {
		return NodeUnlockRecord{}, false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	for _, rec := range l.records {
		if rec.NodeTag == tag {
			return rec, true
		}
	}
	return NodeUnlockRecord{}, false
}

// All returns a snapshot of every stored record.
func (l *UnlockLedger) All() []NodeUnlockRecord {
	if l == nil {
		return nil
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]NodeUnlockRecord, 0, len(l.records))
	for _, rec := range l.records {
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeTag < out[j].NodeTag })
	return out
}

// Count returns the number of stored node records.
func (l *UnlockLedger) Count() int {
	if l == nil {
		return 0
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.records)
}

// BackoffUntil returns the platform's rate-limit backoff deadline (zero if none).
func (l *UnlockLedger) BackoffUntil(platform string) time.Time {
	if l == nil {
		return time.Time{}
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.backoff[strings.ToLower(strings.TrimSpace(platform))]
}

// SetBackoff arms a rate-limit backoff deadline for a platform.
func (l *UnlockLedger) SetBackoff(platform string, until time.Time) error {
	if l == nil {
		return errors.New("nil unlock ledger")
	}
	key := strings.ToLower(strings.TrimSpace(platform))
	if key == "" {
		return errors.New("empty platform")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.backoff[key] = until
	return l.saveLocked()
}

// ActiveBackoffPlatforms returns platforms whose backoff has not yet expired.
func (l *UnlockLedger) ActiveBackoffPlatforms() []string {
	if l == nil {
		return nil
	}
	now := time.Now()
	l.mu.RLock()
	defer l.mu.RUnlock()
	var out []string
	for platform, until := range l.backoff {
		if until.After(now) {
			out = append(out, platform)
		}
	}
	sort.Strings(out)
	return out
}

// checkPlatformUnlock performs one real HTTP probe against a platform endpoint and
// classifies the response. A client may be injected (tests); when nil a default
// 8s probe client is used.
func checkPlatformUnlock(ctx context.Context, client *http.Client, platform string) UnlockResult {
	platform = strings.ToLower(strings.TrimSpace(platform))
	res := UnlockResult{
		Platform:  platform,
		Status:    UnlockStatusFailed,
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}
	endpoint := unlockProbeEndpoints[platform]
	if endpoint == "" {
		res.Status = UnlockStatusUntested
		res.Detail = "no probe endpoint configured"
		return res
	}
	if client == nil {
		client = newProbeClient(unlockRequestTimeout)
	}
	probeCtx, cancel := context.WithTimeout(ctx, unlockRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		res.Detail = err.Error()
		return res
	}
	req.Header.Set("User-Agent", unlockPlatformUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := client.Do(req)
	if err != nil {
		res.Detail = err.Error()
		return res
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))

	status, region, detail := classifyUnlockResponse(resp.StatusCode, resp.Header, body)
	res.Status, res.Region, res.Detail = status, region, detail
	if resp.StatusCode == http.StatusTooManyRequests {
		res.rateLimited = true
	}
	return res
}

// classifyUnlockResponse maps an HTTP response to an unlock status.
func classifyUnlockResponse(code int, hdr http.Header, body []byte) (status, region, detail string) {
	region = extractUnlockRegion(hdr, body)
	switch {
	case code >= 200 && code < 300:
		return UnlockStatusUnlocked, region, fmt.Sprintf("HTTP %d", code)
	case code == http.StatusTooManyRequests:
		return UnlockStatusFailed, region, "HTTP 429 rate limited"
	case code == http.StatusUnauthorized, code == http.StatusForbidden, code == http.StatusUnavailableForLegalReasons:
		return UnlockStatusBlocked, region, fmt.Sprintf("HTTP %d", code)
	case code == http.StatusNotFound:
		return UnlockStatusRestricted, region, "HTTP 404 (content unavailable in region)"
	case code >= 300 && code < 400:
		if loc := hdr.Get("Location"); loc != "" {
			return UnlockStatusRestricted, region, fmt.Sprintf("HTTP %d redirect to %s", code, loc)
		}
		return UnlockStatusRestricted, region, fmt.Sprintf("HTTP %d redirect", code)
	default:
		return UnlockStatusFailed, region, fmt.Sprintf("HTTP %d", code)
	}
}

// extractUnlockRegion pulls a region/country code from headers or body when the
// platform exposes one. Returns "" when unavailable (never guesses).
func extractUnlockRegion(hdr http.Header, body []byte) string {
	for _, key := range unlockCountryHdrKeys {
		if v := strings.ToUpper(strings.TrimSpace(hdr.Get(key))); len(v) == 2 {
			return v
		}
	}
	if m := unlockLocRe.FindSubmatch(body); len(m) == 2 {
		return strings.ToUpper(string(m[1]))
	}
	if m := unlockCountryJSONRe.FindSubmatch(body); len(m) == 2 {
		return strings.ToUpper(string(m[1]))
	}
	if loc := strings.ToLower(hdr.Get("Location")); loc != "" {
		if m := unlockNetflixLocRe.FindStringSubmatch(loc); len(m) == 2 {
			return strings.ToUpper(m[1])
		}
	}
	return ""
}

// ---- Manager wiring -------------------------------------------------------

// unlockLedger returns the process-wide ledger for this Manager (lazily created).
func (m *Manager) unlockLedger() *UnlockLedger {
	m.unlockLedgerOnce.Do(func() {
		m.unlockLedgerInst = NewUnlockLedger(m.store)
	})
	return m.unlockLedgerInst
}

// unlockScheduler returns the scheduler state for this Manager (lazily created).
func (m *Manager) unlockScheduler() *unlockScheduler {
	m.unlockSchedOnce.Do(func() {
		m.unlockSchedInst = &unlockScheduler{}
	})
	return m.unlockSchedInst
}

// latencyGate returns the shared latency-probe concurrency gate.
func (m *Manager) latencyGate() *probeGate {
	m.laneGateOnce.Do(func() {
		m.laneGateInst = newProbeGate(24)
	})
	return m.laneGateInst
}

// probeGate tracks real concurrency and queue depth for latency probes.
type probeGate struct {
	mu     sync.Mutex
	max    int
	active int
	queued int
	sem    chan struct{}
}

func newProbeGate(max int) *probeGate {
	if max < 1 {
		max = 1
	}
	return &probeGate{max: max, sem: make(chan struct{}, max)}
}

// acquire blocks until a slot is free and returns the release func.
func (g *probeGate) acquire() func() {
	g.mu.Lock()
	g.queued++
	g.mu.Unlock()

	g.sem <- struct{}{}

	g.mu.Lock()
	g.queued--
	g.active++
	g.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			if g.active > 0 {
				g.active--
			}
			g.mu.Unlock()
			<-g.sem
		})
	}
}

func (g *probeGate) snapshot() (active, queued, max int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.active, g.queued, g.max
}

// ---- Schedule config ------------------------------------------------------

// UnlockScheduleConfig is the persisted automatic unlock schedule.
type UnlockScheduleConfig struct {
	Enabled         bool `json:"enabled"`
	IntervalMinutes int  `json:"intervalMinutes"`
	Concurrency     int  `json:"concurrency,omitempty"`
}

func defaultUnlockScheduleConfig() UnlockScheduleConfig {
	return UnlockScheduleConfig{
		Enabled:         false,
		IntervalMinutes: unlockDefaultIntervalMinutes,
		Concurrency:     unlockDefaultConcurrency,
	}
}

func normalizeUnlockScheduleConfig(cfg UnlockScheduleConfig) UnlockScheduleConfig {
	if cfg.IntervalMinutes < unlockMinIntervalMinutes {
		cfg.IntervalMinutes = unlockMinIntervalMinutes
	}
	if cfg.IntervalMinutes > 7*24*60 {
		cfg.IntervalMinutes = 7 * 24 * 60
	}
	if cfg.Concurrency < 1 {
		cfg.Concurrency = unlockDefaultConcurrency
	}
	if cfg.Concurrency > unlockMaxConcurrency {
		cfg.Concurrency = unlockMaxConcurrency
	}
	return cfg
}

func (m *Manager) getUnlockScheduleConfig() UnlockScheduleConfig {
	cfg := defaultUnlockScheduleConfig()
	if m.store == nil {
		return cfg
	}
	raw, ok, err := m.store.GetKV(kvUnlockScheduleCfgKey)
	if err != nil || !ok || raw == "" {
		return cfg
	}
	_ = json.Unmarshal([]byte(raw), &cfg)
	return normalizeUnlockScheduleConfig(cfg)
}

func (m *Manager) saveUnlockScheduleConfig(cfg UnlockScheduleConfig) error {
	if m.store == nil {
		return errors.New("storage unavailable")
	}
	cfg = normalizeUnlockScheduleConfig(cfg)
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return m.store.SetKV(kvUnlockScheduleCfgKey, string(b))
}

// ---- Scheduler ------------------------------------------------------------

type unlockScheduler struct {
	mu           sync.Mutex
	running      bool
	lastRunAt    time.Time
	nextRunAt    time.Time
	checkedNodes int
	lastError    string
	processed    int // total nodes processed across runs
}

func (s *unlockScheduler) tryBegin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return false
	}
	s.running = true
	return true
}

func (s *unlockScheduler) finish(checked int, interval time.Duration, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
	s.checkedNodes = checked
	s.processed += checked
	if err != nil {
		s.lastError = err.Error()
	} else {
		s.lastError = ""
	}
	now := time.Now()
	s.lastRunAt = now
	if interval > 0 {
		s.nextRunAt = now.Add(interval)
	}
}

func (s *unlockScheduler) setNextRunAt(t time.Time) {
	s.mu.Lock()
	s.nextRunAt = t
	s.mu.Unlock()
}

func (s *unlockScheduler) snapshot(cfg UnlockScheduleConfig) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	lastRun := ""
	if !s.lastRunAt.IsZero() {
		lastRun = s.lastRunAt.UTC().Format(time.RFC3339)
	}
	nextRun := ""
	if cfg.Enabled && !s.nextRunAt.IsZero() {
		nextRun = s.nextRunAt.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"enabled":         cfg.Enabled,
		"intervalMinutes": cfg.IntervalMinutes,
		"concurrency":     cfg.Concurrency,
		"running":         s.running,
		"lastRunAt":       lastRun,
		"nextRunAt":       nextRun,
		"checkedNodes":    s.checkedNodes,
		"processedNodes":  s.processed,
		"lastError":       s.lastError,
	}
}

// UnlockScheduleStatus builds the status payload served by the HTTP handler.
func (m *Manager) UnlockScheduleStatus() map[string]any {
	cfg := m.getUnlockScheduleConfig()
	payload := m.unlockScheduler().snapshot(cfg)
	payload["backoffPlatforms"] = m.unlockLedger().ActiveBackoffPlatforms()
	return payload
}

// HandleUnlockScheduleStatus serves GET/PUT/POST /api/jbox/unlock-schedule/status.
func (m *Manager) HandleUnlockScheduleStatus(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, m.UnlockScheduleStatus())

	case http.MethodPut, http.MethodPost:
		var req struct {
			Enabled         *bool `json:"enabled"`
			IntervalMinutes int   `json:"intervalMinutes"`
			Concurrency     int   `json:"concurrency"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
		}
		cfg := m.getUnlockScheduleConfig()
		if req.Enabled != nil {
			cfg.Enabled = *req.Enabled
		}
		if req.IntervalMinutes > 0 {
			cfg.IntervalMinutes = req.IntervalMinutes
		}
		if req.Concurrency > 0 {
			cfg.Concurrency = req.Concurrency
		}
		cfg = normalizeUnlockScheduleConfig(cfg)
		if err := m.saveUnlockScheduleConfig(cfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		sched := m.unlockScheduler()
		sched.setNextRunAt(time.Now().Add(time.Duration(cfg.IntervalMinutes) * time.Minute))
		payload := m.UnlockScheduleStatus()
		payload["ok"] = true
		writeJSON(w, http.StatusOK, payload)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// HandleUnlockScheduleRun serves POST /api/jbox/unlock-schedule/run.
// It is re-entrancy guarded: a second concurrent trigger returns 409.
func (m *Manager) HandleUnlockScheduleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Sync      bool     `json:"sync"`
		Platforms []string `json:"platforms"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	}
	syncRun := req.Sync || r.URL.Query().Get("sync") == "1"

	sched := m.unlockScheduler()
	cfg := m.getUnlockScheduleConfig()
	interval := time.Duration(cfg.IntervalMinutes) * time.Minute

	if !sched.tryBegin() {
		writeJSON(w, http.StatusConflict, map[string]any{
			"ok":    false,
			"error": errUnlockRunInProgress.Error(),
		})
		return
	}

	if syncRun {
		checked, err := m.doUnlockCycle(r.Context(), req.Platforms)
		sched.finish(checked, interval, err)
		payload := map[string]any{"ok": err == nil, "checkedNodes": checked}
		if err != nil {
			payload["error"] = err.Error()
			writeJSON(w, http.StatusInternalServerError, payload)
			return
		}
		payload["lastRunAt"] = time.Now().UTC().Format(time.RFC3339)
		writeJSON(w, http.StatusOK, payload)
		return
	}

	go func() {
		checked, err := m.doUnlockCycle(context.Background(), req.Platforms)
		sched.finish(checked, interval, err)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "started": true})
}

// StartUnlockScheduler periodically checks all nodes for platform unlocks until
// ctx is cancelled.
func (m *Manager) StartUnlockScheduler(ctx context.Context) {
	sched := m.unlockScheduler()
	sched.setNextRunAt(time.Now().Add(unlockBootCatchupDelay))

	ticker := time.NewTicker(unlockSchedulerTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cfg := m.getUnlockScheduleConfig()
			if !cfg.Enabled {
				continue
			}
			sched.mu.Lock()
			due := !time.Now().Before(sched.nextRunAt)
			sched.mu.Unlock()
			if !due {
				continue
			}
			interval := time.Duration(cfg.IntervalMinutes) * time.Minute
			if !sched.tryBegin() {
				continue
			}
			checked, err := m.doUnlockCycle(ctx, nil)
			sched.finish(checked, interval, err)
		}
	}
}

// doUnlockCycle probes every enabled node (bounded by cfg.Concurrency) and
// persists results into the ledger.
func (m *Manager) doUnlockCycle(ctx context.Context, platforms []string) (int, error) {
	if len(platforms) == 0 {
		platforms = append([]string{}, UnlockPlatforms...)
	}
	if m.store == nil {
		return 0, errors.New("storage unavailable")
	}
	nodes, err := m.store.ListNodes(true)
	if err != nil {
		return 0, err
	}
	cfg := m.getUnlockScheduleConfig()
	workers := cfg.Concurrency
	if workers < 1 {
		workers = unlockDefaultConcurrency
	}
	if workers > unlockMaxConcurrency {
		workers = unlockMaxConcurrency
	}
	if len(nodes) < workers {
		workers = len(nodes)
	}
	if workers < 1 {
		return 0, nil
	}

	ledger := m.unlockLedger()
	jobs := make(chan storage.Node)
	var wg sync.WaitGroup
	var checked int32
	var errMu sync.Mutex
	var firstErr error

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for node := range jobs {
				if ctx.Err() != nil {
					return
				}
				rec := m.probeNodeUnlock(ctx, workerID, node, platforms)
				if putErr := ledger.Put(rec); putErr != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = putErr
					}
					errMu.Unlock()
					continue
				}
				atomic.AddInt32(&checked, 1)
			}
		}(w)
	}

feed:
	for _, node := range nodes {
		select {
		case jobs <- node:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()

	errMu.Lock()
	err = firstErr
	errMu.Unlock()
	return int(atomic.LoadInt32(&checked)), err
}

// probeNodeUnlock runs every platform check for one node. Tests can replace the
// probe via m.unlockNodeProbeFn.
func (m *Manager) probeNodeUnlock(ctx context.Context, workerID int, node storage.Node, platforms []string) NodeUnlockRecord {
	rec := NodeUnlockRecord{NodeID: node.ID, NodeTag: node.Tag}
	if m.unlockNodeProbeFn != nil {
		rec.Results = m.unlockNodeProbeFn(ctx, workerID, node, platforms)
	} else {
		rec.Results = m.defaultNodeProbe(ctx, workerID, node, platforms)
	}
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return rec
}

// defaultNodeProbe probes all platforms through the node's dedicated
// __AI_PROBE_N__ selector + local inbound port.
func (m *Manager) defaultNodeProbe(ctx context.Context, workerID int, node storage.Node, platforms []string) []UnlockResult {
	now := time.Now().UTC().Format(time.RFC3339)
	failAll := func(detail string) []UnlockResult {
		out := make([]UnlockResult, 0, len(platforms))
		for _, p := range platforms {
			out = append(out, UnlockResult{Platform: strings.ToLower(p), Status: UnlockStatusFailed, Detail: detail, CheckedAt: now})
		}
		return out
	}

	if node.Tag == "" || m.ctrlConfig == nil {
		return failAll("node tag or clash controller unavailable")
	}
	addr, secret := m.ctrlConfig()
	if addr == "" {
		return failAll("clash controller unavailable")
	}

	slot := workerID % aiProbeWorkers
	selector := fmt.Sprintf("__AI_PROBE_%d__", slot)
	if err := m.switchProbeSelector(ctx, addr, secret, selector, node.Tag); err != nil {
		return failAll("switch selector: " + err.Error())
	}

	proxyURL, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", aiProbeBasePort+slot))
	if err != nil {
		return failAll("build probe proxy: " + err.Error())
	}
	tr := &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Timeout:   unlockRequestTimeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return m.checkPlatformsWithBackoff(ctx, client, platforms)
}

// checkPlatformsWithBackoff probes each platform, skipping any platform whose
// rate-limit backoff has not expired, and arms a new backoff on HTTP 429.
func (m *Manager) checkPlatformsWithBackoff(ctx context.Context, client *http.Client, platforms []string) []UnlockResult {
	ledger := m.unlockLedger()
	out := make([]UnlockResult, 0, len(platforms))
	for _, raw := range platforms {
		platform := strings.ToLower(strings.TrimSpace(raw))
		if platform == "" {
			continue
		}
		now := time.Now()
		if until := ledger.BackoffUntil(platform); until.After(now) {
			out = append(out, UnlockResult{
				Platform:  platform,
				Status:    UnlockStatusUntested,
				Detail:    "rate-limit backoff until " + until.UTC().Format(time.RFC3339),
				CheckedAt: now.UTC().Format(time.RFC3339),
			})
			continue
		}
		res := checkPlatformUnlock(ctx, client, platform)
		if res.rateLimited {
			_ = ledger.SetBackoff(platform, time.Now().Add(unlockRateLimitBackoff))
		}
		out = append(out, res)
	}
	return out
}

// runNodeUnlockCheck probes one node on demand and persists the record.
func (m *Manager) runNodeUnlockCheck(ctx context.Context, node storage.Node, platforms []string) NodeUnlockRecord {
	if len(platforms) == 0 {
		platforms = append([]string{}, UnlockPlatforms...)
	}
	rec := m.probeNodeUnlock(ctx, 0, node, platforms)
	_ = m.unlockLedger().Put(rec)
	return rec
}

// ---- Route simulation -----------------------------------------------------

// routeSimRule is one ordered routing rule used for offline route testing.
// Outbound is the rule's target as the kernel sees it (a policy group name,
// DIRECT, REJECT, or a node/group tag). Resolved is the outbound the policy
// group actually selects, used to derive the direct/proxy/reject action.
type routeSimRule struct {
	Kind     string // domain | domain-suffix | domain-keyword | ip-cidr | match
	Value    string
	Outbound string
	Resolved string
	Source   string // rule origin (ruleset tag / custom / policy name)
}

// RouteSimulation is the result of matching a domain/IP against the profile.
type RouteSimulation struct {
	Domain         string   `json:"domain"`
	Target         string   `json:"target,omitempty"`
	MatchedRule    string   `json:"matchedRule"`
	Outbound       string   `json:"outbound"`
	PolicyOutbound string   `json:"policyOutbound,omitempty"`
	Action         string   `json:"action"`
	Policy         string   `json:"policy,omitempty"`
	Rules          int      `json:"rules"`
	Notes          []string `json:"notes,omitempty"`
	TestedAt       string   `json:"testedAt"`
}

// simulateRoute loads the current profile and matches a target against its
// routing policies, rulesets and direct/proxy rules without touching the kernel.
func (m *Manager) simulateRoute(domain, target string) RouteSimulation {
	sim := RouteSimulation{TestedAt: time.Now().UTC().Format(time.RFC3339)}
	host := normalizeRouteTarget(domain)
	if host == "" {
		host = normalizeRouteTarget(target)
	}
	sim.Domain = host
	sim.Target = target
	if host == "" {
		sim.Notes = append(sim.Notes, "empty domain/target")
		sim.MatchedRule = ""
		sim.Outbound = ""
		sim.Action = "unknown"
		return sim
	}

	prof := m.loadRouteProfile()
	rules, notes := m.buildRouteSimRules(prof)
	sim.Rules = len(rules)
	sim.Notes = append(sim.Notes, notes...)

	for _, rule := range rules {
		if routeRuleMatches(rule, host) {
			sim.MatchedRule = routeRuleText(rule, host)
			sim.Outbound = rule.Outbound
			sim.PolicyOutbound = rule.Resolved
			sim.Action = routeActionForOutbound(rule.Resolved)
			sim.Policy = rule.Source
			return sim
		}
	}
	sim.MatchedRule = "MATCH"
	sim.Outbound = "PROXY"
	sim.PolicyOutbound = "PROXY"
	sim.Action = "proxy"
	sim.Notes = append(sim.Notes, "no explicit rule matched; fell back to default PROXY")
	return sim
}

func normalizeRouteTarget(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			s = u.Hostname()
		}
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	// Strip a :port suffix when present (IPv6 literals keep their brackets).
	if h, p := probeSplitHostPort(s); p > 0 && h != "" {
		s = h
	}
	return strings.TrimSuffix(strings.TrimSpace(s), ".")
}

// probeSplitHostPort splits "host:port"; returns (raw, 0) when no port present.
func probeSplitHostPort(raw string) (string, int) {
	if h, pStr, err := net.SplitHostPort(raw); err == nil && h != "" {
		if p, perr := strconv.Atoi(pStr); perr == nil && p > 0 && p <= 65535 {
			return h, p
		}
	}
	return raw, 0
}

func (m *Manager) loadRouteProfile() engine.Profile {
	prof := engine.DefaultProfile()
	if m.store == nil {
		return prof
	}
	raw, ok, err := m.store.GetKV("__internal_profile_json")
	if err != nil || !ok || raw == "" {
		return prof
	}
	var loaded engine.Profile
	if json.Unmarshal([]byte(raw), &loaded) != nil {
		return prof
	}
	if len(loaded.Routing.Policies) > 0 {
		prof.Routing.Policies = loaded.Routing.Policies
	}
	if loaded.Routing.Custom != nil {
		prof.Routing.Custom = loaded.Routing.Custom
	}
	if strings.TrimSpace(loaded.Routing.FallbackName) != "" {
		prof.Routing.FallbackName = loaded.Routing.FallbackName
	}
	prof.Rules = loaded.Rules
	prof.Routing.Rules = loaded.Routing.Rules
	return prof
}

// buildRouteSimRules reproduces the order the mihomo builder emits rules in:
// LAN bypass → custom rules → policies (rulesets/domain/domain-suffix/domain-keyword/ip-cidr)
// → CN bypass → MATCH fallback.
func (m *Manager) buildRouteSimRules(prof engine.Profile) ([]routeSimRule, []string) {
	var rules []routeSimRule
	var notes []string

	if prof.Rules.BypassLAN || prof.Routing.Rules.BypassLAN {
		for _, cidr := range []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
			rules = append(rules, routeSimRule{Kind: "ip-cidr", Value: cidr, Outbound: "DIRECT", Resolved: "DIRECT", Source: "bypassLan"})
		}
	}

	for _, cm := range engine.ExtractCustomRuleMaps(prof.Routing.Custom) {
		if en, has := cm["enabled"].(bool); has && !en {
			continue
		}
		out := normalizeRouteOutbound(strFieldProbe(cm, "outbound"), "")
		for _, v := range strSliceProbe(cm, "domain_suffix") {
			rules = append(rules, routeSimRule{Kind: "domain-suffix", Value: strings.ToLower(v), Outbound: out, Resolved: out, Source: "custom"})
		}
		for _, v := range strSliceProbe(cm, "domain") {
			rules = append(rules, routeSimRule{Kind: "domain", Value: strings.ToLower(v), Outbound: out, Resolved: out, Source: "custom"})
		}
		for _, v := range strSliceProbe(cm, "domain_keyword") {
			rules = append(rules, routeSimRule{Kind: "domain-keyword", Value: strings.ToLower(v), Outbound: out, Resolved: out, Source: "custom"})
		}
		for _, v := range strSliceProbe(cm, "ip_cidr") {
			rules = append(rules, routeSimRule{Kind: "ip-cidr", Value: v, Outbound: out, Resolved: out, Source: "custom"})
		}
	}

	hasCNPolicy := false
	for _, pol := range prof.Routing.Policies {
		pm, ok := pol.(map[string]any)
		if !ok {
			continue
		}
		name, _ := pm["name"].(string)
		if name == "" {
			continue
		}
		if en, has := pm["enabled"].(bool); has && !en {
			continue
		}
		if name == "国内" {
			hasCNPolicy = true
		}
		// The kernel rule targets the policy group name; the group's own
		// outbound selection determines the effective action.
		resolved := normalizeRouteOutbound(strFieldProbe(pm, "outbound"), name)

		for _, rs := range strSliceProbe(pm, "rulesets") {
			lower := strings.ToLower(strings.TrimSpace(rs))
			if strings.HasPrefix(lower, "geoip-") {
				notes = append(notes, fmt.Sprintf("ruleset %q 为远程 geoip 库，无法离线展开，该条按跳过处理", rs))
				continue
			}
			domains := m.expandRulesetDomains(rs)
			if len(domains) == 0 {
				notes = append(notes, fmt.Sprintf("ruleset %q 未在本地展开（远程 mrs），该条规则按跳过处理", rs))
				continue
			}
			for _, d := range domains {
				rules = append(rules, routeSimRule{Kind: "domain-suffix", Value: strings.ToLower(d), Outbound: name, Resolved: resolved, Source: name})
			}
		}
		for _, v := range strSliceProbe(pm, "domain") {
			rules = append(rules, routeSimRule{Kind: "domain", Value: strings.ToLower(v), Outbound: name, Resolved: resolved, Source: name})
		}
		for _, v := range firstNonEmptyProbe(strSliceProbe(pm, "domain_suffix"), strSliceProbe(pm, "domainSuffix")) {
			rules = append(rules, routeSimRule{Kind: "domain-suffix", Value: strings.ToLower(v), Outbound: name, Resolved: resolved, Source: name})
		}
		for _, v := range firstNonEmptyProbe(strSliceProbe(pm, "domain_keyword"), strSliceProbe(pm, "domainKeyword")) {
			rules = append(rules, routeSimRule{Kind: "domain-keyword", Value: strings.ToLower(v), Outbound: name, Resolved: resolved, Source: name})
		}
		for _, v := range firstNonEmptyProbe(strSliceProbe(pm, "ip_cidr"), strSliceProbe(pm, "ipCidr")) {
			rules = append(rules, routeSimRule{Kind: "ip-cidr", Value: v, Outbound: name, Resolved: resolved, Source: name})
		}
	}

	if !hasCNPolicy && (prof.Rules.BypassCN || prof.Routing.Rules.BypassCN) {
		notes = append(notes, "bypassCn 生效：geosite-cn/geoip-cn 为远程 mrs，域名侧仅能按已展开规则判定")
	}

	finalTarget := strings.TrimSpace(prof.Routing.FallbackName)
	if finalTarget == "" {
		finalTarget = "兜底-自动"
	}
	if strings.EqualFold(prof.Routing.Rules.Final, "direct") || prof.Routing.Rules.Final == "直连" ||
		strings.EqualFold(prof.Rules.Final, "direct") {
		finalTarget = "DIRECT"
	}
	rules = append(rules, routeSimRule{Kind: "match", Value: "", Outbound: finalTarget, Resolved: finalTarget, Source: "final"})
	return rules, notes
}

// expandRulesetDomains resolves a ruleset tag to concrete domain suffixes using
// the built-in table or a locally cached ruleset body. Remote-only rulesets
// return nil (the caller records a note).
func (m *Manager) expandRulesetDomains(tag string) []string {
	if ds := engine.RulesetDomainSuffixes(tag); len(ds) > 0 {
		return ds
	}
	if m.store == nil {
		return nil
	}
	trimmed := strings.TrimSpace(tag)
	if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "geoip-") {
		return nil
	}
	sets, err := m.store.ListRulesets()
	if err != nil {
		return nil
	}
	for _, rs := range sets {
		if !strings.EqualFold(rs.Name, trimmed) && !strings.EqualFold(rs.ID, trimmed) {
			continue
		}
		full, gerr := m.store.GetRulesetContent(rs.ID)
		if gerr != nil || full.Content == "" {
			return nil
		}
		return parseRulesetDomainLines(full.Content)
	}
	return nil
}

// parseRulesetDomainLines extracts domain suffixes from a cached ruleset body.
func parseRulesetDomainLines(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//") || strings.HasPrefix(t, ";") {
			continue
		}
		if i := strings.LastIndex(t, ","); i >= 0 {
			parts := strings.Split(t, ",")
			if len(parts) >= 3 {
				kind := strings.ToLower(strings.TrimSpace(parts[0]))
				val := strings.TrimSpace(parts[1])
				if kind == "domain-suffix" || kind == "domain" {
					out = append(out, strings.TrimPrefix(val, "+."))
				}
				continue
			}
		}
		if strings.HasPrefix(t, "+.") {
			out = append(out, strings.TrimPrefix(t, "+."))
			continue
		}
		if strings.Contains(t, " ") {
			continue
		}
		out = append(out, t)
	}
	return out
}

func routeRuleMatches(rule routeSimRule, host string) bool {
	switch rule.Kind {
	case "domain":
		return host == rule.Value
	case "domain-suffix":
		return host == rule.Value || strings.HasSuffix(host, "."+rule.Value)
	case "domain-keyword":
		return rule.Value != "" && strings.Contains(host, rule.Value)
	case "ip-cidr":
		return ipInCIDR(host, rule.Value)
	case "match":
		return true
	}
	return false
}

func routeRuleText(rule routeSimRule, host string) string {
	switch rule.Kind {
	case "domain":
		return "DOMAIN," + rule.Value + "," + rule.Outbound
	case "domain-suffix":
		return "DOMAIN-SUFFIX," + rule.Value + "," + rule.Outbound
	case "domain-keyword":
		return "DOMAIN-KEYWORD," + rule.Value + "," + rule.Outbound
	case "ip-cidr":
		return "IP-CIDR," + rule.Value + "," + rule.Outbound
	case "match":
		return "MATCH," + rule.Outbound
	}
	return rule.Kind + "," + rule.Value + "," + rule.Outbound
}

func routeActionForOutbound(out string) string {
	switch strings.ToUpper(strings.TrimSpace(out)) {
	case "DIRECT", "直连":
		return "direct"
	case "REJECT", "BLOCK", "拒绝":
		return "reject"
	default:
		return "proxy"
	}
}

func normalizeRouteOutbound(raw, fallback string) string {
	v := strings.TrimSpace(raw)
	switch strings.ToUpper(v) {
	case "DIRECT", "直连":
		return "DIRECT"
	case "REJECT", "BLOCK", "拒绝":
		return "REJECT"
	case "PROXY", "代理":
		return "PROXY"
	}
	if v != "" {
		return v
	}
	if fallback != "" {
		return fallback
	}
	return "PROXY"
}

func strFieldProbe(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func strSliceProbe(m map[string]any, key string) []string {
	switch arr := m[key].(type) {
	case []string:
		out := make([]string, 0, len(arr))
		for _, s := range arr {
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(arr))
		for _, it := range arr {
			if s, ok := it.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func firstNonEmptyProbe(a, b []string) []string {
	if len(a) > 0 {
		return a
	}
	return b
}

// ipInCIDR reports whether host is an IP literal inside the given CIDR. Domain
// hosts and unresolvable/remote ruleset values never match.
func ipInCIDR(host, cidr string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return false
	}
	prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil {
		return false
	}
	return prefix.Contains(addr)
}

// ---- IP sharing / risk ----------------------------------------------------

// ipRiskLookupBaseURL, when non-empty, points at an external IP-reputation API
// that returns {riskScore, ipType} JSON. Empty means risk is derived from the
// hosting/proxy/mobile flags reported by lookupGeoInfoE.
var ipRiskLookupBaseURL = ""

// sharingRiskCache caches derived risk payloads for one hour.
var (
	sharingRiskMu    sync.Mutex
	sharingRiskCache = map[string]sharingRiskEntry{}
)

type sharingRiskEntry struct {
	payload   map[string]any
	expiresAt time.Time
}

const sharingRiskTTL = time.Hour

func sharingRiskCacheGet(ip string, now time.Time) (map[string]any, bool) {
	sharingRiskMu.Lock()
	defer sharingRiskMu.Unlock()
	e, ok := sharingRiskCache[ip]
	if !ok {
		return nil, false
	}
	if !now.Before(e.expiresAt) {
		delete(sharingRiskCache, ip)
		return nil, false
	}
	return e.payload, true
}

func sharingRiskCachePut(ip string, payload map[string]any, now time.Time) {
	sharingRiskMu.Lock()
	defer sharingRiskMu.Unlock()
	sharingRiskCache[ip] = sharingRiskEntry{payload: payload, expiresAt: now.Add(sharingRiskTTL)}
}

func resetSharingRiskCache() {
	sharingRiskMu.Lock()
	sharingRiskCache = map[string]sharingRiskEntry{}
	sharingRiskMu.Unlock()
}

// knownHostingOwners is a coarse set of cloud/IDC ASN-owner keywords used to
// classify an IP when the upstream lookup omits explicit hosting flags.
var knownHostingOwners = []string{
	"amazon", "aws", "google cloud", "microsoft", "azure", "digitalocean",
	"linode", "akamai", "vultr", "hetzner", "ovh", "oracle", "alibaba",
	"tencent", "cloudflare", "choopa", "leaseweb", "contabo", "bandwagon",
	"hostinger", "scaleway", "upcloud",
}

func looksLikeHostingOwner(owner string) bool {
	lower := strings.ToLower(owner)
	for _, kw := range knownHostingOwners {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// assessIPSharing returns real IP risk/type info for an address. On any lookup
// failure it returns status "unknown" with an error string — it never invents a
// clean/15/IDC verdict.
func assessIPSharing(ip string) map[string]any {
	ip = strings.TrimSpace(ip)
	now := time.Now()
	if ip == "" {
		return map[string]any{
			"ip":      ip,
			"status":  "unknown",
			"error":   "missing ip",
			"risk":    map[string]any{"tier": "unknown", "percent": nil},
			"ipTypes": []string{},
		}
	}
	if cached, ok := sharingRiskCacheGet(ip, now); ok {
		return cached
	}

	payload := map[string]any{
		"ip":      ip,
		"status":  "unknown",
		"error":   "",
		"risk":    map[string]any{"tier": "unknown", "percent": nil},
		"ipTypes": []string{},
	}

	// Preferred path: an explicit IP-reputation endpoint.
	if ipRiskLookupBaseURL != "" {
		if scored, err := queryIPRiskEndpoint(ip); err == nil {
			sharingRiskCachePut(ip, scored, now)
			return scored
		}
	}

	geo, err := lookupGeoInfoE(ip)
	if err != nil {
		payload["error"] = err.Error()
		return payload
	}

	ipTypes := []string{}
	score := 0
	reasons := []string{}

	isHosting := geo.Hosting || looksLikeHostingOwner(geo.ASNOwner)
	switch {
	case isHosting:
		ipTypes = append(ipTypes, "IDC")
		score += 35
		reasons = append(reasons, "hosting/datacenter ASN")
	case geo.Mobile:
		ipTypes = append(ipTypes, "MOBILE")
		score += 5
		reasons = append(reasons, "mobile carrier ASN")
	default:
		ipTypes = append(ipTypes, "ISP")
		score += 15
		reasons = append(reasons, "consumer ISP ASN")
	}
	if geo.Proxy {
		ipTypes = append(ipTypes, "PROXY")
		score += 40
		reasons = append(reasons, "upstream reports proxy/VPN exit")
	}
	if isCloudflareSharedExitIP(ip) {
		ipTypes = append(ipTypes, "CDN")
		score += 20
		reasons = append(reasons, "Cloudflare shared exit prefix")
	}
	if score > 100 {
		score = 100
	}

	tier := "clean"
	switch {
	case score >= 75:
		tier = "high"
	case score >= 50:
		tier = "medium"
	case score >= 25:
		tier = "low"
	}

	payload["status"] = "ok"
	payload["risk"] = map[string]any{"tier": tier, "percent": score}
	payload["ipTypes"] = ipTypes
	payload["reasons"] = reasons
	payload["country"] = geo.Country
	payload["city"] = geo.City
	payload["asn"] = geo.ASN
	payload["asnOwner"] = geo.ASNOwner
	sharingRiskCachePut(ip, payload, now)
	return payload
}

// queryIPRiskEndpoint calls an external reputation API (when configured).
func queryIPRiskEndpoint(ip string) (map[string]any, error) {
	u := strings.TrimRight(ipRiskLookupBaseURL, "/") + "/" + url.PathEscape(ip)
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", unlockPlatformUA)
	resp, err := newProbeClient(4 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ip risk endpoint http %d", resp.StatusCode)
	}
	var data struct {
		RiskScore *int     `json:"riskScore"`
		IPType    string   `json:"ipType"`
		IPTypes   []string `json:"ipTypes"`
		Tier      string   `json:"tier"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<10)).Decode(&data); err != nil {
		return nil, err
	}
	if data.RiskScore == nil {
		return nil, errors.New("ip risk endpoint returned no riskScore")
	}
	types := data.IPTypes
	if len(types) == 0 && data.IPType != "" {
		types = []string{data.IPType}
	}
	tier := data.Tier
	if tier == "" {
		switch {
		case *data.RiskScore >= 75:
			tier = "high"
		case *data.RiskScore >= 50:
			tier = "medium"
		case *data.RiskScore >= 25:
			tier = "low"
		default:
			tier = "clean"
		}
	}
	return map[string]any{
		"ip":      ip,
		"status":  "ok",
		"error":   "",
		"risk":    map[string]any{"tier": tier, "percent": *data.RiskScore},
		"ipTypes": types,
	}, nil
}

// ---- Business preference summary ------------------------------------------

// businessPreferenceGroups maps a preference group ID to the unlock platforms
// that must be usable for it, plus whether AI reachability is required.
type businessPreferenceGroup struct {
	ID        string
	Name      string
	Platforms []string
	NeedsAI   bool
}

var businessPreferenceGroups = []businessPreferenceGroup{
	{ID: "ai", Name: "AI 服务", Platforms: []string{"chatgpt", "claude", "gemini"}, NeedsAI: true},
	{ID: "streaming", Name: "流媒体", Platforms: []string{"netflix", "disney", "tiktok"}},
	{ID: "dev", Name: "开发/Copilot", Platforms: []string{"copilot", "grok"}},
}

// BuildBusinessPreferenceStatus summarises, per preference group, how many nodes
// are usable based on real node latency, AI filter results and the unlock ledger.
func (m *Manager) BuildBusinessPreferenceStatus() map[string]any {
	nodes, _ := m.store.ListNodes(true)
	latency := map[string]int{}
	for _, n := range nodes {
		if n.LatencyMs > 0 {
			latency[n.Tag] = n.LatencyMs
		}
	}

	m.aiFilter.mu.Lock()
	aiResults := append([]AINodeResult(nil), m.aiFilter.results...)
	m.aiFilter.mu.Unlock()
	aiOK := map[string]bool{}
	for _, r := range aiResults {
		aiOK[r.Tag] = r.Gemini && r.Antigravity
	}

	ledger := m.unlockLedger()
	records := ledger.All()
	byTag := map[string]NodeUnlockRecord{}
	for _, rec := range records {
		byTag[rec.NodeTag] = rec
	}

	// If the AI filter has not run, fall back to latency-only eligibility.
	hasAIData := len(aiResults) > 0

	groups := make([]map[string]any, 0, len(businessPreferenceGroups))
	for _, g := range businessPreferenceGroups {
		available := 0
		recommended := ""
		bestLatency := 0
		candidates := []string{}

		for _, n := range nodes {
			if lat := latency[n.Tag]; lat <= 0 {
				continue
			}
			if g.NeedsAI && hasAIData && !aiOK[n.Tag] {
				continue
			}
			rec, hasRec := byTag[n.Tag]
			if len(g.Platforms) > 0 {
				if !hasRec {
					continue
				}
				if !recordUnlocksAll(rec, g.Platforms) {
					continue
				}
			}
			available++
			candidates = append(candidates, n.Tag)
			lat := latency[n.Tag]
			if recommended == "" || lat < bestLatency {
				recommended = n.Tag
				bestLatency = lat
			}
		}
		sort.Strings(candidates)

		state := "waiting"
		if available >= 2 {
			state = "running"
		} else if available == 1 {
			state = "no_backup"
		}

		groups = append(groups, map[string]any{
			"id":            g.ID,
			"name":          g.Name,
			"state":         state,
			"lane":          recommended,
			"reliability":   0,
			"performance":   0,
			"recentEvents":  []any{},
			"platforms":     g.Platforms,
			"available":     available,
			"recommended":   recommended,
			"recommendedMs": bestLatency,
			"candidates":    candidates,
		})
	}

	return map[string]any{
		"groups":             groups,
		"windowMinutes":      15,
		"reliability":        0,
		"performance":        0,
		"totalNodes":         len(nodes),
		"unlockCheckedNodes": len(records),
		"aiFilterResults":    len(aiResults),
		"updatedAt":          time.Now().UTC().Format(time.RFC3339),
	}
}

// recordUnlocksAll reports whether a node record shows every platform unlocked.
func recordUnlocksAll(rec NodeUnlockRecord, platforms []string) bool {
	if len(platforms) == 0 {
		return true
	}
	status := map[string]string{}
	for _, r := range rec.Results {
		status[strings.ToLower(r.Platform)] = r.Status
	}
	for _, p := range platforms {
		if status[strings.ToLower(p)] != UnlockStatusUnlocked {
			return false
		}
	}
	return true
}
