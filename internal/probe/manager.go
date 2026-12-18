package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jbox/internal/storage"
)

// ControllerConfigFunc returns the active Clash API address and secret.
type ControllerConfigFunc func() (addr, secret string)

// Manager handles node latency probing, quality scoring, and failover state.
type Manager struct {
	store      *storage.Store
	ctrlConfig ControllerConfigFunc
	client     *http.Client

	mu              sync.RWMutex
	last            string
	activeTag       string
	failCounts      map[string]int
	latencyVer      atomic.Int64
	aiFilter        aiFilterState
	onGroupsUpdated func()
	onAutoRestart   func()
	siteClientMu    sync.Mutex
	siteClient      *http.Client
	siteClientPort  int

	// Unlock engine state (see unlock.go). Lazily initialised so a zero-value
	// Manager still works in tests.
	unlockLedgerOnce sync.Once
	unlockLedgerInst *UnlockLedger
	unlockSchedOnce  sync.Once
	unlockSchedInst  *unlockScheduler
	laneGateOnce     sync.Once
	laneGateInst     *probeGate

	// unlockNodeProbeFn, when set (tests), replaces the real per-node proxied
	// platform probing.
	unlockNodeProbeFn func(ctx context.Context, workerID int, node storage.Node, platforms []string) []UnlockResult
}

// probeHTTPTransport is shared by all probe HTTP clients so connections are
// pooled and closed instead of leaking a fresh Transport per request.
var probeHTTPTransport = &http.Transport{
	MaxIdleConns:        100,
	MaxIdleConnsPerHost: 16,
	IdleConnTimeout:     90 * time.Second,
}

func newProbeClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: probeHTTPTransport}
}

// SetOnGroupsUpdated registers a callback invoked after AI-filtered groups are persisted.
func (m *Manager) SetOnGroupsUpdated(fn func()) {
	m.mu.Lock()
	m.onGroupsUpdated = fn
	m.mu.Unlock()
}

// SetOnAutoRestart registers a callback to restart the core after AI-filtered groups update.
func (m *Manager) SetOnAutoRestart(fn func()) {
	m.mu.Lock()
	m.onAutoRestart = fn
	m.mu.Unlock()
}

func (m *Manager) getOnGroupsUpdated() func() {
	m.mu.RLock()
	fn := m.onGroupsUpdated
	m.mu.RUnlock()
	return fn
}

func (m *Manager) getOnAutoRestart() func() {
	m.mu.RLock()
	fn := m.onAutoRestart
	m.mu.RUnlock()
	return fn
}

// NewManager creates a probe Manager.
func NewManager(store *storage.Store, ctrlConfig ControllerConfigFunc) *Manager {
	m := &Manager{
		store:      store,
		ctrlConfig: ctrlConfig,
		client:     newProbeClient(8 * time.Second),
		failCounts: make(map[string]int),
	}
	m.latencyVer.Store(1)
	return m
}

// LatencyVersion returns the monotonically increasing latency history version.
func (m *Manager) LatencyVersion() int64 {
	v := m.latencyVer.Load()
	if v <= 0 {
		return 1
	}
	return v
}

// BumpLatencyVersion increments the latency history version.
func (m *Manager) BumpLatencyVersion() int64 {
	return m.latencyVer.Add(1)
}

// RecordExternalDelays persists delay results measured via Clash API /delay endpoints.
func (m *Manager) RecordExternalDelays(delays map[string]int) {
	if len(delays) == 0 || m.store == nil {
		return
	}
	for tag, ms := range delays {
		if tag == "" {
			continue
		}
		if ms < 0 {
			ms = 0
		}
		score := computeScore(ms)
		_ = m.store.UpdateNodeMetrics(tag, ms, score)
		_ = m.store.RecordLatencySample(tag, ms, score)
	}
	m.BumpLatencyVersion()
}

// StartFailoverLoop periodically evaluates node health and switches the primary selector if needed.
func (m *Manager) StartFailoverLoop(ctx context.Context) {
	ticker := time.NewTicker(180 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.runProbeOnce(false)
		}
	}
}

func (m *Manager) runProbeOnce(forceTCPFallback bool) []map[string]any {
	nodes, err := m.store.ListNodes(true)
	if err != nil {
		nodes = nil
	}
	nodes = append(nodes, m.listEnabledChainNodes()...)
	if len(nodes) == 0 {
		return []map[string]any{}
	}
	return m.probeNodes(nodes, forceTCPFallback)
}

