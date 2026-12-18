package probe

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"jbox/internal/storage"
)

type geoInfo struct {
	Country  string
	Region   string
	City     string
	ASN      string
	ASNOwner string
	Proxy    bool
	Hosting  bool
	Mobile   bool
}

type geoCacheEntry struct {
	info      geoInfo
	expiresAt time.Time
	seq       uint64
}

const (
	geoCacheTTL        = time.Hour
	geoCacheMaxEntries = 5000
)

var (
	geoCacheMu  sync.Mutex
	geoCache    = map[string]geoCacheEntry{}
	geoCacheSeq uint64
	// geoLookupBaseURL is overridable in tests.
	geoLookupBaseURL = "http://ip-api.com/json/"
)

func geoCacheGet(ip string, now time.Time) (geoInfo, bool) {
	geoCacheMu.Lock()
	defer geoCacheMu.Unlock()
	entry, ok := geoCache[ip]
	if !ok {
		return geoInfo{}, false
	}
	if !now.Before(entry.expiresAt) {
		delete(geoCache, ip)
		return geoInfo{}, false
	}
	return entry.info, true
}

func geoCachePut(ip string, info geoInfo, now time.Time) {
	geoCacheMu.Lock()
	defer geoCacheMu.Unlock()
	if _, exists := geoCache[ip]; !exists && len(geoCache) >= geoCacheMaxEntries {
		for k, e := range geoCache {
			if !now.Before(e.expiresAt) {
				delete(geoCache, k)
			}
		}
	}
	for {
		if _, exists := geoCache[ip]; exists || len(geoCache) < geoCacheMaxEntries {
			break
		}
		oldestKey := ""
		var oldestExpiry time.Time
		var oldestSeq uint64
		first := true
		for k, e := range geoCache {
			if first || e.expiresAt.Before(oldestExpiry) ||
				(e.expiresAt.Equal(oldestExpiry) && e.seq < oldestSeq) {
				oldestKey = k
				oldestExpiry = e.expiresAt
				oldestSeq = e.seq
				first = false
			}
		}
		if oldestKey == "" {
			break
		}
		delete(geoCache, oldestKey)
	}
	geoCacheSeq++
	geoCache[ip] = geoCacheEntry{info: info, expiresAt: now.Add(geoCacheTTL), seq: geoCacheSeq}
}

func inferCountryFromTag(tag string) string {
	upper := strings.ToUpper(tag)
	patterns := []struct {
		keys []string
		code string
	}{
		{[]string{"US", "USA", "美国", "美國", "LOS ANGELES", "SAN JOSE", "SEATTLE", "NEW YORK"}, "US"},
		{[]string{"HK", "HONG KONG", "HONGKONG", "香港", "深港"}, "HK"},
		{[]string{"JP", "JAPAN", "日本", "东京", "東京", "大阪"}, "JP"},
		{[]string{"SG", "SINGAPORE", "新加坡", "狮城", "獅城"}, "SG"},
		{[]string{"TW", "TAIWAN", "台湾", "台灣", "台北"}, "TW"},
		{[]string{"KR", "KOREA", "韩国", "韓國", "首尔", "首爾"}, "KR"},
		{[]string{"UK", "GB", "BRITAIN", "英国"}, "GB"},
		{[]string{"DE", "GERMANY", "德国", "德國", "法兰克福"}, "DE"},
		{[]string{"FR", "FRANCE", "法国"}, "FR"},
		{[]string{"NL", "NETHERLANDS", "荷兰"}, "NL"},
		{[]string{"CA", "CANADA", "加拿大"}, "CA"},
		{[]string{"AU", "AUSTRALIA", "澳大利亚", "澳洲"}, "AU"},
		{[]string{"CN", "CHINA", "中国", "中國"}, "CN"},
	}
	for _, p := range patterns {
		for _, k := range p.keys {
			if strings.Contains(upper, k) {
				return p.code
			}
		}
	}
	return "US"
}

func resolveHostIPs(host string) (v4 []string, v6 []string, errMsg string) {
	v4 = []string{}
	v6 = []string{}
	if host == "" {
		return v4, v6, "missing server host"
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.To4() != nil {
			v4 = append(v4, ip.String())
		} else {
			v6 = append(v6, ip.String())
		}
		return v4, v6, ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return v4, v6, err.Error()
	}
	for _, ip := range ips {
		if ip.To4() != nil {
			v4 = append(v4, ip.String())
		} else {
			v6 = append(v6, ip.String())
		}
	}
	return v4, v6, ""
}

func lookupGeoInfo(ip, fallbackTag string) geoInfo {
	_ = fallbackTag
	info, _ := lookupGeoInfoE(ip)
	return info
}

