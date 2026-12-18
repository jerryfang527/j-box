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

// ParsedPairLink holds the normalized fields extracted from a jbox://pair,
// jbox://import, or plain http(s):// server URL.
type ParsedPairLink struct {
	ServerURL   string
	RouterID    string
	RouterName  string
	PairingCode string
}

func cleanPairParam(v string) string {
	s := strings.TrimSpace(v)
	lower := strings.ToLower(s)
	if s == "" || lower == "undefined" || lower == "null" || lower == "none" {
		return ""
	}
	return s
}

// ParsePairLinkDetailed parses jbox://pair, jbox://import (v2 router panel QR
// link), or plain http(s):// server URLs, extracting server URL, router ID,
// router name, and optional embedded pairing code.
func ParsePairLinkDetailed(raw string) (ParsedPairLink, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ParsedPairLink{}, errors.New("syncclient: empty pair link")
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "jbox://") || strings.HasPrefix(lower, "jbox:") {
		u, err := url.Parse(s)
		if err != nil {
			return ParsedPairLink{}, fmt.Errorf("syncclient: parse pair link: %w", err)
		}
		q := u.Query()

		routerID := cleanPairParam(q.Get("routerId"))
		if routerID == "" {
			routerID = cleanPairParam(q.Get("r"))
		}
		routerName := cleanPairParam(q.Get("routerName"))
		if routerName == "" {
			routerName = cleanPairParam(q.Get("n"))
		}
		pairCode := ""
		for _, k := range []string{"code", "pairCode", "pairingCode", "p"} {
			if v := cleanPairParam(q.Get(k)); v != "" {
				pairCode = v
				break
			}
		}

		port := 7777
		if ps := cleanPairParam(q.Get("port")); ps != "" {
			pv, err := strconv.Atoi(ps)
			if err != nil || pv <= 0 || pv > 65535 {
				return ParsedPairLink{}, fmt.Errorf("syncclient: invalid port %q", ps)
			}
			port = pv
		} else if p := u.Port(); p != "" {
			pv, err := strconv.Atoi(p)
			if err != nil || pv <= 0 || pv > 65535 {
				return ParsedPairLink{}, fmt.Errorf("syncclient: invalid port %q", p)
			}
			port = pv
		}

		// Check explicit host / lan / wan / pub / publicBase parameters first.
		var candidateHost string
		for _, k := range []string{"host", "lan", "wan", "pub", "publicBase"} {
			if v := cleanPairParam(q.Get(k)); v != "" {
				candidateHost = v
				break
			}
		}
		if candidateHost != "" && (strings.HasPrefix(strings.ToLower(candidateHost), "http://") || strings.HasPrefix(strings.ToLower(candidateHost), "https://")) {
			base, err := normalizeBase(candidateHost)
			if err != nil {
				return ParsedPairLink{}, err
			}
			return ParsedPairLink{
				ServerURL:   base,
				RouterID:    routerID,
				RouterName:  routerName,
				PairingCode: pairCode,
			}, nil
		}

		host := candidateHost
		if host == "" {
			hn := strings.TrimSpace(u.Hostname())
			// Literal hosts "pair" and "import" are deep-link markers, never real hosts.
			if hn != "" && !strings.EqualFold(hn, "pair") && !strings.EqualFold(hn, "import") {
				host = hn
			}
		}
		if host == "" {
			return ParsedPairLink{}, errors.New("syncclient: pair link missing host")
		}
		return ParsedPairLink{
			ServerURL:   fmt.Sprintf("http://%s:%d", host, port),
			RouterID:    routerID,
			RouterName:  routerName,
			PairingCode: pairCode,
		}, nil
	}

	u, err := url.Parse(s)
	if err != nil {
		return ParsedPairLink{}, fmt.Errorf("syncclient: parse server url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ParsedPairLink{}, fmt.Errorf("syncclient: unsupported scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return ParsedPairLink{}, errors.New("syncclient: server url missing host")
	}
	return ParsedPairLink{
		ServerURL: strings.TrimRight(u.String(), "/"),
	}, nil
}

// ParsePairLink accepts either a jbox://pair or jbox://import deep link
// or a plain http(s)://host:port base URL, and returns the normalised server URL
// plus the router ID (empty for plain URLs).
func ParsePairLink(raw string) (serverURL, routerID string, err error) {
	parsed, err := ParsePairLinkDetailed(raw)
	if err != nil {
		return "", "", err
	}
	return parsed.ServerURL, parsed.RouterID, nil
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
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("syncclient: decode bundle: %w", err)
	}
	if err := validateBundle(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

// validateBundle rejects a bundle that is structurally empty or carries
// illegal control characters in its identifying fields.
func validateBundle(b *collector.ClientSyncBundle) error {
	if b == nil {
		return errors.New("syncclient: empty bundle")
	}
	if strings.TrimSpace(b.RouterID) == "" && b.SchemaVersion <= 0 {
		return errors.New("syncclient: empty bundle")
	}
	if hasControlChars(b.RouterID) || hasControlChars(b.RouterName) {
		return errors.New("syncclient: bundle contains illegal control characters")
	}
	return nil
}

// hasControlChars reports whether s contains any C0/C1 control character other
// than whitespace (tab, LF, CR), which would be illegal inside a bundle.
func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 && r != '	' && r != '\n' && r != '\r' {
			return true
		}
		if r == 0x7f {
			return true
		}
	}
	return false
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
