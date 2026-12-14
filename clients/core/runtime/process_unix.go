//go:build !windows

package runtime

import (
	"os"
	"syscall"
)

// terminateProcess sends SIGTERM (graceful) on Unix platforms.
func terminateProcess(p *os.Process) error {
	return p.Signal(syscall.SIGTERM)
}