// lookupGeoInfoE performs a real geo lookup. On failure it returns an empty
// info value plus the error; it never fabricates an ASN/owner fallback.
func lookupGeoInfoE(ip string) (geoInfo, error) {
	if strings.TrimSpace(ip) == "" {
		return geoInfo{}, fmt.Errorf("missing ip")
	}
	now := time.Now()
	if cached, ok := geoCacheGet(ip, now); ok {
		return cached, nil
	}
	resp, err := newProbeClient(2 * time.Second).Get(
		geoLookupBaseURL + url.PathEscape(ip) +
			"?fields=status,countryCode,regionName,city,as,isp,proxy,hosting,mobile",
	)
	if err != nil {
		return geoInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return geoInfo{}, fmt.Errorf("geo lookup http %d", resp.StatusCode)
	}
	var data struct {
		Status      string `json:"status"`
		CountryCode string `json:"countryCode"`
		RegionName  string `json:"regionName"`
		City        string `json:"city"`
		AS          string `json:"as"`
		ISP         string `json:"isp"`
		Proxy       bool   `json:"proxy"`
		Hosting     bool   `json:"hosting"`
		Mobile      bool   `json:"mobile"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return geoInfo{}, err
	}
	if data.Status != "success" {
		return geoInfo{}, fmt.Errorf("geo lookup status %q", data.Status)
	}
	asn := ""
	owner := data.ISP
	if parts := strings.SplitN(data.AS, " ", 2); len(parts) > 0 {
		asn = parts[0]
		if len(parts) > 1 && owner == "" {
			owner = parts[1]
		}
	}
	info := geoInfo{
		Country:  data.CountryCode,
		Region:   data.RegionName,
		City:     data.City,
		ASN:      asn,
		ASNOwner: owner,
		Proxy:    data.Proxy,
		Hosting:  data.Hosting,
		Mobile:   data.Mobile,
	}
	geoCachePut(ip, info, now)
	return info, nil
}

// exitProbeURL is the proxied endpoint used to discover real exit IP info.
var exitProbeURL = "http://ip-api.com/json/?fields=status,query,countryCode,regionName,city,as,isp"

type exitProbeResult struct {
	IP  string
	Geo geoInfo
}

// probeExitViaProxy performs a real HTTP probe through the local mixed proxy
// port to discover the actual exit IP. It never falls back to entry IP data.
func probeExitViaProxy(ctx context.Context, mixedPort int) (exitProbeResult, error) {
	if mixedPort <= 0 {
		mixedPort = 7890
	}
	pxURL, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", mixedPort))
	if err != nil {
		return exitProbeResult{}, err
	}
	tr := &http.Transport{
		Proxy:             http.ProxyURL(pxURL),
		DisableKeepAlives: true,
	}
	defer tr.CloseIdleConnections()
	cli := &http.Client{Timeout: 6 * time.Second, Transport: tr}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, exitProbeURL, nil)
	if err != nil {
		return exitProbeResult{}, err
	}
	resp, err := cli.Do(req)
	if err != nil {
		return exitProbeResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return exitProbeResult{}, fmt.Errorf("exit probe http %d", resp.StatusCode)
	}
	var data struct {
		Status      string `json:"status"`
		Query       string `json:"query"`
		CountryCode string `json:"countryCode"`
		RegionName  string `json:"regionName"`
		City        string `json:"city"`
		AS          string `json:"as"`
		ISP         string `json:"isp"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&data); err != nil {
		return exitProbeResult{}, err
	}
	if data.Status != "success" || data.Query == "" {
		return exitProbeResult{}, fmt.Errorf("exit probe status %q", data.Status)
	}
	asn := ""
	owner := data.ISP
	if parts := strings.SplitN(data.AS, " ", 2); len(parts) > 0 {
		asn = parts[0]
		if len(parts) > 1 && owner == "" {
			owner = parts[1]
		}
	}
	return exitProbeResult{
		IP: data.Query,
		Geo: geoInfo{
			Country:  data.CountryCode,
			Region:   data.RegionName,
			City:     data.City,
			ASN:      asn,
			ASNOwner: owner,
		},
	}, nil
}

