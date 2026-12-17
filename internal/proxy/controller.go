package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"jbox/internal/configapi"
)

const (
	// wsReadLimit caps a single WebSocket message read from either side (4 MB).
	wsReadLimit int64 = 4 << 20
	// wsWriteTimeout bounds a single WebSocket frame write so a slow consumer
	// cannot block the pump goroutine forever.
	wsWriteTimeout = 15 * time.Second
)

// Controller proxies Clash API HTTP and WebSocket requests to the active kernel.
type Controller struct {
	cfgSvc          *configapi.Service
	OnDelayMeasured func(delays map[string]int)
}

// NewController creates a Controller proxy.
func NewController(cfgSvc *configapi.Service) *Controller {
	return &Controller{cfgSvc: cfgSvc}
}

func (c *Controller) targetBase() string {
	addr := c.cfgSvc.GetProfile().ControllerAddr
	if addr == "" {
		addr = "127.0.0.1:9090"
	}
	return "http://" + addr
}

// HandleHTTP proxies /api/controller and /api/controller/* to the kernel Clash API.
func (c *Controller) HandleHTTP(w http.ResponseWriter, r *http.Request) {
	u, err := url.Parse(c.targetBase())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	var selectGroup, selectTarget string
	if r.Method == http.MethodPut {
		trimmed := strings.TrimPrefix(r.URL.Path, "/api/controller")
		if strings.HasPrefix(trimmed, "/proxies/") && !strings.HasSuffix(trimmed, "/delay") {
			rawGroup := strings.TrimPrefix(trimmed, "/proxies/")
			if gName, err := url.PathUnescape(rawGroup); err == nil && gName != "" && r.Body != nil {
				if reqBody, err := io.ReadAll(io.LimitReader(r.Body, 64<<10)); err == nil {
					r.Body = io.NopCloser(bytes.NewReader(reqBody))
					var payload struct {
						Name string `json:"name"`
					}
					if json.Unmarshal(reqBody, &payload) == nil && payload.Name != "" {
						selectGroup = gName
						selectTarget = payload.Name
					}
				}
			}
		}
	}
	rp := httputil.NewSingleHostReverseProxy(u)
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		trimmed := strings.TrimPrefix(req.URL.Path, "/api/controller")
		if trimmed == "" {
			trimmed = "/"
		}
		req.URL.Path = trimmed
		if sec := c.cfgSvc.GetProfile().ControllerSec; sec != "" {
			req.Header.Set("Authorization", "Bearer "+sec)
		}
	}
	rp.ModifyResponse = func(resp *http.Response) error {
		if selectGroup != "" && selectTarget != "" && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			go c.cfgSvc.SaveProxySelection(selectGroup, selectTarget)
		}
		if resp.StatusCode != http.StatusOK {
			return nil
		}
		trimmed := strings.TrimPrefix(r.URL.Path, "/api/controller")
		if trimmed == "/proxies" || trimmed == "/proxies/" {
			body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
			_ = resp.Body.Close()
			if err != nil {
				resp.Body = io.NopCloser(bytes.NewReader(body))
				return nil
			}
			var root map[string]any
			if json.Unmarshal(body, &root) == nil {
				if pxMap, ok := root["proxies"].(map[string]any); ok {
					for k := range pxMap {
						if isInternalHiddenGroup(k) {
							delete(pxMap, k)
						}
					}
					if globalObj, ok := pxMap["GLOBAL"].(map[string]any); ok {
						if allArr, ok := globalObj["all"].([]any); ok {
							filtered := make([]any, 0, len(allArr))
							for _, item := range allArr {
								if name, ok := item.(string); ok && isInternalHiddenGroup(name) {
									continue
								}
								filtered = append(filtered, item)
							}
							globalObj["all"] = filtered
						}
					}
					if nb, err := json.Marshal(root); err == nil {
						body = nb
						resp.ContentLength = int64(len(body))
						resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
					}
				}
			}
			resp.Body = io.NopCloser(bytes.NewReader(body))
			return nil
		}
		if c.OnDelayMeasured == nil {
			return nil
		}
		if !strings.HasSuffix(trimmed, "/delay") {
			return nil
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(body))
		if err != nil {
			return nil
		}
		if strings.HasPrefix(trimmed, "/proxies/") {
			rawTag := strings.TrimSuffix(strings.TrimPrefix(trimmed, "/proxies/"), "/delay")
			if tag, err := url.PathUnescape(rawTag); err == nil && tag != "" {
				var res struct {
					Delay int `json:"delay"`
				}
				if json.Unmarshal(body, &res) == nil {
					go c.OnDelayMeasured(map[string]int{tag: res.Delay})
				}
			}
		} else if strings.HasPrefix(trimmed, "/group/") {
			var delays map[string]int
			if json.Unmarshal(body, &delays) == nil && len(delays) > 0 {
				go c.OnDelayMeasured(delays)
			}
		}
		return nil
	}
	rp.ServeHTTP(w, r)
}

