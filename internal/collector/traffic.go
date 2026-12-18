package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"jbox/internal/storage"
)

// ControllerConfigFunc returns the active Clash API address and secret.
type ControllerConfigFunc func() (addr, secret string)

// CollapseDayHosts folds high-cardinality host rows in a day's traffic detail
// set: only the top keepTopN hosts by total traffic survive, every remaining
// host is aggregated into a single "__other__" row per (day, hour, client,
// node, isDirect) tuple. keepTopN <= 0 falls back to usageCollapseMaxHosts.
func CollapseDayHosts(records []storage.TrafficDetailRow, keepTopN int) []storage.TrafficDetailRow {
	if keepTopN <= 0 {
		keepTopN = usageCollapseMaxHosts
	}
	if len(records) == 0 {
		return []storage.TrafficDetailRow{}
	}
	totals := make(map[string]int64, len(records))
	for _, r := range records {
		totals[r.Host] += r.Upload + r.Download
	}
	if len(totals) <= keepTopN {
		out := make([]storage.TrafficDetailRow, len(records))
		copy(out, records)
		return out
	}
	keep := topHostsByTraffic(totals, keepTopN)

	type detailKey struct {
		day      string
		hour     int
		client   string
		node     string
		isDirect bool
		host     string
	}
	merged := make(map[detailKey]*storage.TrafficDetailRow, len(records))
	for _, r := range records {
		host := r.Host
		if !keep[host] {
			host = collapseOtherHostKey
		}
		k := detailKey{r.Day, r.Hour, r.Client, r.Node, r.IsDirect, host}
		row, ok := merged[k]
		if !ok {
			row = &storage.TrafficDetailRow{
				Day:      r.Day,
				Hour:     r.Hour,
				Client:   r.Client,
				Node:     r.Node,
				Host:     host,
				IsDirect: r.IsDirect,
			}
			merged[k] = row
		}
		row.Upload += r.Upload
		row.Download += r.Download
		row.Conns += r.Conns
	}
	out := make([]storage.TrafficDetailRow, 0, len(merged))
	for _, row := range merged {
		out = append(out, *row)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Day != b.Day {
			return a.Day < b.Day
		}
		if a.Hour != b.Hour {
			return a.Hour < b.Hour
		}
		if a.Client != b.Client {
			return a.Client < b.Client
		}
		if a.Node != b.Node {
			return a.Node < b.Node
		}
		if a.IsDirect != b.IsDirect {
			return !a.IsDirect
		}
		if (a.Host == collapseOtherHostKey) != (b.Host == collapseOtherHostKey) {
			return b.Host == collapseOtherHostKey
		}
		return a.Host < b.Host
	})
	return out
}

// collapseOtherHostKey is the synthetic host bucket for folded host rows.
const collapseOtherHostKey = "__other__"

// topHostsByTraffic returns the set of the keepTopN hosts with the highest
// total (upload+download) traffic; ties break by host name for determinism.
func topHostsByTraffic(hostTotals map[string]int64, keepTopN int) map[string]bool {
	type kv struct {
		host string
		byteTot int64
	}
	list := make([]kv, 0, len(hostTotals))
	for h, v := range hostTotals {
		list = append(list, kv{host: h, byteTot: v})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].byteTot != list[j].byteTot {
			return list[i].byteTot > list[j].byteTot
		}
		return list[i].host < list[j].host
	})
	if keepTopN > 0 && len(list) > keepTopN {
		list = list[:keepTopN]
	}
	keep := make(map[string]bool, len(list))
	for _, it := range list {
		keep[it.host] = true
	}
	return keep
}

// terminalCacheTTL bounds how often the active terminal census re-reads the
// Clash connections snapshot and /proc/net/arp.
const terminalCacheTTL = 10 * time.Second