// HandleNodeInfo serves /api/jbox/node-info/{tag}, /exit, /entry-country, and /sharing/{ip}.
func (m *Manager) HandleNodeInfo(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	rest := strings.TrimPrefix(path, "/api/jbox/node-info/")

	if strings.HasPrefix(rest, "sharing/") {
		ip := strings.TrimPrefix(rest, "sharing/")
		writeJSON(w, http.StatusOK, assessIPSharing(ip))
		return
	}

	tag := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(rest, "/exit"), "/entry-country"), "/unlock")

	nodes, _ := m.store.ListNodes(false)
	var server string
	var port int
	var protoList []string
	for _, n := range nodes {
		if n.Tag == tag || n.Name == tag {
			server = n.Server
			port = n.Port
			if n.Protocol != "" {
				protoList = append(protoList, n.Protocol)
			}
			if netw, _ := n.Extra["network"].(string); netw != "" && netw != n.Protocol {
				protoList = append(protoList, netw)
			}
			break
		}
	}
	if server == "" {
		_, chains := m.loadProfileChainConfig()
		for _, cp := range chains {
			if cp.Name == tag {
				if proto, h, p, _, _, _, ok := parseSimpleProxyLink(cp.Link); ok {
					server = h
					port = p
					protoList = []string{proto}
					if proto == "socks5" {
						protoList = append(protoList, "udp")
					}
				}
				break
			}
		}
	}
	if len(protoList) == 0 {
		protoList = []string{"proxy"}
	}

	v4, v6, resolveErr := resolveHostIPs(server)
	primaryIP := ""
	if len(v4) > 0 {
		primaryIP = v4[0]
	} else if len(v6) > 0 {
		primaryIP = v6[0]
	} else {
		primaryIP = server
	}
	primaryV6 := ""
	if len(v6) > 0 {
		primaryV6 = v6[0]
	}

	if strings.HasSuffix(path, "/unlock") {
		ledger := m.unlockLedger()
		if r.Method == http.MethodPost {
			// Real-time check for this node, persisted into the ledger.
			var node storage.Node
			node.Tag = tag
			node.Name = tag
			for _, n := range nodes {
				if n.Tag == tag || n.Name == tag {
					node = n
					break
				}
			}
			var platforms []string
			if r.Body != nil {
				var req struct {
					Platforms []string `json:"platforms"`
				}
				if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req) == nil {
					platforms = req.Platforms
				}
			}
			rec := m.runNodeUnlockCheck(r.Context(), node, platforms)
			writeJSON(w, http.StatusOK, map[string]any{
				"tag":       tag,
				"nodeId":    rec.NodeID,
				"nodeTag":   rec.NodeTag,
				"results":   rec.Results,
				"unlock":    rec.Results,
				"items":     rec.Results,
				"updatedAt": rec.UpdatedAt,
			})
			return
		}

		rec, ok := ledger.FindByTag(tag)
		if !ok {
			// No stored record yet: report every platform as untested instead of
			// pretending the node is clean.
			results := make([]UnlockResult, 0, len(UnlockPlatforms))
			now := time.Now().UTC().Format(time.RFC3339)
			for _, p := range UnlockPlatforms {
				results = append(results, UnlockResult{
					Platform:  p,
					Status:    UnlockStatusUntested,
					Detail:    "not checked yet",
					CheckedAt: now,
				})
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"tag":     tag,
				"checked": false,
				"results": results,
				"unlock":  results,
				"items":   results,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"tag":       tag,
			"nodeId":    rec.NodeID,
			"nodeTag":   rec.NodeTag,
			"checked":   true,
			"results":   rec.Results,
			"unlock":    rec.Results,
			"items":     rec.Results,
			"updatedAt": rec.UpdatedAt,
		})
		return
	}

	if strings.HasSuffix(path, "/entry-country") {
		geo, err := lookupGeoInfoE(primaryIP)
		payload := map[string]any{"country": geo.Country}
		if err != nil {
			payload["error"] = err.Error()
		}
		writeJSON(w, http.StatusOK, payload)
		return
	}

	if strings.HasSuffix(path, "/exit") {
		mixedPort, _ := m.loadProfileChainConfig()
		res, err := probeExitViaProxy(r.Context(), mixedPort)
		nowMs := time.Now().UnixMilli()
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":       false,
				"ip":       "",
				"ipv6":     primaryV6,
				"country":  "",
				"location": "",
				"asn":      "",
				"asnOwner": "",
				"source":   "ip-api.com",
				"at":       nowMs,
				"error":    err.Error(),
			})
			return
		}
		loc := res.Geo.Country
		if res.Geo.City != "" && res.Geo.City != res.Geo.Country {
			loc += " · " + res.Geo.City
		}
		if res.Geo.ASN != "" {
			loc += " — " + res.Geo.ASN
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                true,
			"ip":                res.IP,
			"ipv6":              primaryV6,
			"country":           res.Geo.Country,
			"location":          loc,
			"asn":               res.Geo.ASN,
			"asnOwner":          res.Geo.ASNOwner,
			"registeredCountry": res.Geo.Country,
			"source":            "ip-api.com",
			"at":                nowMs,
			"error":             "",
		})
		return
	}

	entryCountry := ""
	if primaryIP != "" {
		if geo, err := lookupGeoInfoE(primaryIP); err == nil {
			entryCountry = geo.Country
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tag":      tag,
		"protocol": protoList,
		"server":   server,
		"port":     port,
		"addresses": map[string]any{
			"v4": v4,
			"v6": v6,
		},
		"entryCountry": entryCountry,
		"resolveError": resolveErr,
	})
}

// HandleNodeQualityHistory serves GET /api/jbox/node-quality/scores/history.
func (m *Manager) HandleNodeQualityHistory(w http.ResponseWriter, r *http.Request) {
	tag := r.URL.Query().Get("tag")
	samples, err := m.store.ListLatencySamples(tag, 100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	history := make([]map[string]any, 0, len(samples))
	for i := len(samples) - 1; i >= 0; i-- {
		s := samples[i]
		score := s.Score
		if score <= 0 && s.LatencyMs > 0 {
			score = computeScore(s.LatencyMs)
		}
		atMs := time.Now().UnixMilli()
		if t, err := time.Parse(time.RFC3339, s.SampledAt); err == nil {
			atMs = t.UnixMilli()
		} else if t, err := time.Parse("2006-01-02 15:04:05", s.SampledAt); err == nil {
			atMs = t.UnixMilli()
		}
		history = append(history, map[string]any{
			"score":     score,
			"latencyMs": s.LatencyMs,
			"failed":    s.LatencyMs <= 0,
			"at":        atMs,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tag":     tag,
		"history": history,
	})
}

// HandleLatencyQueue serves GET /api/jbox/nodes/latency/queue and reports the
// real concurrency gate state of the latency prober.
func (m *Manager) HandleLatencyQueue(w http.ResponseWriter, r *http.Request) {
	active, queued, max := m.latencyGate().snapshot()
	m.mu.RLock()
	last := m.last
	m.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"running":        active > 0,
		"active":         active,
		"queued":         queued,
		"pending":        queued,
		"maxConcurrency": max,
		"limit":          max,
		"checkedAt":      last,
	})
}

