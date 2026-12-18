// Package updater checks GitHub Releases for newer J-Box desktop client
// versions (client-v*), downloads the Windows setup installer with automatic
// mirror fallback, and verifies its SHA256 digest before launch.
package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultRepo = "jerryfang527/j-box"
	TagPrefix   = "client-v"

	// Update source names. "auto" tries GitHub then the configured mirrors;
	// "github" pins to api.github.com; any other value is treated as a mirror
	// base URL prefix.
	SourceAuto   = "auto"
	SourceGitHub = "github"
)

// DefaultMirrors are tried in order when direct GitHub download fails.
var DefaultMirrors = []string{
	"https://gh-proxy.com/",
	"https://gh-proxy.org/",
	"https://gh.ddlc.top/",
}

// releaseAPIBase is the GitHub Releases list endpoint used to resolve update
// sources. Overridable in tests.
var releaseAPIBase = "https://api.github.com/repos/" + DefaultRepo + "/releases"

// CheckResult summarizes the latest available client release.
type CheckResult struct {
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion"`
	TagName        string `json:"tagName"`
	HasUpdate      bool   `json:"hasUpdate"`
	Notes          string `json:"notes"`
	ReleaseURL     string `json:"releaseUrl"`
	DownloadURL    string `json:"downloadUrl"`
	SHA256URL      string `json:"sha256Url"`
	AssetName      string `json:"assetName"`
	PublishedAt    string `json:"publishedAt"`
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt string    `json:"published_at"`
	Assets      []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// ReleaseInfo is a lightweight client release summary surfaced to the desktop
// UI for the version picker / update-source selector.
type ReleaseInfo struct {
	Version     string `json:"version"`
	TagName     string `json:"tagName"`
	Notes       string `json:"notes"`
	ReleaseURL  string `json:"releaseUrl"`
	PublishedAt string `json:"publishedAt"`
	Prerelease  bool   `json:"prerelease"`
}

// releaseAPIURLs resolves a logical update source to the ordered list of
// release-list endpoints to try.
func releaseAPIURLs(source string) []string {
	base := releaseAPIBase + "?per_page=100"
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "", SourceGitHub:
		return []string{base}
	case SourceAuto:
		urls := []string{base}
		for _, m := range DefaultMirrors {
			urls = append(urls, strings.TrimSuffix(m, "/")+"/"+releaseAPIBase+"?per_page=100")
		}
		return urls
	default:
		return []string{strings.TrimSuffix(strings.TrimSpace(source), "/") + "/" + releaseAPIBase + "?per_page=100"}
	}
}

// Check queries GitHub Releases for the newest client-v* release, using the
// default "auto" update source.
func Check(ctx context.Context, currentVersion string) (*CheckResult, error) {
	return CheckWithSource(ctx, SourceAuto, currentVersion)
}

