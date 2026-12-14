package clashapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestClient(t *testing.T, handler http.Handler) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return New(srv.URL, "test-secret"), srv
}

func checkAuth(t *testing.T, r *http.Request) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != "Bearer test-secret" {
		t.Errorf("missing/wrong Authorization header: %q", got)
	}
}

func TestGetVersion(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		if r.URL.Path != "/version" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"version":"sing-box 1.9.0","meta":true}`))
	}))
	v, err := c.GetVersion(context.Background())
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	if v != "sing-box 1.9.0" {
		t.Errorf("version = %q", v)
	}
}

func TestGetProxies(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		if r.URL.Path != "/proxies" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"proxies":{"GLOBAL":{"name":"GLOBAL","type":"Selector","now":"A","all":["A","B"]},"A":{"name":"A","type":"Shadowsocks","history":[{"time":"2026-01-01","delay":120}],"alive":true}}}`))
	}))
	proxies, err := c.GetProxies(context.Background())
	if err != nil {
		t.Fatalf("GetProxies: %v", err)
	}
	a, ok := proxies["A"]
	if !ok {
		t.Fatal("proxy A missing")
	}
	if a.Type != "Shadowsocks" || !a.Alive || len(a.History) != 1 || a.History[0].Delay != 120 {
		t.Errorf("proxy A = %+v", a)
	}
	g, ok := proxies["GLOBAL"]
	if !ok || g.Now != "A" || len(g.All) != 2 {
		t.Errorf("proxy GLOBAL = %+v", g)
	}
}

func TestSelectProxy(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		if r.Method != http.MethodPut {
			t.Errorf("method = %q", r.Method)
		}
		if r.URL.Path != "/proxies/GLOBAL" {
			t.Errorf("path = %q", r.URL.Path)
		}
		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body.Name != "B" {
			t.Errorf("name = %q", body.Name)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	if err := c.SelectProxy(context.Background(), "GLOBAL", "B"); err != nil {
		t.Fatalf("SelectProxy: %v", err)
	}
}

func TestSelectProxyURLEscaping(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		if r.URL.Path != "/proxies/香港 Group" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	if err := c.SelectProxy(context.Background(), "香港 Group", "X"); err != nil {
		t.Fatalf("SelectProxy: %v", err)
	}
}

func TestTestDelay(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		if r.URL.Path != "/proxies/A/delay" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("url"); got != "https://www.gstatic.com/generate_204" {
			t.Errorf("url param = %q", got)
		}
		if got := r.URL.Query().Get("timeout"); got != "5000" {
			t.Errorf("timeout param = %q", got)
		}
		_, _ = w.Write([]byte(`{"delay":88}`))
	}))
	d, err := c.TestDelay(context.Background(), "A", "https://www.gstatic.com/generate_204", 5000)
	if err != nil {
		t.Fatalf("TestDelay: %v", err)
	}
	if d != 88 {
		t.Errorf("delay = %d", d)
	}
}

func TestTestDelayTimeoutResponse(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"message":"An error occurred"}`))
	}))
	if _, err := c.TestDelay(context.Background(), "A", "http://x", 1000); err == nil {
		t.Fatal("expected error for timeout response")
	}
}

func TestGetConnections(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		_, _ = w.Write([]byte(`{
			"downloadTotal": 1024, "uploadTotal": 2048,
			"connections":[{"id":"abc","metadata":{"network":"tcp","host":"example.com"},
				"upload":10,"download":20,"start":"2026-01-01T00:00:00Z",
				"chains":["A","GLOBAL"],"rule":"DomainSuffix","rulePayload":"example.com"}]
		}`))
	}))
	snap, err := c.GetConnections(context.Background())
	if err != nil {
		t.Fatalf("GetConnections: %v", err)
	}
	if snap.DownloadTotal != 1024 || snap.UploadTotal != 2048 || len(snap.Connections) != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
	conn := snap.Connections[0]
	if conn.ID != "abc" || conn.Upload != 10 || conn.Download != 20 ||
		len(conn.Chains) != 2 || conn.Rule != "DomainSuffix" || conn.RulePayload != "example.com" {
		t.Errorf("connection = %+v", conn)
	}
	if conn.Metadata["host"] != "example.com" {
		t.Errorf("metadata = %+v", conn.Metadata)
	}
}

func TestCloseConnection(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		if r.Method != http.MethodDelete || r.URL.Path != "/connections/abc" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	if err := c.CloseConnection(context.Background(), "abc"); err != nil {
		t.Fatalf("CloseConnection: %v", err)
	}
}

func TestCloseAllConnections(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		if r.Method != http.MethodDelete || r.URL.Path != "/connections" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	if err := c.CloseAllConnections(context.Background()); err != nil {
		t.Fatalf("CloseAllConnections: %v", err)
	}
}

func TestReadTrafficOnce(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkAuth(t, r)
		if r.URL.Path != "/traffic" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		flusher := w.(http.Flusher)
		fmt.Fprintf(w, `{"up":123,"down":456}` + "\n")
		flusher.Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
			t.Error("client did not close body within 3s")
		}
	}))
	up, down, err := c.ReadTrafficOnce(context.Background())
	if err != nil {
		t.Fatalf("ReadTrafficOnce: %v", err)
	}
	if up != 123 || down != 456 {
		t.Errorf("up=%d down=%d", up, down)
	}
}

func TestAuthDisabledWhenSecretEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("unexpected Authorization header: %q", got)
		}
		_, _ = w.Write([]byte(`{"version":"1.0"}`))
	}))
	defer srv.Close()
	c := New(strings.TrimPrefix(srv.URL, "http://"), "")
	v, err := c.GetVersion(context.Background())
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	if v != "1.0" {
		t.Errorf("version = %q", v)
	}
}

func TestHTTPErrorPropagation(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"unauthorized"}`, http.StatusUnauthorized)
	}))
	_, err := c.GetVersion(context.Background())
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("err = %v, want status 401", err)
	}
}

func TestNonJSONResponse(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>bad</html>"))
	}))
	_, err := c.GetVersion(context.Background())
	if err == nil {
		t.Fatal("expected decode error")
	}
}

func TestContextCancellation(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := c.GetProxies(ctx); err == nil {
		t.Fatal("expected context error")
	}
}
