package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestCompareVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.4.0", "0.3.5", 1},
		{"client-v0.4.0", "v0.3.5", 1},
		{"0.3.5", "0.3.5", 0},
		{"0.3.4", "0.3.5", -1},
		{"0.10.0", "0.9.9", 1},
	}
	for _, tc := range cases {
		if got := CompareVersion(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersion(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCheckAndDownloadVerify(t *testing.T) {
	payload := []byte("fake-windows-installer-binary")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"tag_name":"v2.0.15","body":"router release","html_url":"https://example.com/r1","assets":[]},
				{
					"tag_name":"client-v0.4.0",
					"prerelease":true,
					"body":"Open-Box portrait UI + online update",
					"html_url":"https://example.com/client-v0.4.0",
					"published_at":"2026-12-17T03:00:00Z",
					"assets":[
						{"name":"jbox-windows-client-v0.4.0-x64-setup.exe","browser_download_url":"` + srv.URL + `/setup.exe"},
						{"name":"jbox-windows-client-v0.4.0-x64-setup.exe.sha256","browser_download_url":"` + srv.URL + `/setup.exe.sha256"}
					]
				},
				{"tag_name":"client-v0.3.5","body":"older","assets":[]}
			]`))
		case "/setup.exe":
			_, _ = w.Write(payload)
		case "/setup.exe.sha256":
			_, _ = w.Write([]byte(hexSum + "  jbox-windows-client-v0.4.0-x64-setup.exe\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := CheckWithBase(t.Context(), srv.URL+"/releases", "0.3.5")
	if err != nil {
		t.Fatalf("CheckWithBase: %v", err)
	}
	if !res.HasUpdate || res.LatestVersion != "0.4.0" || res.TagName != "client-v0.4.0" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.DownloadURL == "" || res.SHA256URL == "" {
		t.Fatalf("missing asset URLs: %+v", res)
	}

	dest, err := DownloadAndVerify(t.Context(), res.DownloadURL, res.SHA256URL, res.AssetName, t.TempDir())
	if err != nil {
		t.Fatalf("DownloadAndVerify: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("downloaded file mismatch: err=%v len=%d", err, len(got))
	}
}
