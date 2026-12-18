// Package runtime manages Sing-Box / Mihomo kernel child processes.
package runtime

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Kernel lifecycle states.
const (
	StateStopped  = "stopped"
	StateStarting = "starting"
	StateRunning  = "running"
	StateError    = "error"
)

const (
	KernelSingBox = "sing-box"
	KernelMihomo  = "mihomo"

	defaultLogLines = 500

	// stopWaitGrace is how long Stop waits for the kernel to exit gracefully
	// (so sing-box/mihomo can release TUN devices and routes) before forcing
	// a kill.
	stopWaitGrace = 3 * time.Second

	// readyObserveWindow is the brief observation period used when no ready
	// address is configured, to detect a kernel that crashes immediately.
	readyObserveWindow = 150 * time.Millisecond

	// defaultReadyTimeout bounds how long Start waits for the ready address.
	defaultReadyTimeout = 10 * time.Second

	// readyDialInterval / readyDialTimeout drive the TCP readiness probe.
	readyDialInterval = 100 * time.Millisecond
	readyDialTimeout  = 200 * time.Millisecond
)

// Status is a point-in-time snapshot of the managed kernel.
type Status struct {
	State      string    `json:"state"`
	Kernel     string    `json:"kernel"`
	PID        int       `json:"pid"`
	ConfigPath string    `json:"configPath"`
	StartedAt  time.Time `json:"startedAt"`
	LastError  string    `json:"lastError,omitempty"`
}

// Manager supervises exactly one running kernel at a time and supports
// switching between Sing-Box and Mihomo.
type Manager struct {
	workDir  string
	binaries map[string]string

	mu          sync.Mutex
	state       string
	kernel      string
	configPath  string
	startedAt   time.Time
	lastError   string
	cmd         *exec.Cmd
	waitDone    chan struct{}
	stopping    bool
	generation  uint64
	logs        []string
	maxLogLines int

	// Ready-check configuration (see SetReadyCheck). Zero readyAddr keeps the
	// legacy "observe briefly for an immediate crash" behaviour.
	readyAddr    string
	readyTimeout time.Duration

	// onExit, when set, is invoked asynchronously on an unexpected child exit.
	onExit func(err error, unexpected bool)
}

// New creates a Manager rooted at workDir with the given kernel binary
// paths (e.g. {"sing-box": "/usr/local/bin/sing-box"}).
func New(workDir string, binaries map[string]string) *Manager {
	if binaries == nil {
		binaries = map[string]string{}
	}
	return &Manager{
		workDir:     workDir,
		binaries:    binaries,
		state:       StateStopped,
		maxLogLines: defaultLogLines,
	}
}

// SetBinary registers or updates the binary path for a kernel.
func (m *Manager) SetBinary(kernel, path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.binaries[kernel] = path
}

// SetReadyCheck configures startup readiness probing. When addr is non-empty
// (e.g. "127.0.0.1:7890" or a Clash API address), Start blocks until a TCP
// connection to addr succeeds, or returns an error if the kernel exits early
// or the timeout elapses. timeout <= 0 uses the 10s default. When addr is
// empty Start observes the child briefly to detect an immediate crash.
func (m *Manager) SetReadyCheck(addr string, timeout time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.readyAddr = addr
	m.readyTimeout = timeout
}

// SetOnExit registers a callback invoked (asynchronously, outside the lock)
// whenever the kernel exits unexpectedly rather than via Stop. err is the
// child's wait error (nil on a clean exit), unexpected is always true here.
func (m *Manager) SetOnExit(fn func(err error, unexpected bool)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onExit = fn
}

