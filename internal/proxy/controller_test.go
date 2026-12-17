package proxy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"jbox/internal/configapi"
	"jbox/internal/storage"
)

func newWSTestUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			typ, data, err := conn.Read(ctx)
			cancel()
			if err != nil {
				return
			}
			wctx, wcancel := context.WithTimeout(context.Background(), 5*time.Second)
			err = conn.Write(wctx, typ, data)
			wcancel()
			if err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newWSTestPanel(t *testing.T, upstream *httptest.Server) *httptest.Server {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "jbox.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	profile := fmt.Sprintf(`{"controllerAddr":%q}`, u.Host)
	if err := store.SetKV("__internal_profile_json", profile); err != nil {
		t.Fatal(err)
	}

	ctrl := NewController(configapi.NewService(store))
	panel := httptest.NewServer(http.HandlerFunc(ctrl.HandleWS))
	t.Cleanup(panel.Close)
	return panel
}

func dialPanelWS(t *testing.T, panel *httptest.Server, origin string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	wsURL := "ws://" + strings.TrimPrefix(panel.URL, "http://") + "/api/controller-ws/traffic"
	hdr := http.Header{}
	if origin != "" {
		hdr.Set("Origin", origin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: hdr})
}

func TestHandleWSRejectsCrossOrigin(t *testing.T) {
	upstream := newWSTestUpstream(t)
	panel := newWSTestPanel(t, upstream)

	conn, resp, err := dialPanelWS(t, panel, "http://evil.example.com")
	if err == nil {
		_ = conn.Close(websocket.StatusNormalClosure, "")
		t.Fatal("expected cross-origin websocket dial to fail")
	}
	if resp == nil {
		t.Fatalf("expected an HTTP response for rejected origin, got error: %v", err)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
}

func TestHandleWSAllowsSameOrigin(t *testing.T) {
	upstream := newWSTestUpstream(t)
	panel := newWSTestPanel(t, upstream)

	panelURL, err := url.Parse(panel.URL)
	if err != nil {
		t.Fatal(err)
	}
	conn, resp, err := dialPanelWS(t, panel, "http://"+panelURL.Host)
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("same-origin dial failed (status=%d): %v", code, err)
	}
	defer conn.CloseNow()
	assertWSEcho(t, conn)
}

func TestHandleWSAllowsNoOrigin(t *testing.T) {
	upstream := newWSTestUpstream(t)
	panel := newWSTestPanel(t, upstream)

	conn, resp, err := dialPanelWS(t, panel, "")
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("no-origin dial failed (status=%d): %v", code, err)
	}
	defer conn.CloseNow()
	assertWSEcho(t, conn)
}

func TestHandleWSAllowsLoopbackOrigin(t *testing.T) {
	upstream := newWSTestUpstream(t)
	panel := newWSTestPanel(t, upstream)

	conn, resp, err := dialPanelWS(t, panel, "http://localhost:7777")
	if err != nil {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("loopback-origin dial failed (status=%d): %v", code, err)
	}
	defer conn.CloseNow()
	assertWSEcho(t, conn)
}

func TestAllowedWSOriginRules(t *testing.T) {
	cases := []struct {
		name   string
		host   string
		origin string
		want   bool
	}{
		{name: "no origin", host: "172.16.17.247:7777", origin: "", want: true},
		{name: "same hostname", host: "172.16.17.247:7777", origin: "http://172.16.17.247:7777", want: true},
		{name: "same hostname other port", host: "panel.example.org:7777", origin: "https://panel.example.org", want: true},
		{name: "localhost origin", host: "172.16.17.247:7777", origin: "http://localhost:3000", want: true},
		{name: "127.0.0.1 origin", host: "172.16.17.247:7777", origin: "http://127.0.0.1:7777", want: true},
		{name: "ipv6 loopback origin", host: "172.16.17.247:7777", origin: "http://[::1]:7777", want: true},
		{name: "cross site origin", host: "172.16.17.247:7777", origin: "http://evil.example.com", want: false},
		{name: "malformed origin", host: "172.16.17.247:7777", origin: "http://%zz", want: false},
		{name: "origin without host", host: "172.16.17.247:7777", origin: "null", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/api/controller-ws/traffic", nil)
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if got := allowedWSOrigin(req); got != tc.want {
				t.Fatalf("allowedWSOrigin(%q, %q) = %v, want %v", tc.host, tc.origin, got, tc.want)
			}
		})
	}
}

func assertWSEcho(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const msg = "ping-through-controller-proxy"
	if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
		t.Fatalf("write through proxy: %v", err)
	}
	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read through proxy: %v", err)
	}
	if typ != websocket.MessageText || string(data) != msg {
		t.Fatalf("echo mismatch: type=%v data=%q", typ, string(data))
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
}