const kvSiteLatencyHistoryKey = "__internal_site_latency_history"

type siteLatencySample struct {
	Time  string `json:"time"`
	Delay int    `json:"delay"`
	Node  string `json:"node,omitempty"`
}

func (m *Manager) loadSiteLatencyHistoryLocked() map[string][]siteLatencySample {
	out := map[string][]siteLatencySample{}
	if m.store == nil {
		return out
	}
	raw, ok, _ := m.store.GetKV(kvSiteLatencyHistoryKey)
	if ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (m *Manager) saveSiteLatencyHistoryLocked(h map[string][]siteLatencySample) {
	if m.store == nil {
		return
	}
	if b, err := json.Marshal(h); err == nil {
		_ = m.store.SetKV(kvSiteLatencyHistoryKey, string(b))
	}
}

// HandleSiteLatency serves GET/POST /api/jbox/site-latency and /history.
func (m *Manager) HandleSiteLatency(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		type siteInput struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var inputs []siteInput
		if err := json.Unmarshal(body, &inputs); err != nil || len(inputs) == 0 {
			var wrapped struct {
				Sites []siteInput `json:"sites"`
				URL   string      `json:"url"`
			}
			_ = json.Unmarshal(body, &wrapped)
			if len(wrapped.Sites) > 0 {
				inputs = wrapped.Sites
			} else if wrapped.URL != "" {
				inputs = []siteInput{{ID: wrapped.URL, URL: wrapped.URL}}
			}
		}

		type siteResult struct {
			ID        string `json:"id"`
			URL       string `json:"url"`
			MS        *int   `json:"ms"`
			LatencyMs int    `json:"latencyMs"`
			OK        bool   `json:"ok"`
			Status    int    `json:"status"`
			Error     string `json:"error,omitempty"`
		}

		client := m.getSiteLatencyClient()

		results := make([]siteResult, len(inputs))
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for i, in := range inputs {
			wg.Add(1)
			go func(idx int, item siteInput) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				u := item.URL
				if u == "" {
					u = "https://www.gstatic.com/generate_204"
				}
				req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
				if err != nil {
					results[idx] = siteResult{ID: item.ID, URL: u, MS: nil, LatencyMs: -1, OK: false, Error: err.Error()}
					return
				}
				req.Header.Set("User-Agent", "Mozilla/5.0")
				start := time.Now()
				resp, err := client.Do(req)
				ms := int(time.Since(start).Milliseconds())
				if err != nil {
					results[idx] = siteResult{ID: item.ID, URL: u, MS: nil, LatencyMs: -1, OK: false, Error: err.Error()}
					return
				}
				_ = resp.Body.Close()
				if ms <= 0 {
					ms = 1
				}
				msVal := ms
				results[idx] = siteResult{ID: item.ID, URL: u, MS: &msVal, LatencyMs: ms, OK: true, Status: resp.StatusCode}
			}(i, in)
		}
		wg.Wait()

		nowStr := time.Now().UTC().Format(time.RFC3339)
		m.mu.Lock()
		hist := m.loadSiteLatencyHistoryLocked()
		for _, res := range results {
			if res.ID == "" {
				continue
			}
			delay := 0
			if res.OK && res.MS != nil {
				delay = *res.MS
			}
			arr := append(hist[res.ID], siteLatencySample{Time: nowStr, Delay: delay})
			if len(arr) > 60 {
				arr = arr[len(arr)-60:]
			}
			hist[res.ID] = arr
		}
		m.saveSiteLatencyHistoryLocked(hist)
		m.mu.Unlock()

		writeJSON(w, http.StatusOK, map[string]any{
			"sites":   results,
			"history": hist,
		})
		return
	}

	m.mu.RLock()
	hist := m.loadSiteLatencyHistoryLocked()
	m.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"sites":   []any{},
		"history": hist,
	})
}

func (m *Manager) getSiteLatencyClient() *http.Client {
	mixedPort, _ := m.loadProfileChainConfig()
	if mixedPort <= 0 {
		mixedPort = 7890
	}
	m.siteClientMu.Lock()
	defer m.siteClientMu.Unlock()
	if m.siteClient != nil && m.siteClientPort == mixedPort {
		return m.siteClient
	}
	if old, ok := m.siteClient.Transport.(*http.Transport); ok && old != nil {
		old.CloseIdleConnections()
	}
	proxyURL, _ := url.Parse("http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(mixedPort)))
	tr := &http.Transport{
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
		Proxy: func(req *http.Request) (*url.URL, error) {
			if conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(mixedPort), 150*time.Millisecond); err == nil {
				_ = conn.Close()
				return proxyURL, nil
			}
			return nil, nil
		},
	}
	m.siteClient = &http.Client{
		Timeout:   6 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	m.siteClientPort = mixedPort
	return m.siteClient
}

// HandleBusinessPreferenceStatus serves GET /api/jbox/business-preference/status.
func (m *Manager) HandleBusinessPreferenceStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, m.BuildBusinessPreferenceStatus())
}

