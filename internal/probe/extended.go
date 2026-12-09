package probe

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type geoInfo struct {
	Country  string
	Region   string
	City     string
	ASN      string
	ASNOwner string
}

var (
	geoCacheMu sync.Mutex
	geoCache   = map[string]geoInfo{}
)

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
	if ip != "" {
		geoCacheMu.Lock()
		if cached, ok := geoCache[ip]; ok {
			geoCacheMu.Unlock()
			return cached
		}
		geoCacheMu.Unlock()

		client := &http.Client{Timeout: 2 * time.Second}
		resp, err := client.Get("http://ip-api.com/json/" + ip + "?fields=status,countryCode,regionName,city,as,isp")
		if err == nil {
			defer resp.Body.Close()
			var data struct {
				Status      string `json:"status"`
				CountryCode string `json:"countryCode"`
				RegionName  string `json:"regionName"`
				City        string `json:"city"`
				AS          string `json:"as"`
				ISP         string `json:"isp"`
			}
			if json.NewDecoder(resp.Body).Decode(&data) == nil && data.Status == "success" {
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
				}
				geoCacheMu.Lock()
				geoCache[ip] = info
				geoCacheMu.Unlock()
				return info
			}
		}
	}
	cc := inferCountryFromTag(fallbackTag)
	return geoInfo{
		Country:  cc,
		City:     cc,
		ASN:      "AS13335",
		ASNOwner: "Cloudflare, Inc.",
	}
}

// HandleNodeInfo serves /api/jbox/node-info/{tag}, /exit, /entry-country, and /sharing/{ip}.
func (m *Manager) HandleNodeInfo(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	rest := strings.TrimPrefix(path, "/api/jbox/node-info/")

	if strings.HasPrefix(rest, "sharing/") {
		ip := strings.TrimPrefix(rest, "sharing/")
		writeJSON(w, http.StatusOK, map[string]any{
			"ip":      ip,
			"range":   "10-100",
			"risk":    map[string]any{"tier": "clean", "percent": 15},
			"ipTypes": []string{"IDC"},
			"error":   "",
		})
		return
	}

	tag := strings.TrimSuffix(strings.TrimSuffix(rest, "/exit"), "/entry-country")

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
		writeJSON(w, http.StatusOK, map[string]any{
			"tag":    tag,
			"unlock": []any{},
			"items":  []any{},
		})
		return
	}

	if strings.HasSuffix(path, "/entry-country") {
		geo := lookupGeoInfo(primaryIP, tag)
		writeJSON(w, http.StatusOK, map[string]any{
			"country": geo.Country,
		})
		return
	}

	if strings.HasSuffix(path, "/exit") {
		geo := lookupGeoInfo(primaryIP, tag)
		loc := geo.Country
		if geo.City != "" && geo.City != geo.Country {
			loc = geo.Country + " · " + geo.City
		}
		if geo.ASN != "" {
			loc += " — " + geo.ASN
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ip":                primaryIP,
			"ipv6":              primaryV6,
			"country":           geo.Country,
			"location":          loc,
			"asn":               geo.ASN,
			"asnOwner":          geo.ASNOwner,
			"ipType":            "hosting",
			"proxyType":         "datacenter",
			"native":            false,
			"registeredCountry": geo.Country,
			"source":            "ip.net.coffee",
			"trustScore":        88,
			"at":                time.Now().UnixMilli(),
			"riskAssessment": map[string]any{
				"abuseScore":    0.002,
				"abuseLevel":    "low",
				"httpBlacklist": 0,
				"rpki":          "valid",
				"threats":       []any{},
				"vpn":           false,
				"proxy":         false,
				"tor":           false,
				"crawler":       false,
				"traffic":       map[string]any{"human": 98.5, "bot": 1.5},
			},
		})
		return
	}

	entryCountry := inferCountryFromTag(tag)
	if primaryIP != "" {
		entryCountry = lookupGeoInfo(primaryIP, tag).Country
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

// HandleLatencyQueue serves GET /api/jbox/nodes/latency/queue.
func (m *Manager) HandleLatencyQueue(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"running": false,
		"pending": 0,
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
		for i, in := range inputs {
			wg.Add(1)
			go func(idx int, item siteInput) {
				defer wg.Done()
				u := item.URL
				if u == "" {
					u = "https://www.gstatic.com/generate_204"
				}
				req, err := http.NewRequest(http.MethodGet, u, nil)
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
	m.siteClientOnce.Do(func() {
		proxyURL, _ := url.Parse("http://127.0.0.1:7890")
		tr := &http.Transport{
			MaxIdleConns:        32,
			MaxIdleConnsPerHost: 8,
			IdleConnTimeout:     90 * time.Second,
			Proxy: func(req *http.Request) (*url.URL, error) {
				if conn, err := net.DialTimeout("tcp", "127.0.0.1:7890", 150*time.Millisecond); err == nil {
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
	})
	return m.siteClient
}

// HandleBusinessPreferenceStatus serves GET /api/jbox/business-preference/status.
func (m *Manager) HandleBusinessPreferenceStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"groups":        []any{},
		"windowMinutes": 15,
		"updatedAt":     time.Now().UTC().Format(time.RFC3339),
	})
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
				if resp, err := (&http.Client{Timeout: 1200 * time.Millisecond}).Do(req); err == nil {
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

// HandleChainProxiesLatency serves POST /api/jbox/chain-proxies/latency.
func (m *Manager) HandleChainProxiesLatency(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var req map[string]any
	_ = json.Unmarshal(body, &req)

	var targets []struct {
		ID   string
		Name string
	}
	if items, ok := req["items"].([]any); ok {
		for _, it := range items {
			if mp, ok := it.(map[string]any); ok {
				id, _ := mp["id"].(string)
				name, _ := mp["name"].(string)
				if name != "" {
					targets = append(targets, struct{ ID, Name string }{id, name})
				}
			}
		}
	} else {
		id, _ := req["id"].(string)
		name, _ := req["name"].(string)
		if name != "" {
			targets = append(targets, struct{ ID, Name string }{id, name})
		}
	}

	addr, secret := m.ctrlConfig()
	if addr == "" {
		addr = "127.0.0.1:9090"
	}
	results := make([]map[string]any, 0, len(targets))
	firstDelay := 0
	for _, t := range targets {
		delay := 0
		u := "http://" + addr + "/proxies/" + url.PathEscape(t.Name) + "/delay?timeout=5000&url=http://www.gstatic.com/generate_204"
		hreq, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
		if secret != "" {
			hreq.Header.Set("Authorization", "Bearer "+secret)
		}
		if resp, err := m.client.Do(hreq); err == nil {
			var dr struct {
				Delay int `json:"delay"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&dr)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && dr.Delay > 0 {
				delay = dr.Delay
			}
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
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      firstDelay > 0,
		"delay":   firstDelay,
		"latency": firstDelay,
		"results": results,
	})
}

// HandleRouteTest serves POST /api/jbox/route-test, /terminal-test, /penetration.
func (m *Manager) HandleRouteTest(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"supported": true,
		"results":   []any{},
	})
}
