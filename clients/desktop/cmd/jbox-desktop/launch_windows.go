//go:build windows

package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
)

// newListener binds the desktop API to its loopback address.
func newListener(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}

// edgePath locates the system Edge browser, preferring the stable channel in
// the standard install locations before falling back to PATH lookup.
func edgePath() string {
	for _, root := range []string{
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
	} {
		if st, err := os.Stat(root); err == nil && !st.IsDir() {
			return root
		}
	}
	if local := os.Getenv("LocalAppData"); local != "" {
		p := filepath.Join(local, "Microsoft", "Edge", "Application", "msedge.exe")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("msedge.exe"); err == nil {
		return p
	}
	return ""
}

// openBrowserWindow opens appURL in an Edge --app window (a chrome-less
// standalone window); if Edge is unavailable it falls back to the default
// protocol handler via rundll32.
func openBrowserWindow(appURL string) error {
	if edge := edgePath(); edge != "" {
		if err := startExec(edge, "--app="+appURL); err == nil {
			return nil
		}
	}
	return startExec("rundll32", "url.dll,FileProtocolHandler", appURL)
}
