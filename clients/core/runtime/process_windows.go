//go:build windows

package runtime

import "os"

// terminateProcess force-kills on Windows (no SIGTERM support).
func terminateProcess(p *os.Process) error {
	return p.Kill()
}