// HandleLatencyHistory serves /api/jbox/latency-history*.
func (m *Manager) buildLatencyHistoryMap(tag string) (map[string][]map[string]any, any) {
	limit := 2000
	if tag != "" {
		limit = 200
	}
	samples, _ := m.store.ListLatencySamples(tag, limit)
	historyMap := map[string][]map[string]any{}
	for i := len(samples) - 1; i >= 0; i-- {
		s := samples[i]
		delay := s.LatencyMs
		if delay < 0 {
			delay = 0
		}
		historyMap[s.Tag] = append(historyMap[s.Tag], map[string]any{
			"time":     s.SampledAt,
			"delay":    delay,
			"url":      "http://www.gstatic.com/generate_204",
			"expected": "",
			"node":     s.Tag,
		})
	}
	return historyMap, samples
}

func (m *Manager) HandleLatencyHistory(w http.ResponseWriter, r *http.Request) {
	tag := r.URL.Query().Get("tag")
	historyMap, samples := m.buildLatencyHistoryMap(tag)
	if tag == "" && m.ctrlConfig != nil {
		if addr, sec := m.ctrlConfig(); addr != "" {
			req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/proxies", nil)
			if err == nil {
				if sec != "" {
					req.Header.Set("Authorization", "Bearer "+sec)
				}
				if resp, err := newProbeClient(1200 * time.Millisecond).Do(req); err == nil {
					var pxResp struct {
						Proxies map[string]struct {
							All     []string `json:"all"`
							History []struct {
								Time  string `json:"time"`
								Delay int    `json:"delay"`
							} `json:"history"`
						} `json:"proxies"`
					}
					if json.NewDecoder(resp.Body).Decode(&pxResp) == nil {
						for name, p := range pxResp.Proxies {
							if len(p.All) > 0 || len(p.History) == 0 {
								continue
							}
							last := p.History[len(p.History)-1]
							if last.Delay <= 0 {
								continue
							}
							cur := historyMap[name]
							if len(cur) == 0 || cur[len(cur)-1]["delay"] == 0 {
								historyMap[name] = append(cur, map[string]any{
									"time":     last.Time,
									"delay":    last.Delay,
									"url":      "http://www.gstatic.com/generate_204",
									"expected": "",
									"node":     name,
								})
							}
						}
					}
					_ = resp.Body.Close()
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":   m.LatencyVersion(),
		"history":   historyMap,
		"samples":   samples,
		"updatedAt": time.Now().UnixMilli(),
	})
}

type profileChainProxy struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Link     string `json:"link"`
	Upstream string `json:"upstream"`
	Enabled  bool   `json:"enabled"`
}

func (m *Manager) loadProfileChainConfig() (mixedPort int, chains []profileChainProxy) {
	mixedPort = 7890
	if m.store == nil {
		return mixedPort, nil
	}
	raw, ok, err := m.store.GetKV("__internal_profile_json")
	if err != nil || !ok || raw == "" {
		return mixedPort, nil
	}
	var prof struct {
		MixedPort    int                 `json:"mixedPort"`
		ChainProxies []profileChainProxy `json:"chainProxies"`
	}
	if json.Unmarshal([]byte(raw), &prof) == nil {
		if prof.MixedPort > 0 {
			mixedPort = prof.MixedPort
		}
		chains = prof.ChainProxies
	}
	return mixedPort, chains
}

func (m *Manager) listEnabledChainNodes() []storage.Node {
	_, chains := m.loadProfileChainConfig()
	if len(chains) == 0 {
		return nil
	}
	out := make([]storage.Node, 0, len(chains))
	for _, cp := range chains {
		if !cp.Enabled || strings.TrimSpace(cp.Name) == "" {
			continue
		}
		srv, prt := "", 0
		if _, h, p, _, _, _, ok := parseSimpleProxyLink(cp.Link); ok {
			srv, prt = h, p
		}
		out = append(out, storage.Node{
			Tag:      cp.Name,
			Protocol: "chain",
			Server:   srv,
			Port:     prt,
		})
	}
	return out
}

func parseSimpleProxyLink(raw string) (proto, host string, port int, user, pass string, useTLS, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", 0, "", "", false, false
	}
	if !strings.Contains(s, "://") {
		s = "socks5://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return "", "", 0, "", "", false, false
	}
	switch strings.ToLower(u.Scheme) {
	case "socks5", "socks5h", "socks":
		proto = "socks5"
	case "http":
		proto = "http"
	case "https":
		proto = "http"
		useTLS = true
	default:
		return "", "", 0, "", "", false, false
	}
	port = 1080
	if proto == "http" {
		port = 80
		if useTLS {
			port = 443
		}
	}
	if ps := u.Port(); ps != "" {
		if pv, err := strconv.Atoi(ps); err == nil && pv > 0 && pv <= 65535 {
			port = pv
		}
	}
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
	}
	return proto, u.Hostname(), port, user, pass, useTLS, true
}

