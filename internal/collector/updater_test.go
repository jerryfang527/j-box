package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeELF builds a minimal buffer that passes validateELFBinary: ELF magic plus
// a matching e_machine (only checked on linux hosts).
func fakeELF(machine byte) []byte {
	b := make([]byte, 64)
	copy(b, "\x7fELF")
	b[18] = machine
	return b
}

func TestValidateStagedUpdateAndPromote(t *testing.T) {
	stage := t.TempDir()
	mustWrite := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(stage, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(filepath.Join("bin", "jbox-panel"), fakeELF(62))
	mustWrite(filepath.Join("bin", "sing-box"), fakeELF(183))
	mustWrite(filepath.Join("etc", "keep.yaml"), []byte("user-config: keepme\n"))

	if err := validateStagedUpdate(stage); err != nil {
		t.Fatalf("expected valid stage, got %v", err)
	}

	// Corrupt the kernel binary → validation must fail and refuse promotion.
	bad := append([]byte("NOELF"), fakeELF(183)[4:]...)
	if err := os.WriteFile(filepath.Join(stage, "bin", "sing-box"), bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := validateStagedUpdate(stage); err == nil {
		t.Fatal("expected corrupted kernel binary to fail validation")
	}

	// Restore and verify atomic promotion into a fresh root.
	if err := os.WriteFile(filepath.Join(stage, "bin", "sing-box"), fakeELF(183), 0o755); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := promoteStagedUpdate(stage, root); err != nil {
		t.Fatalf("promote: %v", err)
	}
	for _, rel := range []string{"bin/jbox-panel", "bin/sing-box", "etc/keep.yaml"} {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("promoted %s missing: %v", rel, err)
		}
		if rel == "etc/keep.yaml" && string(data) != "user-config: keepme\n" {
			t.Fatalf("promoted config content mismatch: %q", data)
		}
	}
}

func TestDownloadWithMirrorsNoRace(t *testing.T) {
	payload := strings.Repeat("jbox-update-payload-", 60*1024) // ~1.2MB
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
		_, _ = io.WriteString(w, payload)
	}))
	defer okSrv.Close()
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer failSrv.Close()

	oldMirrors := updateMirrors
	updateMirrors = []string{failSrv.URL, okSrv.URL}
	defer func() { updateMirrors = oldMirrors }()

	dir := t.TempDir()
	svc := NewService(dir, nil)

	// Concurrent runs across goroutines; -race will flag any unsynchronised
	// lastErr / progress access inside downloadWithMirrors.
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			dst := filepath.Join(dir, fmt.Sprintf("f%d.bin", i))
			errs[i] = svc.downloadWithMirrors(context.Background(), "v1", "/pkg", dst)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("download %d failed: %v", i, err)
		}
		got, rerr := os.ReadFile(filepath.Join(dir, fmt.Sprintf("f%d.bin", i)))
		if rerr != nil || len(got) != len(payload) {
			t.Fatalf("download %d produced %d bytes (%v), want %d", i, len(got), rerr, len(payload))
		}
	}
}

func TestRunUpdateWorkerResetsRunning(t *testing.T) {
	t.Run("normal exit", func(t *testing.T) {
		dir := t.TempDir()
		meta := map[string]any{"version": "v9.9.9"}
		b, _ := json.Marshal(meta)
		if err := os.WriteFile(filepath.Join(dir, "meta.json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		svc := NewService(dir, nil)
		svc.setUpdateStatus(true, "starting", "boot")
		// target older than current → worker returns via the done path.
		svc.runUpdateWorker(context.Background(), "v1.0.0")
		running, _, msg, _ := svc.getUpdateStatusSnapshot()
		if running {
			t.Fatalf("running still true after normal exit (msg=%s)", msg)
		}
	})

	t.Run("panic exit", func(t *testing.T) {
		oldHook := updateWorkerTestHook
		updateWorkerTestHook = func() { panic("boom") }
		defer func() { updateWorkerTestHook = oldHook }()

		svc := NewService(t.TempDir(), nil)
		svc.setUpdateStatus(true, "starting", "boot")
		svc.runUpdateWorker(context.Background(), "v1.0.0")
		running, stage, msg, _ := svc.getUpdateStatusSnapshot()
		if running {
			t.Fatalf("running still true after panic (stage=%s msg=%s)", stage, msg)
		}
		if stage != "failed" {
			t.Fatalf("stage after panic = %q, want failed", stage)
		}
	})

	t.Run("startAsyncUpdate resets after completion", func(t *testing.T) {
		svc := NewService(t.TempDir(), nil)
		if err := svc.startAsyncUpdate("v1.0.0"); err != nil {
			t.Fatalf("startAsyncUpdate: %v", err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for {
			running, _, _, _ := svc.getUpdateStatusSnapshot()
			if !running {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("running flag not reset within 3s")
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}
