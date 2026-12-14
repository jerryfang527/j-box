//go:build windows

package runtime

import (
	"os"
	"os/exec"
	"syscall"
)

// prepareCommand hides the console window for background proxy kernels on Windows.
func prepareCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

// terminateProcess force-kills on Windows (no SIGTERM support).
func terminateProcess(p *os.Process) error {
	return p.Kill()
}