func (m *Manager) resolveUpstreamVia(upstream string) string {
	if upstream == "" || m.ctrlConfig == nil {
		return upstream
	}
	addr, secret := m.ctrlConfig()
	if addr == "" {
		return upstream
	}
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/proxies/"+url.PathEscape(upstream), nil)
	if err != nil {
		return upstream
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := newProbeClient(1500 * time.Millisecond).Do(req)
	if err != nil {
		return upstream
	}
	defer resp.Body.Close()
	var info struct {
		Now string `json:"now"`
	}
	if json.NewDecoder(resp.Body).Decode(&info) == nil && info.Now != "" && info.Now != upstream {
		return upstream + " · " + info.Now
	}
	return upstream
}

func probeChainLinkViaMixed(ctx context.Context, mixedPort int, rawLink, testURL string, timeoutMs int) (int, error) {
	proto, pHost, pPort, pUser, pPass, pTLS, ok := parseSimpleProxyLink(rawLink)
	if !ok {
		return 0, fmt.Errorf("invalid proxy link")
	}
	tu, err := url.Parse(testURL)
	if err != nil || tu.Hostname() == "" {
		tu, _ = url.Parse("http://www.gstatic.com/generate_204")
	}
	tPort := tu.Port()
	if tPort == "" {
		if strings.EqualFold(tu.Scheme, "https") {
			tPort = "443"
		} else {
			tPort = "80"
		}
	}
	tPortNum, _ := strconv.Atoi(tPort)
	timeout := time.Duration(timeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(cctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(mixedPort)))
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if dl, has := cctx.Deadline(); has {
		_ = conn.SetDeadline(dl)
	}

	// Step 1: HTTP CONNECT through local mixed port to the landing proxy host:port
	landingAddr := net.JoinHostPort(pHost, strconv.Itoa(pPort))
	if _, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", landingAddr, landingAddr); err != nil {
		return 0, err
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, " 200") {
		return 0, fmt.Errorf("upstream connect failed: %s", strings.TrimSpace(statusLine))
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil || line == "\r\n" || line == "\n" {
			break
		}
	}

	var hopConn net.Conn = conn
	if pTLS {
		tc := tls.Client(conn, &tls.Config{ServerName: pHost, InsecureSkipVerify: true})
		if err := tc.HandshakeContext(cctx); err != nil {
			return 0, err
		}
		hopConn = tc
		br = bufio.NewReader(hopConn)
	}

	// Step 2: Handshake with the landing proxy (SOCKS5 or HTTP CONNECT) to test target
	targetHost := tu.Hostname()
	targetAddr := net.JoinHostPort(targetHost, strconv.Itoa(tPortNum))
	if proto == "socks5" {
		methods := []byte{0x05, 0x01, 0x00}
		if pUser != "" || pPass != "" {
			methods = []byte{0x05, 0x02, 0x00, 0x02}
		}
		if _, err := hopConn.Write(methods); err != nil {
			return 0, err
		}
		var sel [2]byte
		if _, err := io.ReadFull(br, sel[:]); err != nil || sel[0] != 0x05 {
			return 0, fmt.Errorf("socks5 greeting failed")
		}
		if sel[1] == 0x02 {
			auth := make([]byte, 0, 3+len(pUser)+len(pPass))
			auth = append(auth, 0x01, byte(len(pUser)))
			auth = append(auth, pUser...)
			auth = append(auth, byte(len(pPass)))
			auth = append(auth, pPass...)
			if _, err := hopConn.Write(auth); err != nil {
				return 0, err
			}
			var aresp [2]byte
			if _, err := io.ReadFull(br, aresp[:]); err != nil || aresp[1] != 0x00 {
				return 0, fmt.Errorf("socks5 auth rejected")
			}
		} else if sel[1] != 0x00 {
			return 0, fmt.Errorf("socks5 auth method unsupported: %d", sel[1])
		}
		if len(targetHost) > 255 {
			return 0, fmt.Errorf("target host too long")
		}
		req := make([]byte, 0, 7+len(targetHost))
		req = append(req, 0x05, 0x01, 0x00, 0x03, byte(len(targetHost)))
		req = append(req, targetHost...)
		var pb [2]byte
		binary.BigEndian.PutUint16(pb[:], uint16(tPortNum))
		req = append(req, pb[:]...)
		if _, err := hopConn.Write(req); err != nil {
			return 0, err
		}
		var hdr [4]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil || hdr[1] != 0x00 {
			return 0, fmt.Errorf("socks5 connect failed")
		}
		switch hdr[3] {
		case 0x01:
			var b [6]byte
			_, _ = io.ReadFull(br, b[:])
		case 0x03:
			var ln [1]byte
			_, _ = io.ReadFull(br, ln[:])
			b := make([]byte, int(ln[0])+2)
			_, _ = io.ReadFull(br, b)
		case 0x04:
			var b [18]byte
			_, _ = io.ReadFull(br, b[:])
		}
	} else {
		var authHdr string
		if pUser != "" || pPass != "" {
			cred := base64.StdEncoding.EncodeToString([]byte(pUser + ":" + pPass))
			authHdr = "Proxy-Authorization: Basic " + cred + "\r\n"
		}
		if _, err := fmt.Fprintf(hopConn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n%s\r\n", targetAddr, targetAddr, authHdr); err != nil {
			return 0, err
		}
		sl, err := br.ReadString('\n')
		if err != nil || !strings.Contains(sl, " 200") {
			return 0, fmt.Errorf("http proxy connect failed: %s", strings.TrimSpace(sl))
		}
		for {
			line, err := br.ReadString('\n')
			if err != nil || line == "\r\n" || line == "\n" {
				break
			}
		}
	}

	// Step 3: Send HTTP/HTTPS probe request to testURL
	var targetConn net.Conn = hopConn
	if strings.EqualFold(tu.Scheme, "https") {
		tc := tls.Client(hopConn, &tls.Config{ServerName: targetHost})
		if err := tc.HandshakeContext(cctx); err != nil {
			return 0, err
		}
		targetConn = tc
		br = bufio.NewReader(targetConn)
	}
	reqPath := tu.RequestURI()
	if reqPath == "" {
		reqPath = "/"
	}
	if _, err := fmt.Fprintf(targetConn, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", reqPath, tu.Host); err != nil {
		return 0, err
	}
	respLine, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(respLine, "HTTP/") {
		return 0, fmt.Errorf("http probe failed")
	}
	ms := int(time.Since(start).Milliseconds())
	if ms < 1 {
		ms = 1
	}
	return ms, nil
}