// Start launches the requested kernel with its config. Any currently
// running kernel is stopped first.
func (m *Manager) Start(ctx context.Context, kernel, configPath string) error {
	if kernel != KernelSingBox && kernel != KernelMihomo {
		return m.startFailed(
			fmt.Errorf("runtime: unsupported kernel %q (want %q or %q)", kernel, KernelSingBox, KernelMihomo),
			kernel, "")
	}
	m.mu.Lock()
	binPath, ok := m.binaries[kernel]
	m.mu.Unlock()
	if !ok || binPath == "" {
		return m.startFailed(fmt.Errorf("runtime: no binary registered for kernel %q", kernel), kernel, "")
	}
	if _, err := statBinary(binPath); err != nil {
		return m.startFailed(fmt.Errorf("runtime: binary for %q: %w", kernel, err), kernel, "")
	}

	// Stop any running instance first.
	if err := m.Stop(); err != nil {
		return fmt.Errorf("runtime: stop previous kernel: %w", err)
	}

	var args []string
	switch kernel {
	case KernelSingBox:
		args = []string{"run", "-c", configPath, "-D", m.workDir}
	case KernelMihomo:
		args = []string{"-f", configPath, "-d", m.workDir}
	}

	cmd := exec.Command(binPath, args...)
	prepareCommand(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return m.startFailed(fmt.Errorf("runtime: stdout pipe: %w", err), kernel, configPath)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return m.startFailed(fmt.Errorf("runtime: stderr pipe: %w", err), kernel, configPath)
	}

	m.mu.Lock()
	m.generation++
	gen := m.generation
	m.state = StateStarting
	m.kernel = kernel
	m.configPath = configPath
	m.lastError = ""
	m.stopping = false
	m.waitDone = make(chan struct{})
	readyAddr := m.readyAddr
	readyTimeout := m.readyTimeout
	m.mu.Unlock()

	if err := cmd.Start(); err != nil {
		return m.startFailed(fmt.Errorf("runtime: start %s: %w", kernel, err), kernel, configPath)
	}
	// Platform hook: on Windows this puts the kernel into a kill-on-close
	// Job Object so it can never outlive the client.
	afterStart(cmd)

	m.mu.Lock()
	m.cmd = cmd
	waitDone := m.waitDone
	m.mu.Unlock()

	// Drain stdout/stderr into the ring buffer; scanners finish at EOF
	// (process exit) before Wait reaps the process.
	var pipeWG sync.WaitGroup
	pipeWG.Add(2)
	go m.drain(&pipeWG, stdout)
	go m.drain(&pipeWG, stderr)

	// Waiter goroutine: reaps the child and finalizes state. generation guards
	// against a stale kernel's exit clobbering a newer kernel's state.
	go func(gen uint64) {
		pipeWG.Wait()
		err := cmd.Wait()

		m.mu.Lock()
		if m.generation != gen {
			m.mu.Unlock()
			return
		}
		unexpected := !m.stopping
		if m.stopping {
			m.state = StateStopped
		} else {
			m.state = StateError
			tail := ""
			if n := len(m.logs); n > 0 {
				tail = strings.TrimSpace(m.logs[n-1])
			}
			switch {
			case err != nil && tail != "":
				m.lastError = fmt.Sprintf("process exited unexpectedly: %v (%s)", err, tail)
			case err != nil:
				m.lastError = fmt.Sprintf("process exited unexpectedly: %v", err)
			default:
				m.lastError = "process exited unexpectedly"
			}
		}
		m.cmd = nil
		cb := m.onExit
		m.mu.Unlock()

		if unexpected && cb != nil {
			go cb(err, true)
		}
		close(waitDone)
	}(gen)

	// Wait for the kernel to become ready before reporting success. On failure
	// the child is terminated and the error carries the tail of its logs.
	if err := m.waitReady(waitDone, cmd, readyAddr, readyTimeout); err != nil {
		_ = terminateProcess(cmd.Process)
		m.mu.Lock()
		if m.state == StateStarting {
			m.state = StateError
			m.lastError = err.Error()
		}
		m.mu.Unlock()
		return err
	}

	m.mu.Lock()
	m.state = StateRunning
	m.startedAt = time.Now()
	m.mu.Unlock()

	// Start does not bind the long-running kernel lifetime to the caller's
	// request context (e.g. an HTTP POST /api/connect context that cancels as
	// soon as the handler responds). Callers stop the kernel explicitly via Stop().
	return nil
}

