package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWriteFileAtomicContentAndPerm(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "config.json")

	if err := writeFileAtomic(path, []byte(`{"a":1}`), 0o640); err != nil {
		t.Fatalf("writeFileAtomic: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(data) != `{"a":1}` {
		t.Fatalf("content = %q", string(data))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o640 {
		t.Fatalf("perm = %o, want 640", got)
	}

	// Overwrite existing file atomically and check no temp files remain.
	if err := writeFileAtomic(path, []byte("second"), 0o644); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	data, _ = os.ReadFile(path)
	if string(data) != "second" {
		t.Fatalf("content after overwrite = %q", string(data))
	}
	info, _ = os.Stat(path)
	if got := info.Mode().Perm(); got != 0o644 {
		t.Fatalf("perm after overwrite = %o, want 644", got)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

func TestRunCommandTimeout(t *testing.T) {
	start := time.Now()
	_, err := runCommandWithTimeout(200*time.Millisecond, 4096, "sh", "-c", "sleep 10")
	if err == nil {
		t.Fatalf("expected timeout error")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}
}

func TestRunCommandOutputTruncation(t *testing.T) {
	out, err := runCommandWithTimeout(5*time.Second, 1024, "sh", "-c", `i=0; while [ $i -lt 3000 ]; do printf 'AAAAAAAAAA'; i=$((i+1)); done`)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(out, "output truncated") {
		t.Fatalf("expected truncation marker, got len=%d", len(out))
	}
	body := strings.TrimSuffix(out, "\n...[output truncated]")
	if len(body) > 1024 {
		t.Fatalf("truncated body len = %d, want <= 1024", len(body))
	}
	if len(body) < 1000 {
		t.Fatalf("truncated body too short: %d", len(body))
	}
}

func TestRunControlDevModeOnNonLinux(t *testing.T) {
	m := &Manager{rootDir: t.TempDir(), platform: "systemd"}
	out, err := m.runControl("status")
	if err != nil {
		t.Fatalf("runControl: %v", err)
	}
	if !strings.Contains(out, "skipped status") {
		t.Fatalf("unexpected output: %q", out)
	}
}

func TestReloadIfRunningDebounce(t *testing.T) {
	var calls atomic.Int32
	m := &Manager{
		rootDir:      t.TempDir(),
		reloadWindow: 120 * time.Millisecond,
		reloadFn: func() {
			calls.Add(1)
		},
	}
	for i := 0; i < 5; i++ {
		m.ReloadIfRunning()
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(400 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("debounced calls = %d, want 1", got)
	}

	// A later trigger fires again.
	m.ReloadIfRunning()
	time.Sleep(300 * time.Millisecond)
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls after second trigger = %d, want 2", got)
	}
}

func writeFakeKernel(t *testing.T, rootDir, kernel string, exitCode string) {
	t.Helper()
	binDir := filepath.Join(rootDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	script := "#!/bin/sh\necho \"fake " + kernel + " $*\"\nexit " + exitCode + "\n"
	if err := os.WriteFile(filepath.Join(binDir, kernel), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake kernel: %v", err)
	}
}

func TestPreflightFailurePreservesExistingConfig(t *testing.T) {
	root := t.TempDir()
	etcDir := filepath.Join(root, "etc")
	if err := os.MkdirAll(etcDir, 0o755); err != nil {
		t.Fatalf("mkdir etc: %v", err)
	}
	oldContent := "old: config\n"
	cfgPath := filepath.Join(etcDir, "mihomo.yaml")
	if err := os.WriteFile(cfgPath, []byte(oldContent), 0o644); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	writeFakeKernel(t, root, "mihomo", "1") // preflight fails

	m := &Manager{rootDir: root, platform: "systemd"}
	files := map[string][]byte{
		cfgPath:                                []byte("new: config\n"),
		filepath.Join(etcDir, "router-kernel"): []byte("mihomo\n"),
	}
	if _, err := m.writeConfigWithPreflight("mihomo", files); err == nil {
		t.Fatalf("expected preflight failure")
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if string(got) != oldContent {
		t.Fatalf("existing config was modified: %q", string(got))
	}
	if _, err := os.Stat(filepath.Join(etcDir, "router-kernel")); !os.IsNotExist(err) {
		t.Fatalf("router-kernel should not exist after failed preflight (err=%v)", err)
	}
}

func TestPreflightSuccessWritesAndBackupRestores(t *testing.T) {
	root := t.TempDir()
	etcDir := filepath.Join(root, "etc")
	if err := os.MkdirAll(etcDir, 0o755); err != nil {
		t.Fatalf("mkdir etc: %v", err)
	}
	oldContent := "old: config\n"
	cfgPath := filepath.Join(etcDir, "mihomo.yaml")
	if err := os.WriteFile(cfgPath, []byte(oldContent), 0o644); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	writeFakeKernel(t, root, "mihomo", "0") // preflight passes

	m := &Manager{rootDir: root, platform: "systemd"}
	newContent := "new: config\n"
	files := map[string][]byte{
		cfgPath:                                []byte(newContent),
		filepath.Join(etcDir, "router-kernel"): []byte("mihomo\n"),
	}
	backups, err := m.writeConfigWithPreflight("mihomo", files)
	if err != nil {
		t.Fatalf("writeConfigWithPreflight: %v", err)
	}
	got, _ := os.ReadFile(cfgPath)
	if string(got) != newContent {
		t.Fatalf("config not written: %q", string(got))
	}

	// Simulate a restart failure rolling back to the backup.
	restoreFiles(backups)
	got, _ = os.ReadFile(cfgPath)
	if string(got) != oldContent {
		t.Fatalf("restore did not restore old content: %q", string(got))
	}
	if _, err := os.Stat(filepath.Join(etcDir, "router-kernel")); !os.IsNotExist(err) {
		t.Fatalf("router-kernel should be removed on restore (err=%v)", err)
	}
}

func TestValidateKernelConfigNoBinarySkips(t *testing.T) {
	m := &Manager{rootDir: t.TempDir(), platform: "systemd"}
	if err := m.validateKernelConfig("sing-box", `{"x":1}`); err != nil {
		t.Fatalf("expected nil when binary absent, got %v", err)
	}
}

func TestValidateKernelConfigUsesCheckArgs(t *testing.T) {
	root := t.TempDir()
	writeFakeKernel(t, root, "sing-box", "0")
	m := &Manager{rootDir: root, platform: "systemd"}
	if err := m.validateKernelConfig("sing-box", `{"x":1}`); err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	// Ensure temp preflight files were cleaned up.
	entries, _ := os.ReadDir(filepath.Join(root, "etc"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".preflight-") {
			t.Fatalf("leftover preflight temp: %s", e.Name())
		}
	}
}