func (m *Manager) probeGroupDelays(addr, secret string) (map[string]int, bool) {
	u := fmt.Sprintf(
		"http://%s/group/AUTO/delay?timeout=3500&url=%s",
		addr,
		url.QueryEscape("http://www.gstatic.com/generate_204"),
	)
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, false
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := newProbeClient(45 * time.Second).Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var delays map[string]int
	if json.NewDecoder(resp.Body).Decode(&delays) != nil || len(delays) == 0 {
		return nil, false
	}
	return delays, true
}

func (m *Manager) probeNodes(nodes []storage.Node, forceTCPFallback bool) []map[string]any {
	if len(nodes) == 0 {
		return []map[string]any{}
	}

	var batchDelays map[string]int
	batchOK := false
	if !forceTCPFallback && m.ctrlConfig != nil && len(nodes) > 100 {
		if addr, secret := m.ctrlConfig(); addr != "" {
			batchDelays, batchOK = m.probeGroupDelays(addr, secret)
		}
	}

	results := make([]map[string]any, len(nodes))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 24)

	for i, n := range nodes {
		wg.Add(1)
		go func(idx int, node storage.Node) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			var ms int
			var method string
			if batchOK {
				if d, ok := batchDelays[node.Tag]; ok && d > 0 {
					ms = d
					method = "clash-group"
				} else if node.Protocol == "chain" {
					ms, method = m.measureNode(node, forceTCPFallback)
				} else {
					ms = -1
					method = "clash-group"
				}
			} else {
				ms, method = m.measureNode(node, forceTCPFallback)
			}

			failCount := 0
			m.mu.Lock()
			if ms > 0 {
				m.failCounts[node.Tag] = 0
			} else {
				m.failCounts[node.Tag]++
				failCount = m.failCounts[node.Tag]
				// A failed probe must never reuse the previous latency as if
				// this probe had succeeded; record the failure instead.
				ms = 0
			}
			m.mu.Unlock()

			score := computeScore(ms)
			_ = m.store.UpdateNodeMetrics(node.Tag, ms, score)
			_ = m.store.RecordLatencySample(node.Tag, ms, score)
			results[idx] = map[string]any{
				"tag":       node.Tag,
				"latencyMs": ms,
				"score":     score,
				"method":    method,
				"ok":        ms > 0,
				"failCount": failCount,
			}
		}(i, n)
	}
	wg.Wait()

	// Pick best node and update activeTag
	bestTag := ""
	bestScore := -1.0
	for _, r := range results {
		sc, _ := r["score"].(float64)
		tg, _ := r["tag"].(string)
		if sc > bestScore {
			bestScore = sc
			bestTag = tg
		}
	}

	m.mu.Lock()
	m.last = time.Now().UTC().Format(time.RFC3339)
	if bestTag != "" && bestScore > 0 {
		m.activeTag = bestTag
	}
	m.mu.Unlock()
	m.BumpLatencyVersion()

	if bestTag != "" && bestScore > 0 {
		m.trySwitchSelector(bestTag)
	}
	return results
}

func (m *Manager) measureNodeWithURL(tag, customURL, expected string, timeoutMs int) (int, string) {
	if m.ctrlConfig != nil {
		addr, secret := m.ctrlConfig()
		if addr != "" {
			if timeoutMs <= 0 {
				timeoutMs = 5000
			}
			tagsToTry := []string{tag}
			defaultURL := customURL
			if defaultURL == "" {
				defaultURL = "http://www.gstatic.com/generate_204"
			}
			testURLs := []string{defaultURL}
			if strings.EqualFold(tag, "DIRECT") || tag == "直连" {
				tagsToTry = []string{"DIRECT", "direct"}
				testURLs = []string{
					defaultURL,
					"http://www.gstatic.com/generate_204",
					"http://connectivitycheck.platform.hicloud.com/generate_204",
				}
			}
			seenURL := map[string]bool{}
			for _, tryTag := range tagsToTry {
				for _, testURL := range testURLs {
					if testURL == "" || seenURL[tryTag+"|"+testURL] {
						continue
					}
					seenURL[tryTag+"|"+testURL] = true
					u := fmt.Sprintf(
						"http://%s/proxies/%s/delay?timeout=%d&url=%s",
						addr,
						url.PathEscape(tryTag),
						timeoutMs,
						url.QueryEscape(testURL),
					)
					if expected != "" {
						u += "&expected=" + url.QueryEscape(expected)
					}
					req, err := http.NewRequest(http.MethodGet, u, nil)
					if err != nil {
						continue
					}
					if secret != "" {
						req.Header.Set("Authorization", "Bearer "+secret)
					}
					resp, err := m.client.Do(req)
					if err != nil {
						continue
					}
					var body struct {
						Delay int `json:"delay"`
					}
					ok := resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&body) == nil && body.Delay > 0
					_ = resp.Body.Close()
					if ok {
						return body.Delay, "clash-api"
					}
				}
			}
			return -1, "clash-api"
		}
	}
	return -1, "clash-api"
}

