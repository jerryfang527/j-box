// Package clashapi provides a unified client for the Clash REST API
// shared by Sing-Box and Mihomo cores.
package clashapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ProxyInfo describes a single proxy or proxy group.
type ProxyInfo struct {
	Name    string         `json:"name"`
	Type    string         `json:"type"`
	Now     string         `json:"now"`
	All     []string       `json:"all,omitempty"`
	History []DelayHistory `json:"history,omitempty"`
	Alive   bool           `json:"alive"`
}

// DelayHistory is one latency sample.
type DelayHistory struct {
	Time  string `json:"time"`
	Delay int    `json:"delay"`
}

// Connection is an active connection tracked by the core.
type Connection struct {
	ID          string         `json:"id"`
	Metadata    map[string]any `json:"metadata"`
	Upload      int64          `json:"upload"`
	Download    int64          `json:"download"`
	Start       string         `json:"start"`
	Chains      []string       `json:"chains"`
	Rule        string         `json:"rule"`
	RulePayload string         `json:"rulePayload"`
}

// ConnectionsSnapshot is the response of GET /connections.
type ConnectionsSnapshot struct {
	DownloadTotal int64        `json:"downloadTotal"`
	UploadTotal   int64        `json:"uploadTotal"`
	Connections   []Connection `json:"connections"`
}

// Client talks to a Clash-compatible REST API.
type Client struct {
	baseURL string
	secret  string
	http    *http.Client
}

// New creates a Client. addr may omit the scheme ("http://" is assumed).
// A non-empty secret enables the "Authorization: Bearer <secret>" header.
func New(addr, secret string) *Client {
	addr = strings.TrimSpace(addr)
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	addr = strings.TrimSuffix(addr, "/")
	return &Client{
		baseURL: addr,
		secret:  secret,
		http: &http.Client{
			// Guard against a hung core: every request must return (or error)
			// within a bounded window instead of blocking forever.
			Timeout: 10 * time.Second,
			Transport: &http.Transport{Proxy: nil},
		},
	}
}

// GetVersion returns the core version string (GET /version).
func (c *Client) GetVersion(ctx context.Context) (string, error) {
	var payload struct {
		Version   string `json:"version"`
		Meta      bool   `json:"meta"`
		Premium   bool   `json:"premium"`
		Mihomo    bool   `json:"mihomo"`
		Singbox   bool   `json:"singbox"`
		Overrides string `json:"overrides"`
	}
	if err := c.getJSON(ctx, "/version", &payload); err != nil {
		return "", err
	}
	if payload.Version == "" {
		return "", fmt.Errorf("clashapi: empty version response")
	}
	return payload.Version, nil
}

// GetProxies returns all proxies and groups (GET /proxies).
func (c *Client) GetProxies(ctx context.Context) (map[string]ProxyInfo, error) {
	var payload struct {
		Proxies map[string]ProxyInfo `json:"proxies"`
	}
	if err := c.getJSON(ctx, "/proxies", &payload); err != nil {
		return nil, err
	}
	if payload.Proxies == nil {
		return nil, fmt.Errorf("clashapi: missing proxies object")
	}
	return payload.Proxies, nil
}

// SelectProxy switches a group's selected proxy (PUT /proxies/{group}).
func (c *Client) SelectProxy(ctx context.Context, group, name string) error {
	body := fmt.Sprintf(`{"name":%q}`, name)
	req, err := c.newRequest(ctx, http.MethodPut, "/proxies/"+url.PathEscape(group), strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req, http.StatusNoContent, http.StatusOK)
}

// TestDelay measures a proxy's latency (GET /proxies/{name}/delay).
// It returns the delay in milliseconds.
func (c *Client) TestDelay(ctx context.Context, name, testURL string, timeoutMs int) (int, error) {
	q := url.Values{}
	q.Set("url", testURL)
	q.Set("timeout", fmt.Sprintf("%d", timeoutMs))
	path := "/proxies/" + url.PathEscape(name) + "/delay?" + q.Encode()
	var payload struct {
		Delay   int    `json:"delay"`
		Message string `json:"message"`
	}
	if err := c.getJSON(ctx, path, &payload); err != nil {
		return 0, err
	}
	if payload.Delay <= 0 {
		return 0, fmt.Errorf("clashapi: delay test failed: %s", payload.Message)
	}
	return payload.Delay, nil
}

// GetConnections returns a snapshot of active connections (GET /connections).
func (c *Client) GetConnections(ctx context.Context) (*ConnectionsSnapshot, error) {
	var snap ConnectionsSnapshot
	if err := c.getJSON(ctx, "/connections", &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

// CloseConnection terminates one connection (DELETE /connections/{id}).
func (c *Client) CloseConnection(ctx context.Context, id string) error {
	req, err := c.newRequest(ctx, http.MethodDelete, "/connections/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	return c.do(req, http.StatusNoContent, http.StatusOK)
}

// CloseAllConnections terminates every connection (DELETE /connections).
func (c *Client) CloseAllConnections(ctx context.Context) error {
	req, err := c.newRequest(ctx, http.MethodDelete, "/connections", nil)
	if err != nil {
		return err
	}
	return c.do(req, http.StatusNoContent, http.StatusOK)
}

// ReadTrafficOnce reads the first JSON line of the /traffic stream
// and returns {"up": up, "down": down}. The response body is closed
// immediately, so the core drops this client's stream subscription.
func (c *Client) ReadTrafficOnce(ctx context.Context) (up, down int64, err error) {
	req, err := c.newRequest(ctx, http.MethodGet, "/traffic", nil)
	if err != nil {
		return 0, 0, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, 0, fmt.Errorf("clashapi: GET /traffic: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, c.statusError(resp)
	}
	var payload struct {
		Up   int64 `json:"up"`
		Down int64 `json:"down"`
	}
	dec := json.NewDecoder(resp.Body)
	if err := dec.Decode(&payload); err != nil {
		return 0, 0, fmt.Errorf("clashapi: decode traffic: %w", err)
	}
	return payload.Up, payload.Down, nil
}

// --- internals ---

func (c *Client) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, fmt.Errorf("clashapi: build request: %w", err)
	}
	if c.secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.secret)
	}
	return req, nil
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	req, err := c.newRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("clashapi: GET %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return c.statusError(resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("clashapi: decode %s: %w", path, err)
	}
	return nil
}

func (c *Client) do(req *http.Request, okStatuses ...int) error {
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("clashapi: %s %s: %w", req.Method, req.URL.Path, err)
	}
	defer resp.Body.Close()
	for _, sc := range okStatuses {
		if resp.StatusCode == sc {
			return nil
		}
	}
	return c.statusError(resp)
}

func (c *Client) statusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("clashapi: unexpected status %d %s: %s", resp.StatusCode, http.StatusText(resp.StatusCode), strings.TrimSpace(string(body)))
}