func fetchChainExitIPBody(ctx context.Context, mixedPort int, landingHost string) map[string]any {
	ip := net.ParseIP(landingHost)
	if ip == nil {
		if v4, _, _ := resolveHostIPs(landingHost); len(v4) > 0 {
			ip = net.ParseIP(v4[0])
		}
	}
	if ip == nil {
		return map[string]any{"ok": false, "error": "unresolvable landing host"}
	}
	pxURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", mixedPort))
	tr := &http.Transport{Proxy: http.ProxyURL(pxURL), DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	cli := &http.Client{
		Timeout:   4 * time.Second,
		Transport: tr,
	}
	// Primary: Net.Coffee JSON
	lookupURL := "https://ip.net.coffee/api/ipv2/lookup/" + url.PathEscape(ip.String())
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, lookupURL, nil); err == nil {
		if resp, err := cli.Do(req); err == nil {
			b, rerr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
			if rerr == nil && resp.StatusCode == http.StatusOK && len(b) > 0 {
				var chk map[string]any
				if json.Unmarshal(b, &chk) == nil && chk["ip"] != nil {
					return map[string]any{"ok": true, "body": string(b)}
				}
			}
		}
	}
	// Fallback: ipinfo.io normalized to Net.Coffee schema expected by ChainProxyPage
	req2, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://ipinfo.io/"+url.PathEscape(ip.String())+"/json", nil)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	resp2, err := cli.Do(req2)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	defer resp2.Body.Close()
	var info struct {
		IP      string `json:"ip"`
		Country string `json:"country"`
		Region  string `json:"region"`
		City    string `json:"city"`
		Org     string `json:"org"`
	}
	if json.NewDecoder(resp2.Body).Decode(&info) != nil || info.IP == "" {
		return map[string]any{"ok": false, "error": fmt.Sprintf("ipinfo http %d", resp2.StatusCode)}
	}
	asn, orgName := "", info.Org
	if strings.HasPrefix(strings.ToUpper(info.Org), "AS") {
		if sp := strings.IndexByte(info.Org, ' '); sp > 2 {
			asn = strings.TrimPrefix(strings.ToUpper(info.Org[:sp]), "AS")
			orgName = strings.TrimSpace(info.Org[sp+1:])
		}
	}
	norm, _ := json.Marshal(map[string]any{
		"ip":             info.IP,
		"country":        info.Country,
		"countryCode":    info.Country,
		"region":         info.Region,
		"city":           info.City,
		"asn":            asn,
		"asOrganization": orgName,
	})
	return map[string]any{"ok": true, "body": string(norm)}
}

