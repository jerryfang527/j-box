// Package runtime manages Sing-Box / Mihomo kernel child processes.
package runtime

import (
	"bufio"
	"context"
	"fmt"
	"io"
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
	stopGrace       = 5 * time.Second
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
	logs        []string
	maxLogLines int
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
	m.state = StateStarting
	m.kernel = kernel
	m.configPath = configPath
	m.lastError = ""
	m.stopping = false
	m.waitDone = make(chan struct{})
	m.mu.Unlock()

	if err := cmd.Start(); err != nil {
		return m.startFailed(fmt.Errorf("runtime: start %s: %w", kernel, err), kernel, configPath)
	}
	// Platform hook: on Windows this puts the kernel into a kill-on-close
	// Job Object so it can never outlive the client.
	afterStart(cmd)

	m.mu.Lock()
	m.cmd = cmd
	m.state = StateRunning
	m.startedAt = time.Now()
	waitDone := m.waitDone
	m.mu.Unlock()

	// Drain stdout/stderr into the ring buffer; scanners finish at EOF
	// (process exit) before Wait reaps the process.
	var pipeWG sync.WaitGroup
	pipeWG.Add(2)
	go m.drain(&pipeWG, stdout)
	go m.drain(&pipeWG, stderr)

	go func() {
		pipeWG.Wait()
		err := cmd.Wait()
		close(waitDone)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.stopping {
			m.state = StateStopped
		} else {
			m.state = StateError
			tail := ""
			if n := len(m.logs); n > 0 {
				tail = strings.TrimSpace(m.logs[n-1])
			}
			if err != nil && tail != "" {
				m.lastError = fmt.Sprintf("process exited unexpectedly: %v (%s)", err, tail)
			} else if err != nil {
				m.lastError = fmt.Sprintf("process exited unexpectedly: %v", err)
			} else {
				m.lastError = "process exited unexpectedly"
			}
		}
		m.cmd = nil
	}()

	// Start does not bind the long-running kernel lifetime to the caller's
	// request context (e.g. an HTTP POST /api/connect context that cancels as
	// soon as the handler responds). Callers stop the kernel explicitly via Stop().
	return nil
}

// SwitchKernel stops the current kernel and starts another one.
func (m *Manager) SwitchKernel(ctx context.Context, kernel, configPath string) error {
	return m.Start(ctx, kernel, configPath)
}

// Stop gracefully terminates the running kernel and waits for its exit.
// It is a no-op when nothing is running.
func (m *Manager) Stop() error {
	m.mu.Lock()
	if m.cmd == nil || m.state != StateRunning {
		m.mu.Unlock()
		return nil
	}
	m.stopping = true
	proc := m.cmd.Process
	waitDone := m.waitDone
	m.mu.Unlock()

	if proc != nil {
		_ = terminateProcess(proc)
	}
	if waitDone != nil {
		select {
		case <-waitDone:
		case <-time.After(stopGrace):
			// Force kill; the waiter goroutine still reaps.
			if proc != nil {
				_ = proc.Kill()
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