// activeTerminals counts LAN terminals currently seen by the router: unique
// private source IPs from the live Clash /connections snapshot unioned with
// valid /proc/net/arp neighbours. The result is cached for terminalCacheTTL.
func (s *Service) activeTerminals() int {
	s.terminalsMu.Lock()
	defer s.terminalsMu.Unlock()
	if !s.terminalsAt.IsZero() && time.Since(s.terminalsAt) < terminalCacheTTL {
		return s.terminalsCount
	}
	seen := map[string]struct{}{}
	for _, ip := range s.clashPrivateSourceIPs() {
		seen[ip] = struct{}{}
	}
	for _, ip := range arpActiveIPs() {
		seen[ip] = struct{}{}
	}
	s.terminalsCount = len(seen)
	s.terminalsAt = time.Now()
	return s.terminalsCount
}

// clashPrivateSourceIPs queries the kernel Clash API for live connections and
// returns the distinct private IPv4 source addresses.
func (s *Service) clashPrivateSourceIPs() []string {
	addr, secret := "127.0.0.1:9090", ""
	if s.ProfileProvider != nil {
		p := s.ProfileProvider()
		if a := strings.TrimSpace(p.ControllerAddr); a != "" {
			addr = a
		}
		secret = p.ControllerSec
	}
	base := addr
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	base = strings.TrimSuffix(base, "/") + "/connections"

	req, err := http.NewRequest(http.MethodGet, base, nil)
	if err != nil {
		return nil
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := (&http.Client{Timeout: 1200 * time.Millisecond}).Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var snap struct {
		Connections []struct {
			Metadata struct {
				SourceIP string `json:"sourceIP"`
			} `json:"metadata"`
		} `json:"connections"`
	}
	if json.NewDecoder(resp.Body).Decode(&snap) != nil {
		return nil
	}
	seen := map[string]struct{}{}
	var out []string
	for _, c := range snap.Connections {
		raw := strings.TrimSpace(c.Metadata.SourceIP)
		ip := net.ParseIP(raw)
		if ip == nil || ip.To4() == nil {
			continue
		}
		if !ip.To4().IsPrivate() {
			continue
		}
		key := ip.To4().String()
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	return out
}

// arpActiveIPs returns the private IPv4 neighbours with a non-zero ARP flag
// from /proc/net/arp. Non-Linux hosts return nil.
func arpActiveIPs() []string {
	b, err := os.ReadFile("/proc/net/arp")
	if err != nil {
		return nil
	}
	return parseARPActiveIPs(string(b))
}

// parseARPActiveIPs parses /proc/net/arp content and returns the distinct
// private IPv4 addresses whose flags field is not 0x0 (0x0 = incomplete entry).
func parseARPActiveIPs(data string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "IP address") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		ip := net.ParseIP(fields[0])
		if ip == nil || ip.To4() == nil {
			continue
		}
		flags := fields[2]
		if flags == "0x0" || flags == "0x00" || flags == "" {
			continue
		}
		// Only present neighbours count as LAN terminals.
		if v4 := ip.To4(); !v4.IsPrivate() || v4.Equal(net.IPv4zero) {
			continue
		}
		key := ip.To4().String()
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	return out
}

// parseARPActiveCount returns the number of active entries in /proc/net/arp.
func parseARPActiveCount(data string) int {
	return len(parseARPActiveIPs(data))
}

// normalizeTrafficNode normalizes kernel outbound chain names so both Mihomo ("DIRECT")
// and Sing-Box ("direct") are consistently reported as "直连" with isDirect=true.
func normalizeTrafficNode(chains []string) (string, bool) {
	if len(chains) == 0 {
		return "直连", true
	}
	raw := strings.TrimSpace(chains[0])
	if raw == "" || strings.EqualFold(raw, "DIRECT") || raw == "直连" {
		return "直连", true
	}
	return raw, false
}

// StartTrafficLoop periodically polls the kernel Clash API /connections endpoint
// and persists upload/download/connection deltas into SQLite traffic_daily and traffic_hourly_detail.
func (s *Service) StartTrafficLoop(ctx context.Context, ctrlConfig ControllerConfigFunc) {
	if ctrlConfig == nil {
		return
	}
	client := &http.Client{Timeout: 3 * time.Second}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	type connTotals struct {
		up   int64
		down int64
	}
	type detailKey struct {
		client   string
		node     string
		host     string
		isDirect bool
	}

	var prevUp, prevDown int64
	prevConns := make(map[string]connTotals)
	lastPruneDay := ""

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			addr, secret := ctrlConfig()
			if addr == "" {
				continue
			}
			req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://%s/connections", addr), nil)
			if err != nil {
				continue
			}
			if secret != "" {
				req.Header.Set("Authorization", "Bearer "+secret)
			}
			resp, err := client.Do(req)
			if err != nil {
				continue
			}
			var snap struct {
				UploadTotal   int64 `json:"uploadTotal"`
				DownloadTotal int64 `json:"downloadTotal"`
				Connections   []struct {
					ID       string   `json:"id"`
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
			decErr := json.NewDecoder(resp.Body).Decode(&snap)
			_ = resp.Body.Close()
			if decErr != nil {
				continue
			}

			var upDelta, downDelta int64
			if snap.UploadTotal >= prevUp {
				upDelta = snap.UploadTotal - prevUp
			} else {
				upDelta = snap.UploadTotal // kernel restarted
			}
			if snap.DownloadTotal >= prevDown {
				downDelta = snap.DownloadTotal - prevDown
			} else {
				downDelta = snap.DownloadTotal
			}
			prevUp = snap.UploadTotal
			prevDown = snap.DownloadTotal

			now := time.Now()
			day := now.Format("2006-01-02")
			hour := now.Hour()

			var newConns int64
			current := make(map[string]connTotals, len(snap.Connections))
			agg := make(map[detailKey]*storage.TrafficDetailDelta)

			for _, c := range snap.Connections {
				current[c.ID] = connTotals{up: c.Upload, down: c.Download}
				var cUp, cDown, cNew int64
				if prev, ok := prevConns[c.ID]; ok {
					if c.Upload > prev.up {
						cUp = c.Upload - prev.up
					}
					if c.Download > prev.down {
						cDown = c.Download - prev.down
					}
				} else {
					cUp = c.Upload
					cDown = c.Download
					cNew = 1
					newConns++
				}
				if cUp == 0 && cDown == 0 && cNew == 0 {
					continue
				}
				nodeName, isDir := normalizeTrafficNode(c.Chains)
				hostName := strings.TrimSpace(c.Metadata.Host)
				if hostName == "" {
					hostName = strings.TrimSpace(c.Metadata.DestIP)
				}
				dk := detailKey{
					client:   strings.TrimSpace(c.Metadata.SourceIP),
					node:     nodeName,
					host:     hostName,
					isDirect: isDir,
				}
				item, ok := agg[dk]
				if !ok {
					item = &storage.TrafficDetailDelta{
						Day:      day,
						Hour:     hour,
						Client:   dk.client,
						Node:     dk.node,
						Host:     dk.host,
						IsDirect: dk.isDirect,
					}
					agg[dk] = item
				}
				item.Upload += cUp
				item.Download += cDown
				item.Conns += cNew
			}
			prevConns = current

			if upDelta > 0 || downDelta > 0 || newConns > 0 {
				_ = s.store.AddTrafficDelta(day, upDelta, downDelta, newConns)
			}
			if len(agg) > 0 {
				deltas := make([]storage.TrafficDetailDelta, 0, len(agg))
				for _, v := range agg {
					deltas = append(deltas, *v)
				}
				_ = s.store.AddTrafficDetails(deltas)
			}
			if lastPruneDay != day {
				s.store.PruneTrafficDetails(7)
				lastPruneDay = day
			}
		}
	}
}
