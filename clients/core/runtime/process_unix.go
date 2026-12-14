//go:build !windows

package runtime

import (
	"os"
	"os/exec"
	"syscall"
)

// prepareCommand is a no-op on Unix platforms.
func prepareCommand(_ *exec.Cmd) {}

// terminateProcess sends SIGTERM (graceful) on Unix platforms.
func terminateProcess(p *os.Process) error {
	return p.Signal(syscall.SIGTERM)
}
