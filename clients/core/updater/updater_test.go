package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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

func TestDownloadVerifyMissingSHA256FailsClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("payload"))
	}))
	defer srv.Close()
	_, err := DownloadAndVerify(t.Context(), srv.URL+"/setup.exe", "", "x.exe", t.TempDir())
	if err == nil {
		t.Fatal("expected fail-closed error for missing .sha256 asset")
	}
	if !strings.Contains(err.Error(), "SHA256") {
		t.Errorf("err = %v, want SHA256 mention", err)
	}
}

func TestDownloadVerifyBadSHA256FailsClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/setup.exe" {
			_, _ = w.Write([]byte("payload"))
			return
		}
		_, _ = w.Write([]byte("not-a-valid-hash"))
	}))
	defer srv.Close()
	_, err := DownloadAndVerify(t.Context(), srv.URL+"/setup.exe", srv.URL+"/setup.exe.sha256", "x.exe", t.TempDir())
	if err == nil {
		t.Fatal("expected fail-closed error for unparseable .sha256 asset")
	}
}

func TestDownloadVerifyMismatchFailsClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/setup.exe" {
			_, _ = w.Write([]byte("payload"))
			return
		}
		_, _ = w.Write([]byte(strings.Repeat("a", 64) + "\n"))
	}))
	defer srv.Close()
	_, err := DownloadAndVerify(t.Context(), srv.URL+"/setup.exe", srv.URL+"/setup.exe.sha256", "x.exe", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "校验失败") {
		t.Fatalf("err = %v, want checksum mismatch", err)
	}
}

func TestDownloadVerifyAllowUnverified(t *testing.T) {
	old := FailClosedVerify
	FailClosedVerify = false
	defer func() { FailClosedVerify = old }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("payload"))
	}))
	defer srv.Close()
	dest, err := DownloadAndVerify(t.Context(), srv.URL+"/setup.exe", "", "x.exe", t.TempDir())
	if err != nil {
		t.Fatalf("DownloadAndVerify (allow-unverified): %v", err)
	}
	if got, _ := os.ReadFile(dest); string(got) != "payload" {
		t.Errorf("content = %q", got)
	}
}

func TestReleaseAPIURLs(t *testing.T) {
	u := releaseAPIURLs("github")
	if len(u) != 1 || !strings.HasPrefix(u[0], releaseAPIBase+"?") {
		t.Errorf("github urls = %v", u)
	}
	u = releaseAPIURLs("")
	if len(u) != 1 {
		t.Errorf("empty-source urls = %v, want 1", u)
	}
	u = releaseAPIURLs("auto")
	if len(u) != 1+len(DefaultMirrors) {
		t.Errorf("auto urls = %d, want %d", len(u), 1+len(DefaultMirrors))
	}
	u = releaseAPIURLs("https://my-mirror.example.com/")
	if len(u) != 1 || !strings.HasPrefix(u[0], "https://my-mirror.example.com/"+releaseAPIBase) {
		t.Errorf("mirror urls = %v", u)
	}
}

func TestListReleasesFiltersAndLimits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"tag_name":"v2.0.15","body":"router","html_url":"https://example.com/r1","assets":[]},
			{"tag_name":"client-v0.4.0","prerelease":true,"body":"four","html_url":"https://example.com/c4","published_at":"2026-12-17T03:00:00Z","assets":[]},
			{"tag_name":"client-v0.3.5","body":"three","html_url":"https://example.com/c3","published_at":"2026-12-10T03:00:00Z","assets":[]},
			{"tag_name":"client-v0.3.4","body":"two","html_url":"https://example.com/c2","published_at":"2026-12-01T03:00:00Z","assets":[]},
			{"tag_name":"client-v0.2.0","draft":true,"body":"draft","html_url":"https://example.com/c1","assets":[]}
		]`))
	}))
	defer srv.Close()

	old := releaseAPIBase
	releaseAPIBase = srv.URL + "/releases"
	defer func() { releaseAPIBase = old }()

	// Full list: router tag + draft filtered out, 3 client-v* remain.
	all, err := ListReleases(t.Context(), SourceGitHub, 10)
	if err != nil {
		t.Fatalf("ListReleases: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("got %d releases, want 3: %+v", len(all), all)
	}
	if all[0].Version != "0.4.0" || !all[0].Prerelease {
		t.Errorf("all[0] = %+v, want 0.4.0 prerelease", all[0])
	}
	if all[1].Version != "0.3.5" || all[2].Version != "0.3.4" {
		t.Errorf("versions = %v / %v, want 0.3.5 / 0.3.4", all[1].Version, all[2].Version)
	}
	for _, r := range all {
		if r.TagName == "client-v0.2.0" || !strings.HasPrefix(r.TagName, TagPrefix) {
			t.Errorf("unexpected release in list: %+v", r)
		}
	}

	// Limit clamps the result.
	limited, err := ListReleases(t.Context(), SourceGitHub, 2)
	if err != nil {
		t.Fatalf("ListReleases(limit=2): %v", err)
	}
	if len(limited) != 2 {
		t.Fatalf("got %d releases with limit 2, want 2", len(limited))
	}
}

func TestCheckWithSourceUsesSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"tag_name":"client-v0.4.0","prerelease":true,"body":"latest","html_url":"https://example.com/c4","published_at":"2026-12-17T03:00:00Z","assets":[]},
			{"tag_name":"client-v0.3.5","body":"older","assets":[]}
		]`))
	}))
	defer srv.Close()

	old := releaseAPIBase
	releaseAPIBase = srv.URL + "/releases"
	defer func() { releaseAPIBase = old }()

	res, err := CheckWithSource(t.Context(), SourceGitHub, "0.3.5")
	if err != nil {
		t.Fatalf("CheckWithSource: %v", err)
	}
	if !res.HasUpdate || res.LatestVersion != "0.4.0" {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Default Check() routes through the "auto" source.
	res2, err := Check(t.Context(), "0.3.5")
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if res2.LatestVersion != "0.4.0" {
		t.Fatalf("Check latest = %q, want 0.4.0", res2.LatestVersion)
	}
}
