package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// ControllerConfigFunc returns the active Clash API address and secret.
type ControllerConfigFunc func() (addr, secret string)

// StartTrafficLoop periodically polls the kernel Clash API /connections endpoint
// and persists upload/download/connection deltas into SQLite traffic_daily.
func (s *Service) StartTrafficLoop(ctx context.Context, ctrlConfig ControllerConfigFunc) {
	if ctrlConfig == nil {
		return
	}
	client := &http.Client{Timeout: 4 * time.Second}
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	var prevUp, prevDown int64
	var seenConns = make(map[string]struct{})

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
					ID string `json:"id"`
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

			var newConns int64
			current := make(map[string]struct{}, len(snap.Connections))
			for _, c := range snap.Connections {
				current[c.ID] = struct{}{}
				if _, ok := seenConns[c.ID]; !ok {
					newConns++
				}
			}
			seenConns = current

			if upDelta > 0 || downDelta > 0 || newConns > 0 {
				day := time.Now().Format("2006-01-02")
				_ = s.store.AddTrafficDelta(day, upDelta, downDelta, newConns)
			}
		}
	}
}
