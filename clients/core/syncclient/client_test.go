package syncclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jbox/internal/collector"
	"jbox/internal/engine"
)

func TestParsePairLink(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantURL   string
		wantRoute string
		wantErr   bool
	}{
		{
			name:      "deep link",
			raw:       "jbox://pair?host=172.16.17.247&port=7777&routerId=abc",
			wantURL:   "http://172.16.17.247:7777",
			wantRoute: "abc",
		},
		{
			name:    "deep link without port defaults to 7777",
			raw:     "jbox://pair?host=10.0.0.5&routerId=xyz",
			wantURL: "http://10.0.0.5:7777",

			wantRoute: "xyz",
		},
		{
			name:    "plain http url",
			raw:     "http://192.168.1.10:8080",
			wantURL: "http://192.168.1.10:8080",
		},
		{
			name:    "plain https url with trailing slash",
			raw:     "https://jbox.example.com/",
			wantURL: "https://jbox.example.com",
		},
		{name: "empty", raw: "   ", wantErr: true},
		{name: "bad scheme", raw: "ftp://host:21", wantErr: true},
		{name: "missing host", raw: "jbox://pair?port=7777", wantErr: true},
		{name: "bad port", raw: "jbox://pair?host=1.2.3.4&port=abc", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotURL, gotRoute, err := ParsePairLink(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got url=%q route=%q", gotURL, gotRoute)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotURL != tc.wantURL {
				t.Errorf("url = %q, want %q", gotURL, tc.wantURL)
			}
			if gotRoute != tc.wantRoute {
				t.Errorf("routerId = %q, want %q", gotRoute, tc.wantRoute)
			}
		})
	}
}

func TestPairSuccess(t *testing.T) {
	var gotBody PairRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/jbox/client-sync/pair" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"token":"tok-1","routerId":"r1","routerName":"router-1","deviceId":"dev-1","schemaVersion":1}`))
	}))
	defer srv.Close()

	c := New(5 * time.Second)
	resp, err := c.Pair(context.Background(), srv.URL, PairRequest{
		PairingCode: "1234",
		DeviceID:    "dev-1",
		DeviceName:  "Mac mini",
		Platform:    "darwin",
		AppVersion:  "0.1.0",
	})
	if err != nil {
		t.Fatalf("Pair: %v", err)
	}
	if !resp.OK || resp.Token != "tok-1" || resp.RouterID != "r1" || resp.DeviceID != "dev-1" || resp.SchemaVersion != 1 {
		t.Fatalf("unexpected response: %#v", resp)
	}
	if gotBody.PairingCode != "1234" || gotBody.DeviceName != "Mac mini" || gotBody.Platform != "darwin" {
		t.Errorf("unexpected request body: %#v", gotBody)
	}
}

func TestPairUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid pairing code"}`))
	}))
	defer srv.Close()

	_, err := New(5*time.Second).Pair(context.Background(), srv.URL, PairRequest{PairingCode: "0000"})
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
}

func TestPairDisabled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"client sync disabled"}`))
	}))
	defer srv.Close()

	_, err := New(5*time.Second).Pair(context.Background(), srv.URL, PairRequest{PairingCode: "1234"})
	if !errors.Is(err, ErrSyncDisabled) {
		t.Fatalf("expected ErrSyncDisabled, got %v", err)
	}
}

func TestFetchBundleSuccess(t *testing.T) {
	bundle := collector.ClientSyncBundle{
		SchemaVersion: 1,
		RouterID:      "r1",
		RouterName:    "router-1",
		Profile:       engine.DefaultProfile(),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/jbox/client-sync/bundle" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok-1" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.URL.Query().Get("deviceId"); got != "dev-1" {
			t.Errorf("deviceId = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(bundle)
	}))
	defer srv.Close()

	got, err := New(5*time.Second).FetchBundle(context.Background(), srv.URL, "tok-1", "dev-1")
	if err != nil {
		t.Fatalf("FetchBundle: %v", err)
	}
	if got.SchemaVersion != 1 || got.RouterID != "r1" || got.Profile.Kernel != "sing-box" {
		t.Fatalf("unexpected bundle: %#v", got)
	}
}

func TestFetchBundleUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid client token"}`))
	}))
	defer srv.Close()

	_, err := New(5*time.Second).FetchBundle(context.Background(), srv.URL, "bad", "dev-1")
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
}

func TestFetchBundleDisabled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"client sync disabled"}`))
	}))
	defer srv.Close()

	_, err := New(5*time.Second).FetchBundle(context.Background(), srv.URL, "tok", "dev-1")
	if !errors.Is(err, ErrSyncDisabled) {
		t.Fatalf("expected ErrSyncDisabled, got %v", err)
	}
}

func TestFetchBundleEmptyToken(t *testing.T) {
	_, err := New(5*time.Second).FetchBundle(context.Background(), "http://127.0.0.1:1", "", "dev-1")
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for empty token, got %v", err)
	}
}

func TestFetchBundleServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("kaboom"))
	}))
	defer srv.Close()

	_, err := New(5*time.Second).FetchBundle(context.Background(), srv.URL, "tok", "dev-1")
	if err == nil {
		t.Fatalf("expected error")
	}
	if errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrSyncDisabled) {
		t.Errorf("500 must not map to a sentinel error, got %v", err)
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("error should mention status code, got %v", err)
	}
}

func TestNewDefaultsTimeout(t *testing.T) {
	c := New(0)
	if c.http.Timeout != 30*time.Second {
		t.Errorf("timeout = %v, want 30s", c.http.Timeout)
	}
}

func TestParsePairLinkImportV2(t *testing.T) {
	p1, err := ParsePairLinkDetailed("jbox://import?v=2&r=802cec65c49d6511&n=debian12&lan=172.16.17.247&port=7777&p=undefined")
	if err != nil {
		t.Fatalf("ParsePairLinkDetailed(v2 undefined p): %v", err)
	}
	if p1.ServerURL != "http://172.16.17.247:7777" || p1.RouterID != "802cec65c49d6511" || p1.RouterName != "debian12" || p1.PairingCode != "" {
		t.Fatalf("unexpected p1: %+v", p1)
	}

	p2, err := ParsePairLinkDetailed("jbox://import?v=2&r=abc&n=Home&lan=192.168.1.2&port=8888&p=4829")
	if err != nil {
		t.Fatalf("ParsePairLinkDetailed(v2 with p): %v", err)
	}
	if p2.ServerURL != "http://192.168.1.2:8888" || p2.RouterID != "abc" || p2.RouterName != "Home" || p2.PairingCode != "4829" {
		t.Fatalf("unexpected p2: %+v", p2)
	}

	if _, err := ParsePairLinkDetailed("jbox://import?v=2&r=abc"); err == nil {
		t.Fatalf("expected error for jbox://import missing host/lan")
	}
}

func TestFetchBundleEmptyBundle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	_, err := New(5*time.Second).FetchBundle(context.Background(), srv.URL, "tok", "dev-1")
	if err == nil || !strings.Contains(err.Error(), "empty bundle") {
		t.Fatalf("err = %v, want empty bundle", err)
	}
}

func TestFetchBundleControlChars(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"schemaVersion":1,"routerId":"abc\u0001def","routerName":"r"}`))
	}))
	defer srv.Close()
	_, err := New(5*time.Second).FetchBundle(context.Background(), srv.URL, "tok", "dev-1")
	if err == nil || !strings.Contains(err.Error(), "control") {
		t.Fatalf("err = %v, want control chars", err)
	}
}
