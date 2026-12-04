package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"

	"jbox/internal/configapi"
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
		if c.OnDelayMeasured == nil || resp.StatusCode != http.StatusOK {
			return nil
		}
		trimmed := strings.TrimPrefix(r.URL.Path, "/api/controller")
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

// HandleWS proxies /api/controller-ws/{path...} to the kernel Clash WebSocket endpoint.
func (c *Controller) HandleWS(w http.ResponseWriter, r *http.Request) {
	clientConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer clientConn.CloseNow()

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

	errCh := make(chan error, 2)
	go pumpWS(r.Context(), clientConn, upstreamConn, errCh)
	go pumpWS(r.Context(), upstreamConn, clientConn, errCh)
	<-errCh
}

func pumpWS(ctx context.Context, dst, src *websocket.Conn, errCh chan<- error) {
	for {
		typ, data, err := src.Read(ctx)
		if err != nil {
			errCh <- err
			return
		}
		if err := dst.Write(ctx, typ, data); err != nil {
			errCh <- err
			return
		}
	}
}
