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
const defaultVersion = "v2.2.1"

var updateMirrors = []string{
	"",
	"https://ghfast.top/",
	"https://gh-proxy.com/",
	"https://gh.llkk.cc/",
}

type updateState struct {
	mu          sync.Mutex
	running     bool
	stage       string
	message     string
	logs        []string
	cancel      context.CancelFunc
	cachedTag   string
	cachedNotes string
	cachedURL   string
	cachedAt    time.Time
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

// updateWorkerTestHook, when non-nil, is invoked at the start of runUpdateWorker.
// It exists purely so unit tests can simulate a panic inside the worker.
var updateWorkerTestHook func()

func (s *Service) runUpdateWorker(ctx context.Context, targetVer string) {
	defer func() {
		if p := recover(); p != nil {
			s.setUpdateStatus(false, "failed", fmt.Sprintf("升级过程异常退出: %v", p))
		}
		// Always reset the running flag, no matter whether the worker returned
		// normally, errored out or panicked — otherwise the updater wedges in a
		// permanent "running" state and every future /update/run gets 409.
		s.upd.mu.Lock()
		s.upd.running = false
		s.upd.cancel = nil
		s.upd.mu.Unlock()
	}()

	if updateWorkerTestHook != nil {
		updateWorkerTestHook()
	}
	s.doUpdate(ctx, targetVer)
}

func (s *Service) doUpdate(ctx context.Context, targetVer string) {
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

	s.setUpdateStatus(true, "extracting", "正在解压并校验更新包...")
	stageDir := filepath.Join(s.rootDir, ".update-staging")
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		s.setUpdateStatus(false, "failed", "创建 staging 目录失败: "+err.Error())
		return
	}
	if out, err := exec.CommandContext(ctx, "tar", "-xzf", tmpTar, "-C", stageDir).CombinedOutput(); err != nil {
		_ = os.RemoveAll(stageDir)
		s.setUpdateStatus(false, "failed", fmt.Sprintf("解压失败: %v (%s)", err, strings.TrimSpace(string(out))))
		return
	}
	if err := validateStagedUpdate(stageDir); err != nil {
		_ = os.RemoveAll(stageDir)
		s.setUpdateStatus(false, "failed", "更新包校验失败（已放弃替换，避免变砖）: "+err.Error())
		return
	}

	s.setUpdateStatus(true, "extracting", "校验通过，正在替换文件...")
	if err := promoteStagedUpdate(stageDir, s.rootDir); err != nil {
		_ = os.RemoveAll(stageDir)
		s.setUpdateStatus(false, "failed", "替换文件失败: "+err.Error())
		return
	}
	_ = os.RemoveAll(stageDir)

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
	// NOTE: etc/mihomo.yaml and etc/config.json carry the user's running
	// configuration — they must never be deleted here. New releases ship
	// defaults as *.example / template files inside the package instead.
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

// elfMachine values we know how to validate.
const (
	elfMachX8664   = 62
	elfMachAARCH64 = 183
)

// validateELFBinary checks that data is a plausible non-empty ELF executable
// and, when the host is Linux and the target arch is known, that the
// e_machine field matches runtime.GOARCH so we never ship a wrong-arch kernel.
func validateELFBinary(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(b) < 20 {
		return fmt.Errorf("%s: 文件过小 (%d bytes)，不是合法二进制", filepath.Base(path), len(b))
	}
	if string(b[:4]) != "\x7fELF" {
		return fmt.Errorf("%s: 缺少 ELF 魔数", filepath.Base(path))
	}
	want := uint16(0)
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64":
		want = elfMachX8664
	case "linux/arm64":
		want = elfMachAARCH64
	}
	if want != 0 {
		got := uint16(b[18]) | uint16(b[19])<<8
		if got != want {
			return fmt.Errorf("%s: ELF 架构不匹配 (e_machine=%d, 期望 %d)", filepath.Base(path), got, want)
		}
	}
	return nil
}

// validateStagedUpdate refuses to promote an update package whose key binaries
// are missing, empty or not valid ELF images for this architecture.
func validateStagedUpdate(stageDir string) error {
	panelBin := filepath.Join(stageDir, "bin", "jbox-panel")
	if fi, err := os.Stat(panelBin); err != nil || fi.IsDir() || fi.Size() == 0 {
		return fmt.Errorf("bin/jbox-panel 缺失或为空")
	}
	if err := validateELFBinary(panelBin); err != nil {
		return err
	}
	hasKernel := false
	for _, name := range []string{"sing-box", "mihomo", "mosdns"} {
		p := filepath.Join(stageDir, "bin", name)
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() || fi.Size() == 0 {
			continue
		}
		if err := validateELFBinary(p); err != nil {
			return err
		}
		hasKernel = true
	}
	if !hasKernel {
		return fmt.Errorf("bin/ 中未找到 sing-box/mihomo/mosdns 内核二进制")
	}
	return nil
}

// promoteStagedUpdate atomically moves validated staged files over the live
// installation. Both directories live under rootDir so rename(2) never crosses
// a filesystem boundary; rename over an existing file is atomic on POSIX.
func promoteStagedUpdate(stageDir, rootDir string) error {
	return filepath.WalkDir(stageDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(stageDir, path)
		if err != nil || rel == "." {
			return err
		}
		dst := filepath.Join(rootDir, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.Rename(path, dst)
	})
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
		// stallCh carries a failure detected by the progress watcher back to
		// the main loop. The watcher must never write lastErr directly — that
		// was a data race with the main goroutine.
		stallCh := make(chan error, 1)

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
							select {
							case stallCh <- fmt.Errorf("%s 下载过慢或卡顿 (%.0f KB/s)", label, float64(delta)/1024/now.Sub(lastCheckAt).Seconds()):
							default:
							}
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
			select {
			case err := <-stallCh:
				copyErr = err
			default:
			}
			if copyErr != nil {
				break
			}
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

// StartAutoUpdater periodically checks Profile.Updates.Openbox and triggers upgrades on schedule.
// The goroutine exits when ctx is cancelled (panel shutdown).
func (s *Service) StartAutoUpdater(ctx context.Context) {
	if s.store == nil || s.rootDir == "" || runtime.GOOS != "linux" {
		return
	}
	go func() {
		ticker := time.NewTicker(15 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.checkAndRunAutoUpdate()
			}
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
