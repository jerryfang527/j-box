package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"jbox/internal/storage"
)

// ControllerConfigFunc returns the active Clash API address and secret.
type ControllerConfigFunc func() (addr, secret string)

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
