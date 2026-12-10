package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultRepo = "jerryfang527/j-box"
const defaultVersion = "v2.0.14"

var updateMirrors = []string{
	"",
	"https://ghfast.top/",
	"https://gh-proxy.com/",
	"https://gh.llkk.cc/",
}

type updateState struct {
	mu           sync.Mutex
	running      bool
	stage        string
	message      string
	logs         []string
	cancel       context.CancelFunc
	cachedTag    string
	cachedNotes  string
	cachedURL    string
	cachedAt     time.Time
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
}

func (s *Service) repoName() string {
	if r := strings.TrimSpace(os.Getenv("JBOX_REPO")); r != "" {
		return r
	}
	return defaultRepo
}

func (s *Service) currentVersion() string {
	ver := defaultVersion
	if b, err := os.ReadFile(filepath.Join(s.rootDir, "meta.json")); err == nil {
		var meta map[string]any
		if json.Unmarshal(b, &meta) == nil {
			if v, ok := meta["version"].(string); ok && strings.TrimSpace(v) != "" {
				ver = strings.TrimSpace(v)
			}
		}
	}
	return ver
}

func (s *Service) setUpdateStatus(running bool, stage, msg string) {
	s.upd.mu.Lock()
	defer s.upd.mu.Unlock()
	s.upd.running = running
	s.upd.stage = stage
	s.upd.message = msg
	if msg != "" {
		line := time.Now().Format("15:04:05") + " [" + stage + "] " + msg
		s.upd.logs = append(s.upd.logs, line)
		if len(s.upd.logs) > 60 {
			s.upd.logs = s.upd.logs[len(s.upd.logs)-60:]
		}
	}
}

func (s *Service) getUpdateStatusSnapshot() (bool, string, string, string) {
	s.upd.mu.Lock()
	defer s.upd.mu.Unlock()
	stage := s.upd.stage
	if stage == "" {
		stage = "idle"
	}
	return s.upd.running, stage, s.upd.message, strings.Join(s.upd.logs, "\n")
}

func parseSemver(v string) [3]int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	var out [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		out[i], _ = strconv.Atoi(parts[i])
	}
	return out
}

func isNewerVersion(current, latest string) bool {
	if latest == "" || latest == "custom" {
		return false
	}
	if current == "" || current == "custom" {
		return true
	}
	c := parseSemver(current)
	l := parseSemver(latest)
	for i := 0; i < 3; i++ {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

func (s *Service) fetchLatestTagViaRedirect(ctx context.Context) (string, error) {
	rawURL := fmt.Sprintf("https://github.com/%s/releases/latest", s.repoName())
	client := &http.Client{
		Timeout: 12 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var lastErr error
	for _, mirror := range updateMirrors {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, mirror+rawURL, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "jbox-panel")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		loc := resp.Header.Get("Location")
		resp.Body.Close()
		if idx := strings.LastIndex(loc, "/tag/"); idx >= 0 {
			tag := strings.TrimSpace(loc[idx+5:])
			if tag != "" {
				return tag, nil
			}
		}
		lastErr = fmt.Errorf("HTTP %d from %s%s", resp.StatusCode, mirror, rawURL)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("failed to resolve latest release tag")
	}
	return "", lastErr
}

func (s *Service) fetchLatestRelease(ctx context.Context) (*ghRelease, error) {
	tag, err := s.fetchLatestTagViaRedirect(ctx)
	if err != nil {
		// Fallback to GitHub API if redirect resolution failed
		apiURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", s.repoName())
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
		if rerr != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "jbox-panel")
		resp, derr := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if derr != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("GitHub API status %d (%v)", resp.StatusCode, err)
		}
		var rel ghRelease
		if jerr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); jerr != nil || rel.TagName == "" {
			return nil, err
		}
		tag = rel.TagName
		s.upd.mu.Lock()
		s.upd.cachedTag = rel.TagName
		s.upd.cachedNotes = rel.Body
		s.upd.cachedURL = rel.HTMLURL
		s.upd.cachedAt = time.Now()
		s.upd.mu.Unlock()
		return &rel, nil
	}

	rel := &ghRelease{
		TagName: tag,
		HTMLURL: fmt.Sprintf("https://github.com/%s/releases/tag/%s", s.repoName(), tag),
	}
	// Best-effort fetch release notes; ignore 403 rate limits gracefully.
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/tags/%s", s.repoName(), tag)
	if req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil); rerr == nil {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "jbox-panel")
		if resp, derr := (&http.Client{Timeout: 6 * time.Second}).Do(req); derr == nil {
			if resp.StatusCode == http.StatusOK {
				var full ghRelease
				if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&full) == nil {
					rel.Body = full.Body
					if full.HTMLURL != "" {
						rel.HTMLURL = full.HTMLURL
					}
				}
			}
			resp.Body.Close()
		}
	}

	if rel.Body == "" {
		rel.Body = s.fetchReleaseNotesFromHTML(ctx, tag)
	}

	s.upd.mu.Lock()
	s.upd.cachedTag = rel.TagName
	s.upd.cachedNotes = rel.Body
	s.upd.cachedURL = rel.HTMLURL
	s.upd.cachedAt = time.Now()
	s.upd.mu.Unlock()
	return rel, nil
}

