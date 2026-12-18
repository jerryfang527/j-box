package ipc

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"jbox/clients/core/runtime"
	"jbox/clients/core/store"
	"jbox/clients/daemon/controller"
)

func TestConstantTimeTokenEqual(t *testing.T) {
	if !constantTimeTokenEqual("abc123", "abc123") {
		t.Error("equal tokens should compare equal")
	}
	if constantTimeTokenEqual("abc123", "abc124") {
		t.Error("different tokens should compare unequal")
	}
	if constantTimeTokenEqual("abc", "abcd") {
		t.Error("different-length tokens should compare unequal")
	}
	if constantTimeTokenEqual("", "x") {
		t.Error("empty vs non-empty should compare unequal")
	}
}

func TestIsLoopbackRemote(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"127.0.0.1:1234", true},
		{"127.0.0.2:9999", true},
		{"[::1]:1234", true},
		{"[::ffff:127.0.0.1]:443", true},
		{"192.168.1.5:1234", false},
		{"10.0.0.1:80", false},
		{"1.2.3.4:443", false},
		{"garbage", false},
	}
	for _, tc := range cases {
		if got := isLoopbackRemote(tc.in); got != tc.want {
			t.Errorf("isLoopbackRemote(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func newTestServer(t *testing.T, token string) *Server {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	rt := runtime.New(t.TempDir(), map[string]string{})
	ctrl := controller.New(t.TempDir(), st, rt, nil)
	s, err := New(ctrl, token)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func TestAuthorizeRejectsBadTokenAndAllowsGood(t *testing.T) {
	s := newTestServer(t, "secret-token")
	mux := http.NewServeMux()
	s.routes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Missing token -> 401.
	resp, err := http.Get(srv.URL + "/api/status")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("missing token status = %d, want 401", resp.StatusCode)
	}

	// Wrong token -> 401.
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/status", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token status = %d, want 401", resp.StatusCode)
	}

	// Correct token -> 200.
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/api/status", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("good token status = %d, want 200", resp.StatusCode)
	}
}
