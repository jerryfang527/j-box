//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"

	"jbox/clients/daemon/controller"
)

// runTray has no notification-area equivalent on Unix: block until the
// process is asked to stop, then run the shutdown hook.
func runTray(_ string, _ *controller.Controller, onQuit func()) {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	if onQuit != nil {
		onQuit()
	}
}

// requestTrayExit is a no-op: the blocking signal wait above is the loop.
func requestTrayExit() {}