// SwitchKernel stops the current kernel and starts another one.
func (m *Manager) SwitchKernel(ctx context.Context, kernel, configPath string) error {
	return m.Start(ctx, kernel, configPath)
}

// waitReady blocks until the kernel is ready (TCP connect to readyAddr), the
// child exits (waitDone closed), or the timeout elapses. With no readyAddr it
// briefly observes the child to catch an immediate crash.
func (m *Manager) waitReady(waitDone chan struct{}, cmd *exec.Cmd, readyAddr string, timeout time.Duration) error {
	if readyAddr == "" {
		select {
		case <-waitDone:
			return m.exitError()
		case <-time.After(readyObserveWindow):
			return nil
		}
	}

	if timeout <= 0 {
		timeout = defaultReadyTimeout
	}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(readyDialInterval)
	defer ticker.Stop()
	for {
		select {
		case <-waitDone:
			return m.exitError()
		case <-ticker.C:
			if conn, err := net.DialTimeout("tcp", readyAddr, readyDialTimeout); err == nil {
				_ = conn.Close()
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("runtime: kernel not ready on %s within %s", readyAddr, timeout)
			}
		}
	}
}

// exitError builds a readiness failure error from the last known error and the
// tail of the captured logs. Callers should ensure the waiter has already
// finalized state (waitDone is closed after state is written).
func (m *Manager) exitError() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tail := ""
	if n := len(m.logs); n > 0 {
		start := 0
		if n > 5 {
			start = n - 5
		}
		tail = strings.Join(m.logs[start:], "\n")
	}
	if m.lastError != "" {
		return fmt.Errorf("%s\nlast logs:\n%s", m.lastError, tail)
	}
	return fmt.Errorf("runtime: kernel exited before becoming ready\nlast logs:\n%s", tail)
}

// Stop gracefully terminates the running kernel and waits for its exit.
// It is a no-op when nothing is running.
func (m *Manager) Stop() error {
	m.mu.Lock()
	if m.cmd == nil {
		m.mu.Unlock()
		return nil
	}
	m.stopping = true
	cmd := m.cmd
	waitDone := m.waitDone
	m.mu.Unlock()

	// Ask the kernel to shut down cleanly so sing-box/mihomo can release TUN
	// devices and routes, then wait up to stopWaitGrace before force-killing.
	if cmd != nil && cmd.Process != nil {
		_ = terminateGracefully(cmd)
	}
	if waitDone != nil {
		select {
		case <-waitDone:
		case <-time.After(stopWaitGrace):
			// Force kill; the waiter goroutine still reaps.
			if cmd != nil && cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			<-waitDone
		}
	}

	m.mu.Lock()
	m.state = StateStopped
	m.cmd = nil
	m.mu.Unlock()
	return nil
}

// Status returns a snapshot of the current kernel state.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{
		State:      m.state,
		Kernel:     m.kernel,
		ConfigPath: m.configPath,
		StartedAt:  m.startedAt,
		LastError:  m.lastError,
	}
	if m.cmd != nil && m.cmd.Process != nil {
		st.PID = m.cmd.Process.Pid
	}
	return st
}

// Logs returns the most recent limit log lines (oldest first).
// limit <= 0 returns the whole buffer.
func (m *Manager) Logs(limit int) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(m.logs)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]string, n)
	copy(out, m.logs[len(m.logs)-n:])
	return out
}

// --- internals ---

func (m *Manager) drain(wg *sync.WaitGroup, r io.Reader) {
	defer wg.Done()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		m.addLog(sc.Text())
	}
}

func (m *Manager) addLog(line string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs = append(m.logs, line)
	if len(m.logs) > m.maxLogLines {
		excess := len(m.logs) - m.maxLogLines
		copy(m.logs, m.logs[excess:])
		m.logs = m.logs[:m.maxLogLines]
	}
}

func (m *Manager) startFailed(err error, kernel, configPath string) error {
	m.mu.Lock()
	m.state = StateError
	m.kernel = kernel
	m.configPath = configPath
	m.lastError = err.Error()
	m.cmd = nil
	m.mu.Unlock()
	return err
}
