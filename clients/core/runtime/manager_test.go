package runtime

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The mock kernel is this test binary re-executed with JB_MOCK_KERNEL=1.
// TestMain intercepts before running any tests.
func TestMain(m *testing.M) {
	if os.Getenv("JB_MOCK_KERNEL") == "1" {
		mockKernelMain()
		return
	}
	os.Exit(m.Run())
}

func mockKernelMain() {
	fmt.Fprintln(os.Stdout, "mock kernel started")
	if n, err := strconv.Atoi(os.Getenv("JB_MOCK_LINES")); err == nil && n > 0 {
		for i := 0; i < n; i++ {
			fmt.Fprintf(os.Stdout, "log line %d\n", i)
		}
	}
	if ms, err := strconv.Atoi(os.Getenv("JB_MOCK_EXIT_AFTER_MS")); err == nil && ms > 0 {
		time.Sleep(time.Duration(ms) * time.Millisecond)
		return // exit on its own -> unexpected exit for the parent
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	<-sig // graceful exit on SIGTERM
}

func mockEnv(t *testing.T, extra map[string]string) {
	t.Helper()
	t.Setenv("JB_MOCK_KERNEL", "1")
	for k, v := range extra {
		t.Setenv(k, v)
	}
}

func newManager(t *testing.T) *Manager {
	t.Helper()
	m := New(t.TempDir(), nil)
	m.SetBinary(KernelSingBox, os.Args[0])
	m.SetBinary(KernelMihomo, os.Args[0])
	return m
}

func waitForState(t *testing.T, m *Manager, state string, timeout time.Duration) Status {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if st := m.Status(); st.State == state {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("state %q not reached in %v, last=%+v", state, timeout, m.Status())
	return Status{}
}

// waitForLogs polls until a log line containing substr is captured.
func waitForLogs(t *testing.T, m *Manager, substr string, timeout time.Duration) []string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		logs := m.Logs(0)
		for _, l := range logs {
			if strings.Contains(l, substr) {
				return logs
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("log %q not seen in %v, logs=%v", substr, timeout, m.Logs(0))
	return nil
}

func TestInvalidKernel(t *testing.T) {
	m := newManager(t)
	err := m.Start(context.Background(), "xray", "/tmp/x.json")
	if err == nil || !strings.Contains(err.Error(), "unsupported kernel") {
		t.Fatalf("err = %v, want unsupported kernel", err)
	}
	if st := m.Status(); st.State != StateError {
		t.Errorf("state = %q, want error", st.State)
	}
}

func TestMissingBinary(t *testing.T) {
	m := New(t.TempDir(), nil)
	if err := m.Start(context.Background(), KernelSingBox, "/tmp/x.json"); err == nil ||
		!strings.Contains(err.Error(), "no binary registered") {
		t.Fatalf("err = %v, want no binary registered", err)
	}
	m.SetBinary(KernelMihomo, "/nonexistent/jbox-missing-bin")
	if err := m.Start(context.Background(), KernelMihomo, "/tmp/x.json"); err == nil ||
		!strings.Contains(err.Error(), "binary") {
		t.Fatalf("err = %v, want binary missing", err)
	}
}

func TestStartStopLifecycle(t *testing.T) {
	mockEnv(t, nil)
	m := newManager(t)
	cfg := "/tmp/mock-config.json"
	if err := m.Start(context.Background(), KernelSingBox, cfg); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st := m.Status()
	if st.State != StateRunning || st.Kernel != KernelSingBox || st.PID <= 0 || st.ConfigPath != cfg {
		t.Fatalf("status = %+v", st)
	}
	if st.StartedAt.IsZero() {
		t.Error("StartedAt zero")
	}
	logs := waitForLogs(t, m, "mock kernel started", 3*time.Second)
	if len(logs) == 0 {
		t.Errorf("logs = %v", logs)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	st = m.Status()
	if st.State != StateStopped || st.PID != 0 {
		t.Fatalf("after stop: %+v", st)
	}
}

func TestSwitchKernel(t *testing.T) {
	mockEnv(t, nil)
	m := newManager(t)
	if err := m.Start(context.Background(), KernelSingBox, "/tmp/a.json"); err != nil {
		t.Fatalf("Start sing-box: %v", err)
	}
	if err := m.SwitchKernel(context.Background(), KernelMihomo, "/tmp/b.json"); err != nil {
		t.Fatalf("SwitchKernel: %v", err)
	}
	st := m.Status()
	if st.Kernel != KernelMihomo || st.State != StateRunning || st.ConfigPath != "/tmp/b.json" {
		t.Fatalf("after switch: %+v", st)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if st := m.Status(); st.State != StateStopped {
		t.Errorf("final state = %q", st.State)
	}
}

func TestUnexpectedExitMarksError(t *testing.T) {
	mockEnv(t, map[string]string{"JB_MOCK_EXIT_AFTER_MS": "300"})
	m := newManager(t)
	if err := m.Start(context.Background(), KernelMihomo, "/tmp/c.json"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st := waitForState(t, m, StateError, 5*time.Second)
	if !strings.Contains(st.LastError, "exited unexpectedly") {
		t.Errorf("LastError = %q", st.LastError)
	}
}

func TestRingBufferAndLogsLimit(t *testing.T) {
	mockEnv(t, map[string]string{"JB_MOCK_LINES": "600"})
	m := newManager(t)
	if err := m.Start(context.Background(), KernelSingBox, "/tmp/d.json"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Wait until the full 600 lines are absorbed (buffer capped at 500).
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		logs := m.Logs(0)
		if len(logs) == 500 && strings.HasSuffix(logs[499], "599") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	logs := m.Logs(0)
	if len(logs) != 500 {
		t.Fatalf("Logs(0) len = %d, want 500", len(logs))
	}
	if logs[0] != "log line 100" || logs[499] != "log line 599" {
		t.Errorf("ring buffer window wrong: first=%q last=%q", logs[0], logs[499])
	}
	if tail := m.Logs(5); len(tail) != 5 || tail[4] != "log line 599" {
		t.Errorf("Logs(5) = %v", tail)
	}
	if tail := m.Logs(1000); len(tail) != 500 {
		t.Errorf("Logs(1000) len = %d, want 500", len(tail))
	}
	_ = m.Stop()
}

func TestStopWhenIdle(t *testing.T) {
	m := newManager(t)
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop on idle: %v", err)
	}
}

func TestStartWithReadyCheck(t *testing.T) {
	mockEnv(t, nil)
	m := newManager(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	m.SetReadyCheck(ln.Addr().String(), 5*time.Second)
	if err := m.Start(context.Background(), KernelSingBox, "/tmp/ready.json"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if st := m.Status(); st.State != StateRunning {
		t.Fatalf("state = %q, want running", st.State)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestReadyCheckFailsOnEarlyExit(t *testing.T) {
	mockEnv(t, map[string]string{"JB_MOCK_EXIT_AFTER_MS": "100"})
	m := newManager(t)
	// Nothing listens on this address: readiness can only fail via early exit.
	m.SetReadyCheck("127.0.0.1:1", 5*time.Second)
	err := m.Start(context.Background(), KernelMihomo, "/tmp/early.json")
	if err == nil {
		t.Fatal("expected error for early exit during ready check")
	}
	if !strings.Contains(err.Error(), "exited") {
		t.Errorf("err = %v, want exit mention", err)
	}
	if st := m.Status(); st.State != StateError {
		t.Errorf("state = %q, want error", st.State)
	}
}

func TestReadyCheckTimeout(t *testing.T) {
	mockEnv(t, nil) // mock runs until SIGTERM; never binds a ready port
	m := newManager(t)
	m.SetReadyCheck("127.0.0.1:1", 300*time.Millisecond)
	err := m.Start(context.Background(), KernelSingBox, "/tmp/timeout.json")
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !strings.Contains(err.Error(), "not ready") {
		t.Errorf("err = %v, want not ready", err)
	}
	if st := waitForState(t, m, StateError, 3*time.Second); st.State != StateError {
		t.Errorf("state = %q, want error", st.State)
	}
}

func TestOnExitFiresOnUnexpectedExit(t *testing.T) {
	mockEnv(t, map[string]string{"JB_MOCK_EXIT_AFTER_MS": "300"})
	m := newManager(t)
	exited := make(chan bool, 1)
	m.SetOnExit(func(err error, unexpected bool) {
		exited <- unexpected
	})
	if err := m.Start(context.Background(), KernelMihomo, "/tmp/onexit.json"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case unexpected := <-exited:
		if !unexpected {
			t.Errorf("unexpected = false, want true")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("onExit not called")
	}
	_ = waitForState(t, m, StateError, 5*time.Second)
}

func TestOnExitNotFiredOnGracefulStop(t *testing.T) {
	mockEnv(t, nil)
	m := newManager(t)
	fired := make(chan struct{}, 1)
	m.SetOnExit(func(err error, unexpected bool) {
		fired <- struct{}{}
	})
	if err := m.Start(context.Background(), KernelSingBox, "/tmp/stop.json"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case <-fired:
		t.Fatal("onExit fired on graceful stop")
	case <-time.After(200 * time.Millisecond):
		// expected: no callback
	}
}

func TestRepeatedStartStopIsolation(t *testing.T) {
	mockEnv(t, nil)
	m := newManager(t)
	for i := 0; i < 5; i++ {
		if err := m.Start(context.Background(), KernelSingBox, "/tmp/cycle.json"); err != nil {
			t.Fatalf("iter %d Start: %v", i, err)
		}
		if st := m.Status(); st.State != StateRunning {
			t.Fatalf("iter %d: state %q", i, st.State)
		}
		if err := m.Stop(); err != nil {
			t.Fatalf("iter %d Stop: %v", i, err)
		}
		if st := m.Status(); st.State != StateStopped || st.PID != 0 {
			t.Fatalf("iter %d after stop: %+v", i, st)
		}
	}
}