func (m *Manager) measureNode(node storage.Node, tcpOnly bool) (int, string) {
	if !tcpOnly && m.ctrlConfig != nil {
		if addr, _ := m.ctrlConfig(); addr != "" {
			return m.measureNodeWithURL(node.Tag, "", "", 5000)
		}
	}
	return tcpPing(node.Server, node.Port, 3*time.Second), "tcp"
}

func (m *Manager) trySwitchSelector(tag string) {
	if m.ctrlConfig == nil {
		return
	}
	addr, secret := m.ctrlConfig()
	if addr == "" {
		return
	}
	payload, _ := json.Marshal(map[string]string{"name": tag})
	for _, group := range []string{"proxy", "PROXY"} {
		req, err := http.NewRequest(http.MethodPut, fmt.Sprintf("http://%s/proxies/%s", addr, group), bytes.NewReader(payload))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		resp, err := m.client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode < 300 {
				return
			}
		}
	}
}

// HandleNodesLatency serves POST /api/jbox/nodes/latency.
func (m *Manager) HandleNodesLatency(w http.ResponseWriter, r *http.Request) {
	type latencyJob struct {
		Tag      string `json:"tag"`
		URL      string `json:"url"`
		Expected string `json:"expected"`
		Record   *bool  `json:"record"`
	}
	var req struct {
		Jobs      []latencyJob `json:"jobs"`
		TimeoutMs int          `json:"timeoutMs"`
		Progress  bool         `json:"progress"`
		Nodes     []string     `json:"nodes"`
		Names     []string     `json:"names"`
		Node      string       `json:"node"`
		Group     string       `json:"group"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	if len(req.Jobs) > 0 {
		useNDJSON := req.Progress || strings.Contains(r.Header.Get("Accept"), "application/x-ndjson")
		var flusher http.Flusher
		var writeMu sync.Mutex
		if useNDJSON {
			w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			flusher, _ = w.(http.Flusher)
		}

		timeoutMs := req.TimeoutMs
		if timeoutMs <= 0 {
			timeoutMs = 5000
		}
		out := make([]map[string]any, len(req.Jobs))
		histMap := map[string][]map[string]any{}
		var histMu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 24)
		nowISO := time.Now().UTC().Format(time.RFC3339)

		for i, job := range req.Jobs {
			wg.Add(1)
			go func(idx int, j latencyJob) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				ms, method := m.measureNodeWithURL(j.Tag, j.URL, j.Expected, timeoutMs)
				if ms < 0 {
					ms = 0
				}
				ok := ms > 0
				score := computeScore(ms)
				shouldRecord := j.Record == nil || *j.Record
				if shouldRecord && j.Tag != "" {
					if m.store != nil {
						_ = m.store.UpdateNodeMetrics(j.Tag, ms, score)
						_ = m.store.RecordLatencySample(j.Tag, ms, score)
					}
					histMu.Lock()
					uStr := j.URL
					if uStr == "" {
						uStr = "http://www.gstatic.com/generate_204"
					}
					histMap[j.Tag] = append(histMap[j.Tag], map[string]any{
						"time":     nowISO,
						"delay":    ms,
						"url":      uStr,
						"expected": j.Expected,
						"node":     j.Tag,
					})
					histMu.Unlock()
				}
				reason := ""
				if !ok {
					reason = "connect_failed"
				}
				out[idx] = map[string]any{
					"ok":        ok,
					"name":      j.Tag,
					"tag":       j.Tag,
					"node":      j.Tag,
					"delay":     ms,
					"latencyMs": ms,
					"score":     score,
					"method":    method,
					"reason":    reason,
				}
				if useNDJSON {
					writeMu.Lock()
					line, _ := json.Marshal(map[string]any{"done": []int{idx}})
					_, _ = w.Write(append(line, '\n'))
					if flusher != nil {
						flusher.Flush()
					}
					writeMu.Unlock()
				}
			}(i, job)
		}
		wg.Wait()
		m.BumpLatencyVersion()

		fullHistory, _ := m.buildLatencyHistoryMap("")
		for k, v := range histMap {
			if len(fullHistory[k]) == 0 {
				fullHistory[k] = v
			}
		}
		payload := map[string]any{
			"results": out,
			"history": fullHistory,
		}
		if useNDJSON {
			line, _ := json.Marshal(payload)
			_, _ = w.Write(append(line, '\n'))
			if flusher != nil {
				flusher.Flush()
			}
			return
		}
		writeJSON(w, http.StatusOK, payload)
		return
	}
	filter := map[string]bool{}
	for _, n := range req.Nodes {
		if n != "" {
			filter[n] = true
		}
	}
	for _, n := range req.Names {
		if n != "" {
			filter[n] = true
		}
	}
	if req.Node != "" {
		filter[req.Node] = true
	}

	allNodes, _ := m.store.ListNodes(true)
	var targetNodes []storage.Node
	if len(filter) > 0 {
		seen := map[string]bool{}
		for _, n := range allNodes {
			if filter[n.Tag] {
				targetNodes = append(targetNodes, n)
				seen[n.Tag] = true
			}
		}
		for tag := range filter {
			if !seen[tag] {
				targetNodes = append(targetNodes, storage.Node{Tag: tag})
			}
		}
	} else {
		targetNodes = append(allNodes, m.listEnabledChainNodes()...)
	}

	results := m.probeNodes(targetNodes, false)
	out := make([]map[string]any, 0, len(results))
	for _, res := range results {
		tag, _ := res["tag"].(string)
		if len(filter) > 0 && !filter[tag] {
			continue
		}
		latMs, _ := res["latencyMs"].(int)
		score, _ := res["score"].(float64)
		method, _ := res["method"].(string)
		ok := latMs > 0
		reason := ""
		if !ok {
			reason = "connect_failed"
		}
		out = append(out, map[string]any{
			"ok":        ok,
			"name":      tag,
			"tag":       tag,
			"node":      tag,
			"delay":     latMs,
			"latencyMs": latMs,
			"score":     score,
			"method":    method,
			"reason":    reason,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out})
}

func nodeRegionLabel(n storage.Node) string {
	for _, k := range []string{"region", "country", "countryCode"} {
		if v, ok := n.Extra[k].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// HandleNodeQuality serves GET /api/jbox/node-quality and /api/jbox/node-quality/scores.
func (m *Manager) HandleNodeQuality(w http.ResponseWriter, r *http.Request) {
	nodes, err := m.store.ListNodes(true)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	subs, _ := m.store.ListSubscriptions()
	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].QualityScore > nodes[j].QualityScore
	})
	m.mu.RLock()
	last := m.last
	m.mu.RUnlock()

	sampleSummaries := make(map[string]nodeSampleSummary, len(nodes))
	for _, n := range nodes {
		if _, ok := sampleSummaries[n.Tag]; !ok {
			sampleSummaries[n.Tag] = m.summarizeNodeSamples(n.Tag, 50)
		}
	}

	detailsID := r.URL.Query().Get("details")
	subSummaries := make([]map[string]any, 0, len(subs))
	for _, s := range subs {
		var total, up, down, unknown int
		var sumLat, sumScore, sumJitter float64
		var subNodes []map[string]any
		nowMs := time.Now().UnixMilli()
		for _, n := range nodes {
			if n.SubID != s.ID {
				continue
			}
			total++
			sum := sampleSummaries[n.Tag]
			state := "unknown"
			availNode := 0.0
			if n.LatencyMs > 0 {
				up++
				sumLat += float64(n.LatencyMs)
				sumScore += n.QualityScore
				sumJitter += sum.JitterMs
				state = "healthy"
				if sum.Checks > 0 {
					availNode = float64(sum.Up) * 100 / float64(sum.Checks)
				} else {
					availNode = 100.0
				}
			} else if n.LatencyMs < 0 {
				down++
				state = "down"
			} else {
				unknown++
			}
			if detailsID == s.ID {
				subNodes = append(subNodes, map[string]any{
					"activeMs":       0,
					"availability":   availNode,
					"checks":         sum.Checks,
					"down":           0,
					"download":       0.0,
					"downloadAt":     0,
					"downloadFailed": false,
					"downloadStale":  false,
					"firstAt":        sum.FirstAt,
					"inactive":       false,
					"jitter":         math.Round(sum.JitterMs*100) / 100,
					"lastAt":         sum.LastAt,
					"latency":        n.LatencyMs,
					"lowerBound":     false,
					"protocol":       n.Protocol,
					"provisional":    sum.Checks == 0,
					"region":         nodeRegionLabel(n),
					"score":          math.Round(n.QualityScore),
					"scoreAt":        sum.LastAt,
					"scoreStale":     false,
					"state":          state,
					"tag":            n.Tag,
					"up":             0,
					"upload":         nil,
				})
			}
		}
		avgLat := 0.0
		avgScore := 0.0
		avgJitter := 0.0
		if up > 0 {
			avgLat = math.Round(sumLat / float64(up))
			avgScore = math.Round(sumScore / float64(up))
			avgJitter = math.Round(sumJitter/float64(up)*100) / 100
		}
		avail := 0.0
		cov := 0.0
		if total > 0 {
			avail = float64(up) * 100 / float64(total)
			cov = float64(up) / float64(total)
		}
		grade := "good"
		if avgScore < 60 {
			grade = "fair"
		}
		entry := map[string]any{
			"id":             s.ID,
			"name":           s.Name,
			"enabled":        s.Enabled,
			"mode":           "subscription",
			"total":          total,
			"up":             up,
			"down":           down,
			"unknown":        unknown,
			"usable":         up,
			"assessed":       up,
			"availability":   avail,
			"coverage":       cov,
			"score":          avgScore,
			"scoreAt":        nowMs,
			"scoreStale":     false,
			"grade":          grade,
			"latency":        avgLat,
			"jitter":         avgJitter,
			"checks":         up,
			"failed":         down,
			"download":       0.0,
			"upload":         nil,
			"activeMs":       0,
			"bandwidthCheck": false,
			"bandwidthCount": 0,
			"provisional":    false,
		}
		if detailsID == s.ID {
			if subNodes == nil {
				subNodes = []map[string]any{}
			}
			entry["nodePage"] = 1
			entry["nodePageSize"] = len(subNodes)
			entry["nodes"] = subNodes
		}
		subSummaries = append(subSummaries, entry)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"at":            time.Now().UnixMilli(),
		"page":          1,
		"pageSize":      50,
		"periodHours":   24,
		"windowHours":   24,
		"total":         len(subs),
		"nodes":         nodes,
		"scores":        nodes,
		"subscriptions": subSummaries,
		"updatedAt":     last,
	})
}

// HandleNodeQualityScores serves GET /api/jbox/node-quality/scores.
func (m *Manager) HandleNodeQualityScores(w http.ResponseWriter, r *http.Request) {
	nodes, _ := m.store.ListNodes(true)
	scoresMap := make(map[string]map[string]any, len(nodes))
	for _, n := range nodes {
		state := "unknown"
		var sc any
		if n.LatencyMs > 0 {
			state = "up"
			sc = math.Round(n.QualityScore)
		}
		scoresMap[n.Tag] = map[string]any{
			"score":          sc,
			"state":          state,
			"provisional":    false,
			"scoreStale":     false,
			"downloadFailed": false,
		}
	}
	for _, cn := range m.listEnabledChainNodes() {
		if _, exists := scoresMap[cn.Tag]; exists {
			continue
		}
		state := "unknown"
		var sc any
		if samples, err := m.store.ListLatencySamples(cn.Tag, 1); err == nil && len(samples) > 0 && samples[0].LatencyMs > 0 {
			state = "up"
			sc = math.Round(samples[0].Score)
		}
		scoresMap[cn.Tag] = map[string]any{
			"score":          sc,
			"state":          state,
			"provisional":    false,
			"scoreStale":     false,
			"downloadFailed": false,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"at":     time.Now().UnixMilli(),
		"scores": scoresMap,
	})
}

// HandleFailoverStatus serves GET /api/jbox/failover/status.
func (m *Manager) HandleFailoverStatus(w http.ResponseWriter, r *http.Request) {
	nodes, _ := m.store.ListNodes(true)
	best := ""
	bestScore := -1.0
	for _, n := range nodes {
		if n.QualityScore > bestScore {
			bestScore = n.QualityScore
			best = n.Tag
		}
	}
	m.mu.RLock()
	last := m.last
	active := m.activeTag
	m.mu.RUnlock()
	if active != "" {
		best = active
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":   true,
		"running":   true,
		"activeTag": best,
		"bestScore": bestScore,
		"checkedAt": last,
		"groups":    []any{},
		"lastError": "",
		"paused":    "",
		"version":   time.Now().UTC().Format(time.RFC3339Nano),
		"probes": map[string]any{
			"background":       0,
			"backlogMs":        0,
			"critical":         0,
			"demandPerSec":     0.1,
			"interactive":      0,
			"limit":            4,
			"running":          0,
			"throughputPerSec": nil,
		},
	})
}

// HandleFailoverRefresh serves POST /api/jbox/failover/refresh and /recheck.
func (m *Manager) HandleFailoverRefresh(w http.ResponseWriter, r *http.Request) {
	m.HandleNodesLatency(w, r)
}

func tcpPing(host string, port int, timeout time.Duration) int {
	start := time.Now()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprintf("%d", port)), timeout)
	if err != nil {
		return -1
	}
	_ = conn.Close()
	ms := int(time.Since(start).Milliseconds())
	if ms < 1 {
		ms = 1
	}
	return ms
}

// latencyTierScore maps a positive latency to a nonlinear 0..100 quality score.
// Tiers are piecewise linear and continuous:
//   - <80ms:   95..100
//   - 80-200ms: 95..75
//   - 200-500ms: 75..40
//   - >500ms: decays linearly from 40 to 0 at 2000ms
func latencyTierScore(latencyMs int) float64 {
	if latencyMs <= 0 {
		return 0
	}
	ms := float64(latencyMs)
	switch {
	case ms < 80:
		return 95 + 5*(1-ms/80)
	case ms <= 200:
		return 95 - 20*(ms-80)/120
	case ms <= 500:
		return 75 - 35*(ms-200)/300
	case ms < 2000:
		return 40 * (1 - (ms-500)/1500)
	default:
		return 0
	}
}

// computeScore scores a probe using a nonlinear latency curve, optional
// availability (successRate 0..1, default 1) and jitter penalty in ms
// (default 0). Score is clamped to 0..100.
func computeScore(latencyMs int, metrics ...float64) float64 {
	if latencyMs <= 0 {
		return 0
	}
	successRate := 1.0
	jitterMs := 0.0
	if len(metrics) > 0 {
		successRate = metrics[0]
	}
	if len(metrics) > 1 {
		jitterMs = metrics[1]
	}
	if successRate > 1 {
		successRate /= 100
	}
	if successRate < 0 {
		successRate = 0
	}
	if jitterMs < 0 {
		jitterMs = 0
	}
	score := latencyTierScore(latencyMs)
	score -= jitterMs * 0.05
	score *= successRate
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return score
}

type nodeSampleSummary struct {
	Checks   int
	Up       int
	JitterMs float64
	FirstAt  int64
	LastAt   int64
}

func parseSampleTime(raw string) int64 {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UnixMilli()
	}
	if t, err := time.Parse("2006-01-02 15:04:05", raw); err == nil {
		return t.UnixMilli()
	}
	return 0
}

// summarizeNodeSamples derives checks, success and jitter from real stored samples.
func (m *Manager) summarizeNodeSamples(tag string, limit int) nodeSampleSummary {
	var sum nodeSampleSummary
	if m == nil || m.store == nil || tag == "" {
		return sum
	}
	samples, err := m.store.ListLatencySamples(tag, limit)
	if err != nil || len(samples) == 0 {
		return sum
	}
	sum.Checks = len(samples)
	lats := make([]int, 0, len(samples))
	for _, s := range samples {
		at := parseSampleTime(s.SampledAt)
		if at > 0 {
			if sum.FirstAt == 0 || at < sum.FirstAt {
				sum.FirstAt = at
			}
			if at > sum.LastAt {
				sum.LastAt = at
			}
		}
		if s.LatencyMs > 0 {
			sum.Up++
			lats = append(lats, s.LatencyMs)
		}
	}
	if len(lats) >= 2 {
		var total float64
		for i := 1; i < len(lats); i++ {
			d := lats[i] - lats[i-1]
			if d < 0 {
				d = -d
			}
			total += float64(d)
		}
		sum.JitterMs = total / float64(len(lats)-1)
	}
	return sum
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
