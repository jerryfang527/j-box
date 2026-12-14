//go:build !windows

package main

import (
	"net"
	"runtime"
)

// newListener binds the desktop API to its loopback address.
func newListener(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}

// openBrowserWindow opens the desktop window with the platform opener:
// `open` on macOS, `xdg-open` on Linux and every other Unix.
func openBrowserWindow(appURL string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	return startExec(name, appURL)
}
