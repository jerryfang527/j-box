//go:build !windows

package main

import (
	"errors"
	"runtime"
)

func relaunchElevated() error {
	return errors.New("当前平台不支持 UAC 提权重启")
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