var (
	reReleaseBodyDiv = regexp.MustCompile(`(?s)<div[^>]*class="[^"]*markdown-body[^"]*"[^>]*>(.*?)</div>`)
	reHTMLTag        = regexp.MustCompile(`<[^>]+>`)
	reMultiBlankLine = regexp.MustCompile(`\n{3,}`)
)

func (s *Service) fetchReleaseNotesFromHTML(ctx context.Context, tag string) string {
	if tag == "" {
		return ""
	}
	rawURL := fmt.Sprintf("https://github.com/%s/releases/tag/%s", s.repoName(), tag)
	client := &http.Client{Timeout: 8 * time.Second}
	for _, mirror := range updateMirrors {
		if ctx.Err() != nil {
			return ""
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, mirror+rawURL, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "jbox-panel")
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		resp.Body.Close()
		m := reReleaseBodyDiv.FindStringSubmatch(string(raw))
		if len(m) < 2 {
			continue
		}
		txt := m[1]
		txt = strings.ReplaceAll(txt, "<li>", "\n- ")
		txt = strings.ReplaceAll(txt, "</li>", "")
		txt = strings.ReplaceAll(txt, "<br>", "\n")
		txt = strings.ReplaceAll(txt, "<br/>", "\n")
		txt = strings.ReplaceAll(txt, "</p>", "\n")
		txt = strings.ReplaceAll(txt, "</h2>", "\n")
		txt = strings.ReplaceAll(txt, "</h3>", "\n")
		txt = reHTMLTag.ReplaceAllString(txt, "")
		txt = html.UnescapeString(txt)
		lines := strings.Split(txt, "\n")
		var clean []string
		for _, l := range lines {
			t := strings.TrimSpace(l)
			if t != "" {
				clean = append(clean, t)
			}
		}
		out := reMultiBlankLine.ReplaceAllString(strings.Join(clean, "\n"), "\n\n")
		if out != "" {
			return out
		}
	}
	return ""
}

// HandleUpdateCheck serves GET /api/jbox/update/check.
func (s *Service) HandleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	cur := s.currentVersion()
	rel, err := s.fetchLatestRelease(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":          err.Error(),
			"current":        cur,
			"currentVersion": cur,
		})
		return
	}
	hasUpdate := isNewerVersion(cur, rel.TagName)
	writeJSON(w, http.StatusOK, map[string]any{
		"current":        cur,
		"latest":         rel.TagName,
		"currentVersion": cur,
		"latestVersion":  rel.TagName,
		"hasUpdate":      hasUpdate,
		"url":            rel.HTMLURL,
	})
}