func isInternalHiddenGroup(name string) bool {
	return strings.HasPrefix(name, "__AI_PROBE_") || strings.HasPrefix(name, "__fo:")
}

// HandleWS proxies /api/controller-ws/{path...} to the kernel Clash WebSocket endpoint.
func (c *Controller) HandleWS(w http.ResponseWriter, r *http.Request) {
	if !allowedWSOrigin(r) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	clientConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: wsOriginPatterns(r),
	})
	if err != nil {
		return
	}
	defer clientConn.CloseNow()
	clientConn.SetReadLimit(wsReadLimit)

	wsTarget := strings.Replace(c.targetBase(), "http://", "ws://", 1)
	subPath := strings.TrimPrefix(r.URL.Path, "/api/controller-ws")
	if subPath == "" {
		subPath = "/traffic"
	}
	targetURL := wsTarget + subPath
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	hdr := http.Header{}
	if sec := c.cfgSvc.GetProfile().ControllerSec; sec != "" {
		hdr.Set("Authorization", "Bearer "+sec)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	upstreamConn, _, err := websocket.Dial(ctx, targetURL, &websocket.DialOptions{HTTPHeader: hdr})
	cancel()
	if err != nil {
		_ = clientConn.Close(websocket.StatusTryAgainLater, "kernel controller unavailable")
		return
	}
	defer upstreamConn.CloseNow()
	upstreamConn.SetReadLimit(wsReadLimit)

	errCh := make(chan error, 2)
	go pumpWS(r.Context(), clientConn, upstreamConn, errCh)
	go pumpWS(r.Context(), upstreamConn, clientConn, errCh)
	<-errCh
}

// allowedWSOrigin validates the Origin header against r.Host. Requests without an
// Origin header come from non-browser clients and are allowed; browser requests
// must either match the request hostname or originate from a loopback page.
func allowedWSOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	originHost := strings.ToLower(u.Hostname())
	if originHost == "" {
		return false
	}
	if isLoopbackHost(originHost) {
		return true
	}
	reqHost := strings.ToLower(requestHostname(r.Host))
	return reqHost != "" && originHost == reqHost
}

func requestHostname(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(hostport, "[]")
}

func isLoopbackHost(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}

// wsOriginPatterns mirrors the hosts accepted by allowedWSOrigin so the
// websocket library's own origin check (which accepts only an exact r.Host
// match) agrees with it. allowedWSOrigin remains the authoritative gate.
func wsOriginPatterns(r *http.Request) []string {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return nil
	}
	if u, err := url.Parse(origin); err == nil && strings.ContainsAny(u.Host, "[]*?\\") {
		// IPv6 literals contain characters that are special in path.Match.
		return []string{"*"}
	}
	candidates := []string{strings.ToLower(requestHostname(r.Host)), "localhost", "127.0.0.1", "::1"}
	patterns := make([]string, 0, len(candidates)*2)
	for _, h := range candidates {
		if h == "" {
			continue
		}
		patterns = append(patterns, h, h+":*")
	}
	return patterns
}

func pumpWS(ctx context.Context, dst, src *websocket.Conn, errCh chan<- error) {
	for {
		typ, data, err := src.Read(ctx)
		if err != nil {
			errCh <- err
			return
		}
		writeCtx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
		err = dst.Write(writeCtx, typ, data)
		cancel()
		if err != nil {
			errCh <- err
			return
		}
	}
}