// HandleChainProxiesLatency serves POST /api/jbox/chain-proxies/latency.
func (m *Manager) HandleChainProxiesLatency(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var req struct {
		ID        string   `json:"id"`
		Name      string   `json:"name"`
		Link      string   `json:"link"`
		Upstream  string   `json:"upstream"`
		TestURL   string   `json:"testUrl"`
		TimeoutMs int      `json:"timeoutMs"`
		IPUrls    []string `json:"ipUrls"`
		Items     []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	_ = json.Unmarshal(body, &req)

	mixedPort, chains := m.loadProfileChainConfig()
	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 6000
	}
	testURL := strings.TrimSpace(req.TestURL)
	if testURL == "" {
		testURL = "http://www.gstatic.com/generate_204"
	}

	// Single-item test from ChainProxyPage card or edit dialog ({link, upstream, ...})
	if strings.TrimSpace(req.Link) != "" {
		matchedName := strings.TrimSpace(req.Name)
		if matchedName == "" {
			for _, cp := range chains {
				if cp.Enabled && strings.TrimSpace(cp.Link) == strings.TrimSpace(req.Link) &&
					(req.Upstream == "" || cp.Upstream == req.Upstream) {
					matchedName = cp.Name
					break
				}
			}
		}

		var ms int
		var errMsg string
		if matchedName != "" {
			ms, _ = m.measureNodeWithURL(matchedName, testURL, "", timeoutMs)
			if ms > 0 && m.store != nil {
				score := computeScore(ms)
				_ = m.store.UpdateNodeMetrics(matchedName, ms, score)
				_ = m.store.RecordLatencySample(matchedName, ms, score)
				m.BumpLatencyVersion()
			}
		}
		if ms <= 0 {
			pms, perr := probeChainLinkViaMixed(r.Context(), mixedPort, req.Link, testURL, timeoutMs)
			if pms > 0 {
				ms = pms
				if matchedName != "" && m.store != nil {
					score := computeScore(ms)
					_ = m.store.UpdateNodeMetrics(matchedName, ms, score)
					_ = m.store.RecordLatencySample(matchedName, ms, score)
					m.BumpLatencyVersion()
				}
			} else if perr != nil {
				errMsg = perr.Error()
			}
		}

		via := m.resolveUpstreamVia(req.Upstream)
		var ipRes map[string]any
		if ms > 0 {
			if _, host, _, _, _, _, ok := parseSimpleProxyLink(req.Link); ok {
				ipRes = fetchChainExitIPBody(r.Context(), mixedPort, host)
			}
		}
		reason := ""
		if ms <= 0 && errMsg != "" {
			reason = errMsg
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      ms > 0,
			"ms":      ms,
			"via":     via,
			"error":   errMsg,
			"reason":  reason,
			"ip":      ipRes,
			"delay":   ms,
			"latency": ms,
			"results": []map[string]any{{
				"id":      req.ID,
				"name":    matchedName,
				"delay":   ms,
				"latency": ms,
				"ok":      ms > 0,
			}},
		})
		return
	}

	var targets []struct {
		ID   string
		Name string
	}
	if len(req.Items) > 0 {
		for _, it := range req.Items {
			if it.Name != "" {
				targets = append(targets, struct{ ID, Name string }{it.ID, it.Name})
			}
		}
	} else if req.Name != "" {
		targets = append(targets, struct{ ID, Name string }{req.ID, req.Name})
	}

	results := make([]map[string]any, 0, len(targets))
	firstDelay := 0
	for _, t := range targets {
		delay, _ := m.measureNodeWithURL(t.Name, testURL, "", timeoutMs)
		if delay < 0 {
			delay = 0
		}
		if delay > 0 && m.store != nil {
			score := computeScore(delay)
			_ = m.store.UpdateNodeMetrics(t.Name, delay, score)
			_ = m.store.RecordLatencySample(t.Name, delay, score)
		}
		if firstDelay == 0 && delay > 0 {
			firstDelay = delay
		}
		results = append(results, map[string]any{
			"id":      t.ID,
			"name":    t.Name,
			"delay":   delay,
			"latency": delay,
			"ok":      delay > 0,
		})
	}
	if firstDelay > 0 {
		m.BumpLatencyVersion()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      firstDelay > 0,
		"ms":      firstDelay,
		"delay":   firstDelay,
		"latency": firstDelay,
		"results": results,
	})
}

// HandleRouteTest serves POST /api/jbox/route-test, /terminal-test, /penetration
// and GET /api/jbox/terminal-test/capability. It matches the requested domain or
// target against the active profile's routing policies/rulesets and returns the
// hit rule plus its outbound action.
func (m *Manager) HandleRouteTest(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/capability") {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"supported":  true,
			"domain":     true,
			"target":     true,
			"ruleEngine": "profile-routing",
		})
		return
	}

	var req struct {
		Domain string `json:"domain"`
		Target string `json:"target"`
		Host   string `json:"host"`
		URL    string `json:"url"`
		Items  []struct {
			Domain string `json:"domain"`
			Target string `json:"target"`
			Host   string `json:"host"`
			URL    string `json:"url"`
		} `json:"items"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req)
	}

	type simResult struct {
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
	toResult := func(s RouteSimulation) simResult {
		return simResult{
			Domain:         s.Domain,
			Target:         s.Target,
			MatchedRule:    s.MatchedRule,
			Outbound:       s.Outbound,
			PolicyOutbound: s.PolicyOutbound,
			Action:         s.Action,
			Policy:         s.Policy,
			Rules:          s.Rules,
			Notes:          s.Notes,
			TestedAt:       s.TestedAt,
		}
	}

	primaryDomain := firstNonEmptyString(req.Domain, req.Host, req.URL)
	primaryTarget := firstNonEmptyString(req.Target, req.Host, req.URL)

	if len(req.Items) > 0 {
		results := make([]simResult, 0, len(req.Items))
		for _, it := range req.Items {
			d := firstNonEmptyString(it.Domain, it.Host, it.URL)
			t := firstNonEmptyString(it.Target, it.Host, it.URL)
			results = append(results, toResult(m.simulateRoute(d, t)))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"supported": true,
			"results":   results,
		})
		return
	}

	sim := m.simulateRoute(primaryDomain, primaryTarget)
	if sim.Domain == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":          false,
			"supported":   true,
			"domain":      "",
			"matchedRule": "",
			"outbound":    "",
			"action":      "unknown",
			"error":       "missing domain or target",
			"results":     []simResult{},
			"testedAt":    sim.TestedAt,
		})
		return
	}
	res := toResult(sim)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"supported":      true,
		"domain":         res.Domain,
		"target":         res.Target,
		"matchedRule":    res.MatchedRule,
		"outbound":       res.Outbound,
		"policyOutbound": res.PolicyOutbound,
		"action":         res.Action,
		"policy":         res.Policy,
		"rules":          res.Rules,
		"notes":          res.Notes,
		"testedAt":       res.TestedAt,
		"results":        []simResult{res},
	})
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