// HandleUpdateNotes serves GET /api/jbox/update/notes.
func (s *Service) HandleUpdateNotes(w http.ResponseWriter, r *http.Request) {
	latest := strings.TrimSpace(r.URL.Query().Get("latest"))
	s.upd.mu.Lock()
	tag, notes, u := s.upd.cachedTag, s.upd.cachedNotes, s.upd.cachedURL
	fresh := time.Since(s.upd.cachedAt) < 10*time.Minute
	s.upd.mu.Unlock()

	if !fresh || (latest != "" && tag != latest) || notes == "" {
		if rel, err := s.fetchLatestRelease(r.Context()); err == nil {
			notes = rel.Body
			u = rel.HTMLURL
		}
		if notes == "" && latest != "" {
			notes = s.fetchReleaseNotesFromHTML(r.Context(), latest)
			if u == "" {
				u = fmt.Sprintf("https://github.com/%s/releases/tag/%s", s.repoName(), latest)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"notes": notes,
		"note":  notes,
		"url":   u,
	})
}

// HandleUpdateAction serves POST /api/jbox/update/run and /cancel.
func (s *Service) HandleUpdateAction(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/cancel") {
		s.upd.mu.Lock()
		cancel := s.upd.cancel
		running := s.upd.running
		s.upd.mu.Unlock()
		if running && cancel != nil {
			cancel()
			s.setUpdateStatus(false, "cancelled", "已取消更新")
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	var req struct {
		Expect string `json:"expect"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)

	if err := s.startAsyncUpdate(strings.TrimSpace(req.Expect)); err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) startAsyncUpdate(targetVer string) error {
	s.upd.mu.Lock()
	if s.upd.running {
		s.upd.mu.Unlock()
		return fmt.Errorf("更新正在进行中")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.upd.running = true
	s.upd.stage = "starting"
	s.upd.message = "正在准备更新..."
	s.upd.logs = nil
	s.upd.cancel = cancel
	s.upd.mu.Unlock()

	go s.runUpdateWorker(ctx, targetVer)
	return nil
}

func (s *Service) runUpdateWorker(ctx context.Context, targetVer string) {
	defer func() {
		s.upd.mu.Lock()
		s.upd.cancel = nil
		s.upd.mu.Unlock()
	}()

	if targetVer == "" {
		s.setUpdateStatus(true, "checking", "正在查询最新版本...")
		rel, err := s.fetchLatestRelease(ctx)
		if err != nil {
			s.setUpdateStatus(false, "failed", "获取最新版本失败: "+err.Error())
			return
		}
		targetVer = rel.TagName
	}

	if !isNewerVersion(s.currentVersion(), targetVer) {
		s.setUpdateStatus(false, "done", "当前已是最新版本 "+s.currentVersion())
		return
	}

	archTag := "linux-amd64"
	if runtime.GOARCH == "arm64" {
		archTag = "linux-arm64"
	}
	rawURL := fmt.Sprintf("https://github.com/%s/releases/download/%s/jbox-%s-%s.tar.gz", s.repoName(), targetVer, targetVer, archTag)
	tmpTar := filepath.Join(os.TempDir(), fmt.Sprintf("jbox-update-%s.tar.gz", targetVer))
	defer os.Remove(tmpTar)

	s.setUpdateStatus(true, "downloading", "正在下载 "+targetVer+" ...")
	if err := s.downloadWithMirrors(ctx, targetVer, rawURL, tmpTar); err != nil {
		if ctx.Err() != nil {
			s.setUpdateStatus(false, "cancelled", "已取消下载")
			return
		}
		s.setUpdateStatus(false, "failed", "下载失败: "+err.Error())
		return
	}

	s.setUpdateStatus(true, "extracting", "正在解压并更新文件...")
	if out, err := exec.CommandContext(ctx, "tar", "-xzf", tmpTar, "-C", s.rootDir).CombinedOutput(); err != nil {
		s.setUpdateStatus(false, "failed", fmt.Sprintf("解压失败: %v (%s)", err, strings.TrimSpace(string(out))))
		return
	}

	for _, dir := range []string{"bin", "debian/bin", "debian/shim", "openwrt/bin", "openwrt/initd"} {
		entries, err := os.ReadDir(filepath.Join(s.rootDir, dir))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				_ = os.Chmod(filepath.Join(s.rootDir, dir, e.Name()), 0o755)
			}
		}
	}

	jboxCLI := filepath.Join(s.rootDir, "debian", "bin", "jbox")
	if _, err := os.Stat(jboxCLI); err == nil {
		_ = os.Remove("/usr/local/bin/jbox")
		_ = os.Symlink(jboxCLI, "/usr/local/bin/jbox")
	}

	s.updateMetaVersion(targetVer)
	_ = os.Remove(filepath.Join(s.rootDir, "etc", "mihomo.yaml"))
	_ = os.Remove(filepath.Join(s.rootDir, "etc", "config.json"))
	s.setUpdateStatus(false, "done", "已更新至 "+targetVer+"，正在重启面板...")

	if runtime.GOOS == "linux" {
		mosdnsUnitSrc := filepath.Join(s.rootDir, "debian", "systemd", "jbox-mosdns.service")
		if data, err := os.ReadFile(mosdnsUnitSrc); err == nil {
			_ = os.WriteFile("/etc/systemd/system/jbox-mosdns.service", data, 0o644)
		}
		_ = exec.Command("systemctl", "daemon-reload").Run()
		go func() {
			time.Sleep(800 * time.Millisecond)
			_ = exec.Command("systemctl", "restart", "jbox-panel").Run()
			if exec.Command("systemctl", "is-active", "--quiet", "jbox-mosdns").Run() == nil {
				_ = exec.Command("systemctl", "restart", "jbox-mosdns").Run()
			}
			if exec.Command("systemctl", "is-active", "--quiet", "jbox").Run() == nil {
				_ = exec.Command("systemctl", "restart", "jbox").Run()
			}
		}()
	}
}

func (s *Service) updateMetaVersion(ver string) {
	metaPath := filepath.Join(s.rootDir, "meta.json")
	meta := map[string]any{}
	if b, err := os.ReadFile(metaPath); err == nil {
		_ = json.Unmarshal(b, &meta)
	}
	meta["version"] = ver
	if out, err := json.MarshalIndent(meta, "", "  "); err == nil {
		_ = os.WriteFile(metaPath, out, 0o644)
	}
}

func (s *Service) setDownloadProgress(msg string) {
	s.upd.mu.Lock()
	s.upd.message = msg
	s.upd.mu.Unlock()
}

func (s *Service) downloadWithMirrors(ctx context.Context, targetVer, rawURL, dstPath string) error {
	var lastErr error
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 8 * time.Second}).DialContext,
		ResponseHeaderTimeout: 12 * time.Second,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   10 * time.Minute,
	}
	for _, mirror := range updateMirrors {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		label := "GitHub 直连"
		if mirror != "" {
			label = strings.TrimSuffix(strings.TrimPrefix(mirror, "https://"), "/")
		}
		s.setUpdateStatus(true, "downloading", "尝试下载源: "+label)
		dlURL := mirror + rawURL

		attemptCtx, attemptCancel := context.WithCancel(ctx)
		req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, dlURL, nil)
		if err != nil {
			attemptCancel()
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "jbox-panel")
		resp, err := client.Do(req)
		if err != nil {
			attemptCancel()
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			attemptCancel()
			lastErr = fmt.Errorf("HTTP %d from %s", resp.StatusCode, label)
			continue
		}
		f, err := os.Create(dstPath)
		if err != nil {
			resp.Body.Close()
			attemptCancel()
			return err
		}

		totalBytes := resp.ContentLength
		var downloaded int64
		var mu sync.Mutex
		doneCh := make(chan struct{})

		go func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			start := time.Now()
			lastCheckAt := start
			var lastBytes int64
			for {
				select {
				case <-doneCh:
					return
				case <-attemptCtx.Done():
					return
				case now := <-ticker.C:
					mu.Lock()
					cur := downloaded
					mu.Unlock()
					mb := float64(cur) / (1024 * 1024)
					elapsed := now.Sub(start).Seconds()
					speedKB := 0.0
					if elapsed > 0 {
						speedKB = float64(cur) / 1024 / elapsed
					}
					if totalBytes > 0 {
						totMB := float64(totalBytes) / (1024 * 1024)
						s.setDownloadProgress(fmt.Sprintf("正在下载 %s (%s): %.1f / %.1f MB (%.0f KB/s)", targetVer, label, mb, totMB, speedKB))
					} else {
						s.setDownloadProgress(fmt.Sprintf("正在下载 %s (%s): %.1f MB (%.0f KB/s)", targetVer, label, mb, speedKB))
					}
					// If stalled or slower than 100 KB/s over a 12s window, fail fast to next mirror.
					if now.Sub(lastCheckAt) >= 12*time.Second {
						delta := cur - lastBytes
						if delta < 1200*1024 {
							lastErr = fmt.Errorf("%s 下载过慢或卡顿 (%.0f KB/s)", label, float64(delta)/1024/now.Sub(lastCheckAt).Seconds())
							attemptCancel()
							return
						}
						lastCheckAt = now
						lastBytes = cur
					}
				}
			}
		}()

		buf := make([]byte, 32*1024)
		var copyErr error
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				if _, werr := f.Write(buf[:n]); werr != nil {
					copyErr = werr
					break
				}
				mu.Lock()
				downloaded += int64(n)
				mu.Unlock()
			}
			if rerr != nil {
				if rerr != io.EOF {
					copyErr = rerr
				}
				break
			}
		}
		close(doneCh)
		closeErr := f.Close()
		resp.Body.Close()
		attemptCancel()

		if copyErr != nil {
			if lastErr == nil {
				lastErr = copyErr
			}
			continue
		}
		if closeErr != nil {
			lastErr = closeErr
			continue
		}
		return nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("all download mirrors failed")
	}
	return lastErr
}

// startAutoUpdater periodically checks Profile.Updates.Openbox and triggers upgrades on schedule.
func (s *Service) startAutoUpdater() {
	if s.store == nil || s.rootDir == "" || runtime.GOOS != "linux" {
		return
	}
	go func() {
		ticker := time.NewTicker(15 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			s.checkAndRunAutoUpdate()
		}
	}()
}

func (s *Service) checkAndRunAutoUpdate() {
	raw, ok, err := s.store.GetKV("__internal_profile_json")
	if err != nil || !ok || raw == "" {
		return
	}
	var prof struct {
		Updates struct {
			Jbox struct {
				Auto bool `json:"auto"`
				Days int  `json:"days"`
				Hour int  `json:"hour"`
			} `json:"jbox"`
		} `json:"updates"`
	}
	if json.Unmarshal([]byte(raw), &prof) != nil || !prof.Updates.Jbox.Auto {
		return
	}
	now := time.Now()
	if now.Hour() != prof.Updates.Jbox.Hour {
		return
	}
	days := prof.Updates.Jbox.Days
	if days < 1 {
		days = 1
	}
	if lastStr, ok, err := s.store.GetKV("__jbox_last_auto_update_at"); err == nil && ok && lastStr != "" {
		if ts, err := strconv.ParseInt(lastStr, 10, 64); err == nil {
			if now.Sub(time.Unix(ts, 0)) < time.Duration(days)*24*time.Hour-time.Hour {
				return
			}
		}
	}
	_ = s.store.SetKV("__jbox_last_auto_update_at", strconv.FormatInt(now.Unix(), 10))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	rel, err := s.fetchLatestRelease(ctx)
	cancel()
	if err != nil || !isNewerVersion(s.currentVersion(), rel.TagName) {
		return
	}
	_ = s.startAsyncUpdate(rel.TagName)
}
