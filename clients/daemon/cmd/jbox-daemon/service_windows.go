//go:build windows

package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// serviceName is the Windows service name registered by "jbox-daemon install".
const serviceName = "JBoxDaemon"

// installService registers (or replaces) the daemon as a Windows service with
// auto-start. The token is intentionally not persisted in the command line.
func installService(cfg *daemonConfig) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()

	// Replace any existing registration.
	if s, err := m.OpenService(serviceName); err == nil {
		_, _ = s.Control(svc.Stop)
		_ = s.Delete()
		_ = s.Close()
	}

	s, err := m.CreateService(serviceName, exe, mgr.Config{
		DisplayName:  "J-Box Daemon",
		Description:  "J-Box proxy client kernel supervisor",
		StartType:    mgr.StartAutomatic,
		ErrorControl: mgr.ErrorNormal,
	}, serviceArgs(cfg)...)
	if err != nil {
		return err
	}
	_ = s.Close()
	return nil
}

// serviceArgs returns the command-line arguments (after the executable) used
// when the service is started by the SCM.
func serviceArgs(cfg *daemonConfig) []string {
	args := []string{"service", "--data-dir=" + cfg.dataDir}
	if cfg.listen != "" {
		args = append(args, "--listen="+cfg.listen)
	}
	if cfg.singBox != "" {
		args = append(args, "--sing-box="+cfg.singBox)
	}
	if cfg.mihomo != "" {
		args = append(args, "--mihomo="+cfg.mihomo)
	}
	if cfg.wifiPoll > 0 {
		args = append(args, fmt.Sprintf("--wifi-poll=%s", cfg.wifiPoll))
	}
	return args
}

// uninstallService stops and deletes the Windows service registration.
func uninstallService() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		return err
	}
	defer s.Close()
	_, _ = s.Control(svc.Stop)
	return s.Delete()
}

// runService runs the daemon under the Windows Service Control Manager.
func runService(cfg *daemonConfig) error {
	return svc.Run(serviceName, &daemonService{cfg: cfg})
}

// daemonService adapts runDaemon to the svc.Handler contract.
type daemonService struct {
	cfg *daemonConfig
}

func (d *daemonService) Execute(_ []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const cmdsAccepted = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	logger := log.New(os.Stdout, "jbox-daemon ", log.LstdFlags)
	done := make(chan error, 1)
	go func() {
		done <- runDaemon(ctx, d.cfg, logger)
	}()

	changes <- svc.Status{State: svc.Running, Accepts: cmdsAccepted}

	for {
		select {
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				changes <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				changes <- svc.Status{State: svc.StopPending}
				cancel()
				<-done
				return false, 0
			default:
				changes <- c.CurrentStatus
			}
		case <-done:
			return false, 0
		}
	}
}