// CheckWithSource is Check with an explicit update source ("auto", "github", or
// a mirror base URL prefix). It tries each resolved endpoint in order until one
// succeeds.
func CheckWithSource(ctx context.Context, source, currentVersion string) (*CheckResult, error) {
	var lastErr error
	for _, u := range releaseAPIURLs(source) {
		res, err := CheckWithBase(ctx, u, currentVersion)
		if err == nil {
			return res, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("无可用更新源")
	}
	return nil, lastErr
}

// ListReleases returns up to `limit` recent client releases (filtered to
// client-v* tags), newest first, resolved from the given update source.
func ListReleases(ctx context.Context, source string, limit int) ([]ReleaseInfo, error) {
	if limit <= 0 {
		limit = 10
	}
	var releases []ghRelease
	var lastErr error
	for _, u := range releaseAPIURLs(source) {
		rels, err := fetchReleases(ctx, u)
		if err != nil {
			lastErr = err
			continue
		}
		releases = rels
		lastErr = nil
		break
	}
	if releases == nil && lastErr != nil {
		return nil, lastErr
	}
	out := make([]ReleaseInfo, 0, limit)
	for i := range releases {
		r := &releases[i]
		if r.Draft || !strings.HasPrefix(r.TagName, TagPrefix) {
			continue
		}
		out = append(out, ReleaseInfo{
			Version:     NormalizeVersion(r.TagName),
			TagName:     r.TagName,
			Notes:       strings.TrimSpace(r.Body),
			ReleaseURL:  r.HTMLURL,
			PublishedAt: r.PublishedAt,
			Prerelease:  r.Prerelease,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// fetchReleases GETs and decodes the release list from an API endpoint.
func fetchReleases(ctx context.Context, apiURL string) ([]ghRelease, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "jbox-desktop")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("检查更新失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("检查更新失败: GitHub API HTTP %d", resp.StatusCode)
	}
	var releases []ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&releases); err != nil {
		return nil, fmt.Errorf("解析版本信息失败: %w", err)
	}
	return releases, nil
}

// CheckWithBase allows tests to point at an httptest server.
func CheckWithBase(ctx context.Context, apiURL, currentVersion string) (*CheckResult, error) {
	releases, err := fetchReleases(ctx, apiURL)
	if err != nil {
		return nil, err
	}

	curClean := NormalizeVersion(currentVersion)
	var best *ghRelease
	var bestVer string
	for i := range releases {
		r := &releases[i]
		// client-v* releases are published as prereleases so they don't hijack
		// the router's /releases/latest endpoint; only skip drafts.
		if r.Draft {
			continue
		}
		if !strings.HasPrefix(r.TagName, TagPrefix) {
			continue
		}
		ver := NormalizeVersion(r.TagName)
		if ver == "" {
			continue
		}
		if best == nil || CompareVersion(ver, bestVer) > 0 {
			best = r
			bestVer = ver
		}
	}

	if best == nil {
		return &CheckResult{
			CurrentVersion: curClean,
			LatestVersion:  curClean,
			HasUpdate:      false,
		}, nil
	}

	res := &CheckResult{
		CurrentVersion: curClean,
		LatestVersion:  bestVer,
		TagName:        best.TagName,
		HasUpdate:      CompareVersion(bestVer, curClean) > 0,
		Notes:          strings.TrimSpace(best.Body),
		ReleaseURL:     best.HTMLURL,
		PublishedAt:    best.PublishedAt,
	}
	for _, a := range best.Assets {
		lower := strings.ToLower(a.Name)
		if strings.HasSuffix(lower, "-x64-setup.exe") {
			res.DownloadURL = a.BrowserDownloadURL
			res.AssetName = a.Name
		} else if strings.HasSuffix(lower, "-x64-setup.exe.sha256") {
			res.SHA256URL = a.BrowserDownloadURL
		}
	}
	return res, nil
}

// FailClosedVerify forces DownloadAndVerify to refuse installing whenever the
// .sha256 asset is missing or its checksum cannot be parsed. It defaults to
// true (fail-closed); tests that need to exercise the legacy unverified path
// may set it false.
var FailClosedVerify = true

// DownloadAndVerify downloads the Windows setup executable into destDir (trying
// direct GitHub first, then DefaultMirrors) and verifies its SHA256 checksum
// before returning the saved path. Verification is fail-closed: a missing or
// unparseable .sha256 asset rejects the install.
func DownloadAndVerify(ctx context.Context, downloadURL, sha256URL, assetName, destDir string) (string, error) {
	if strings.TrimSpace(downloadURL) == "" {
		return "", errors.New("当前版本未找到 Windows 安装包资产")
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", fmt.Errorf("创建下载目录失败: %w", err)
	}
	if assetName == "" {
		assetName = "jbox-windows-setup.exe"
	}
	destPath := filepath.Join(destDir, filepath.Base(assetName))
	tmpPath := destPath + ".part"

	expectedHash := ""
	if strings.TrimSpace(sha256URL) == "" {
		if FailClosedVerify {
			return "", errors.New("当前版本缺少 SHA256 校验资产，拒绝安装")
		}
	} else {
		raw, err := fetchBytesWithMirrors(ctx, sha256URL, 4096)
		if err != nil {
			if FailClosedVerify {
				return "", fmt.Errorf("获取 SHA256 校验文件失败，拒绝安装: %w", err)
			}
		} else {
			fields := strings.Fields(string(raw))
			if len(fields) > 0 && len(fields[0]) == 64 {
				expectedHash = strings.ToLower(fields[0])
			}
		}
		if FailClosedVerify && expectedHash == "" {
			return "", errors.New("SHA256 校验文件格式无效，拒绝安装")
		}
	}

	actualHash, err := downloadFileWithMirrors(ctx, downloadURL, tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if expectedHash != "" && actualHash != expectedHash {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("安装包 SHA256 校验失败（期望 %s，实际 %s）", expectedHash[:12], actualHash[:12])
	}
	_ = os.Remove(destPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("保存安装包失败: %w", err)
	}
	return destPath, nil
}

func candidateURLs(rawURL string) []string {
	urls := []string{rawURL}
	if strings.HasPrefix(rawURL, "https://github.com/") || strings.HasPrefix(rawURL, "https://objects.githubusercontent.com/") {
		for _, m := range DefaultMirrors {
			urls = append(urls, m+rawURL)
		}
	}
	return urls
}

func fetchBytesWithMirrors(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	client := &http.Client{Timeout: 20 * time.Second}
	var lastErr error
	for _, u := range candidateURLs(rawURL) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, limit))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK && rerr == nil {
			return data, nil
		}
		lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil, lastErr
}

func downloadFileWithMirrors(ctx context.Context, rawURL, destPath string) (string, error) {
	client := &http.Client{Timeout: 5 * time.Minute}
	var lastErr error
	for _, u := range candidateURLs(rawURL) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
			continue
		}
		f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			resp.Body.Close()
			return "", err
		}
		h := sha256.New()
		_, copyErr := io.Copy(io.MultiWriter(f, h), resp.Body)
		resp.Body.Close()
		closeErr := f.Close()
		if copyErr == nil && closeErr == nil {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		if copyErr != nil {
			lastErr = copyErr
		} else {
			lastErr = closeErr
		}
	}
	return "", fmt.Errorf("下载安装包失败: %w", lastErr)
}

// NormalizeVersion strips "client-v" or "v" prefixes and whitespace.
func NormalizeVersion(v string) string {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "client-")
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	return s
}

// CompareVersion compares dotted numeric versions (e.g. "0.4.0" vs "0.3.5").
// Returns 1 if a > b, -1 if a < b, 0 if equal.
func CompareVersion(a, b string) int {
	pa := parseParts(NormalizeVersion(a))
	pb := parseParts(NormalizeVersion(b))
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		va, vb := 0, 0
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va > vb {
			return 1
		}
		if va < vb {
			return -1
		}
	}
	return 0
}

func parseParts(v string) []int {
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	if v == "" {
		return nil
	}
	raw := strings.Split(v, ".")
	out := make([]int, len(raw))
	for i, s := range raw {
		n, _ := strconv.Atoi(s)
		out[i] = n
	}
	return out
}
