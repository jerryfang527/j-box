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

// terminateGracefully asks a kernel child to shut down cleanly so it can
// release TUN devices and routes. On Unix this is SIGTERM.
func terminateGracefully(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return cmd.Process.Signal(syscall.SIGTERM)
}

// afterStart is a no-op on Unix platforms; process-group cleanup is handled
// by the kernel when the parent exits on systems that support it.
func afterStart(_ *exec.Cmd) {}
