//go:build !windows

package main

import "errors"

// serviceName is the Windows service name (kept for symmetry with the Windows
// build; the install/uninstall/service subcommands are unsupported elsewhere).
const serviceName = "JBoxDaemon"

func installService(_ *daemonConfig) error {
	return errors.New("service install is only supported on Windows")
}

func uninstallService() error {
	return errors.New("service uninstall is only supported on Windows")
}

func runService(_ *daemonConfig) error {
	return errors.New("service mode is only supported on Windows")
}
