// Package syncclient talks to the J-Box panel client-sync API:
// pairing, token handling, and bundle downloads.
package syncclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"jbox/internal/collector"
)

// Sentinel errors returned for the two meaningful server rejections.
var (
	// ErrUnauthorized is returned on HTTP 401 (bad pairing code / bad token).
	ErrUnauthorized = errors.New("syncclient: unauthorized")
	// ErrSyncDisabled is returned on HTTP 403 (client sync turned off on server).
	ErrSyncDisabled = errors.New("syncclient: client sync disabled")
)

// PairRequest is the POST body sent to /api/jbox/client-sync/pair.
type PairRequest struct {
	PairingCode string `json:"pairingCode"`
	DeviceID    string `json:"deviceId"`
	DeviceName  string `json:"deviceName"`
	Platform    string `json:"platform"`
	AppVersion  string `json:"appVersion"`
}

// PairResponse is the server's answer to a successful pairing.
type PairResponse struct {
	OK            bool   `json:"ok"`
	Token         string `json:"token"`
	RouterID      string `json:"routerId"`
	RouterName    string `json:"routerName"`
	DeviceID      string `json:"deviceId"`
	SchemaVersion int    `json:"schemaVersion"`
}

// Client is a minimal HTTP client for the client-sync API.
type Client struct {
	http *http.Client
}

// New returns a Client with the given request timeout (<=0 means 30s).
func New(timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &Client{http: &http.Client{Timeout: timeout}}
}

// ParsePairLink accepts either a jbox://pair deep link
// (jbox://pair?host=172.16.17.247&port=7777&routerId=abc) or a plain
// http(s)://host:port base URL, and returns the normalised server URL plus the
// router ID (empty for plain URLs).
func ParsePairLink(raw string) (serverURL, routerID string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", errors.New("syncclient: empty pair link")
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "jbox://") || strings.HasPrefix(lower, "jbox:") {
		u, err := url.Parse(s)
		if err != nil {
			return "", "", fmt.Errorf("syncclient: parse pair link: %w", err)
		}
		host := strings.TrimSpace(u.Query().Get("host"))
		if host == "" && !strings.EqualFold(u.Hostname(), "pair") {
			// Allow jbox://172.16.17.247:7777 style as well. The literal
			// host "pair" is the deep-link marker, never a real host.
			host = u.Hostname()
		}
		if host == "" {
			return "", "", errors.New("syncclient: pair link missing host")
		}
		port := 7777
		if ps := u.Query().Get("port"); ps != "" {
			pv, err := strconv.Atoi(ps)
			if err != nil || pv <= 0 || pv > 65535 {
				return "", "", fmt.Errorf("syncclient: invalid port %q", ps)
			}
			port = pv
		} else if p := u.Port(); p != "" {
			pv, err := strconv.Atoi(p)
			if err != nil || pv <= 0 || pv > 65535 {
				return "", "", fmt.Errorf("syncclient: invalid port %q", p)
			}
			port = pv
		}
		return fmt.Sprintf("http://%s:%d", host, port), strings.TrimSpace(u.Query().Get("routerId")), nil
	}

	u, err := url.Parse(s)
	if err != nil {
		return "", "", fmt.Errorf("syncclient: parse server url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", "", fmt.Errorf("syncclient: unsupported scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", "", errors.New("syncclient: server url missing host")
	}
	return strings.TrimRight(u.String(), "/"), "", nil
}

// Pair exchanges a pairing code for a client token.
func (c *Client) Pair(ctx context.Context, serverURL string, req PairRequest) (*PairResponse, error) {
	base, err := normalizeBase(serverURL)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("syncclient: marshal pair request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/jbox/client-sync/pair", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("syncclient: build pair request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("syncclient: pair: %w", err)
	}
	defer resp.Body.Close()
	if err := checkStatus(resp, "pair"); err != nil {
		return nil, err
	}
	var out PairResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("syncclient: decode pair response: %w", err)
	}
	return &out, nil
}

// FetchBundle downloads the full config bundle for a paired device.
func (c *Client) FetchBundle(ctx context.Context, serverURL, token, deviceID string) (*collector.ClientSyncBundle, error) {
	base, err := normalizeBase(serverURL)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("%w: empty token", ErrUnauthorized)
	}
	u := base + "/api/jbox/client-sync/bundle"
	if deviceID != "" {
		u += "?deviceId=" + url.QueryEscape(deviceID)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("syncclient: build bundle request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("syncclient: fetch bundle: %w", err)
	}
	defer resp.Body.Close()
	if err := checkStatus(resp, "bundle"); err != nil {
		return nil, err
	}
	var out collector.ClientSyncBundle
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("syncclient: decode bundle: %w", err)
	}
	return &out, nil
}

// normalizeBase validates a base server URL and strips trailing slashes.
func normalizeBase(serverURL string) (string, error) {
	s := strings.TrimSpace(serverURL)
	if s == "" {
		return "", errors.New("syncclient: empty server url")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("syncclient: parse server url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("syncclient: unsupported scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", errors.New("syncclient: server url missing host")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// checkStatus maps 401/403 onto the sentinel errors and treats other non-2xx
// responses as generic failures carrying a short body excerpt.
func checkStatus(resp *http.Response, op string) error {
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("syncclient: %s: %w", op, ErrUnauthorized)
	case resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("syncclient: %s: %w", op, ErrSyncDisabled)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		msg := strings.TrimSpace(string(snippet))
		if msg == "" {
			msg = resp.Status
		}
		return fmt.Errorf("syncclient: %s: unexpected status %d: %s", op, resp.StatusCode, msg)
	}
	return nil
}
