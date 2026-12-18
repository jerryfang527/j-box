// Command jbox-daemon runs the J-Box client core as a headless background
// service. It exposes the local IPC API and restores the system proxy
// settings on shutdown.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"jbox/clients/core/runtime"
	"jbox/clients/core/store"
	"jbox/clients/daemon/controller"
	"jbox/clients/daemon/ipc"
	"jbox/clients/daemon/platform"
)

// daemonConfig carries the parsed command-line configuration.
type daemonConfig struct {
	dataDir  string
	listen   string
	token    string
	singBox  string
	mihomo   string
	wifiPoll time.Duration
}

func main() {
	cfg := parseConfig()

	logger := log.New(os.Stdout, "jbox-daemon ", log.LstdFlags)

	// Subcommands (Windows service management). install/uninstall/service are
	// no-ops that return a clear error on non-Windows platforms.
	if flag.NArg() > 0 {
		switch flag.Arg(0) {
		case "install":
			if err := installService(cfg); err != nil {
				logger.Fatalf("install service: %v", err)
			}
			return
		case "uninstall":
			if err := uninstallService(); err != nil {
				logger.Fatalf("uninstall service: %v", err)
			}
			return
		case "service":
			if err := runService(cfg); err != nil {
				logger.Fatalf("run as service: %v", err)
			}
			return
		default:
			logger.Fatalf("unknown subcommand %q (want install, uninstall or service)", flag.Arg(0))
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Interactive mode: shut down on SIGINT/SIGTERM.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		logger.Printf("received %s, shutting down", sig)
		cancel()
	}()

	if err := runDaemon(ctx, cfg, logger); err != nil {
		logger.Fatalf("daemon: %v", err)
	}
}

// parseConfig parses the command-line flags.
func parseConfig() *daemonConfig {
	var (
		dataDir  = flag.String("data-dir", defaultDataDir(), "directory for profiles, prefs and generated configs")
		listen   = flag.String("listen", ipc.DefaultListenAddr, "local IPC listen address")
		token    = flag.String("token", "", "bearer token required by the IPC API (generated when empty)")
		singBox  = flag.String("sing-box", "", "path to the sing-box binary")
		mihomo   = flag.String("mihomo", "", "path to the mihomo binary")
		pauseChk = flag.Duration("wifi-poll", 0, "interval for the Wi-Fi pause check (0 disables it)")
	)
	flag.Parse()
	return &daemonConfig{
		dataDir:  *dataDir,
		listen:   *listen,
		token:    *token,
		singBox:  *singBox,
		mihomo:   *mihomo,
		wifiPoll: *pauseChk,
	}
}

// runDaemon is the shared core: it opens the store, cleans up any stale
// system proxy, serves the IPC API and runs the background watchers until ctx
// is cancelled, then restores the system proxy and shuts down. It is used by
// both interactive mode and the Windows service handler.
func runDaemon(ctx context.Context, cfg *daemonConfig, logger *log.Logger) error {
	apiToken := cfg.token
	if apiToken == "" {
		apiToken = generateToken()
		logger.Printf("no --token given, generated ephemeral token: %s", apiToken)
	}

	if err := os.MkdirAll(cfg.dataDir, 0o755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	st, err := store.Open(cfg.dataDir)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}

	binaries := map[string]string{}
	if cfg.singBox != "" {
		binaries[store.KernelSingBox] = cfg.singBox
	}
	if cfg.mihomo != "" {
		binaries[store.KernelMihomo] = cfg.mihomo
	}
	// Persist the binary paths so later runs reuse them.
	prefs := st.GetPrefs()
	if cfg.singBox != "" {
		prefs.SingBoxPath = cfg.singBox
	}
	if cfg.mihomo != "" {
		prefs.MihomoPath = cfg.mihomo
	}
	if err := st.SavePrefs(prefs); err != nil {
		return fmt.Errorf("save prefs: %w", err)
	}

	rt := runtime.New(cfg.dataDir, binaries)
	hooks := platform.DefaultHooks()
	ctrl := controller.New(cfg.dataDir, st, rt, hooks)

	// Self-heal: clear a leftover loopback proxy from a previous crash or
	// power loss. No kernel is running yet at this point.
	ctrl.CleanupStaleSystemProxy()

	srv, err := ipc.New(ctrl, apiToken)
	if err != nil {
		return fmt.Errorf("create ipc server: %w", err)
	}
	if err := srv.Start(cfg.listen); err != nil {
		return fmt.Errorf("start ipc server: %w", err)
	}
	logger.Printf("ipc listening on %s (data dir %s)", srv.Addr(), cfg.dataDir)

	// Optional Wi-Fi pause watcher.
	if cfg.wifiPoll > 0 {
		go func() {
			ticker := time.NewTicker(cfg.wifiPoll)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if err := ctrl.EvaluateWiFiPause(ctx); err != nil {
						logger.Printf("wifi pause check: %v", err)
					}
				}
			}
		}()
	}

	// Network-change watcher (local DNS / SSID fingerprint).
	ctrl.StartNetworkWatcher(ctx)

	// Subscription auto-refresh patrol (prefs.AutoRefreshHours).
	ctrl.StartAutoRefresh(ctx)

	<-ctx.Done()
	logger.Printf("shutting down")

	// Restore the system proxy before exiting so the machine is never left
	// pointing at a dead proxy.
	if err := ctrl.Disconnect(); err != nil {
		logger.Printf("disconnect on shutdown: %v", err)
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Printf("ipc shutdown: %v", err)
	}
	return nil
}

// defaultDataDir returns the per-user config directory for the daemon. It
// matches jbox-desktop's default (os.UserConfigDir()/JBoxClient) so the daemon
// and desktop binary share one data directory; only when UserConfigDir fails
// do we fall back to ~/.jbox.
func defaultDataDir() string {
	if base, err := os.UserConfigDir(); err == nil && base != "" {
		return filepath.Join(base, "JBoxClient")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "jbox-daemon")
	}
	return filepath.Join(home, ".jbox")
}

// generateToken returns a random hex token.
func generateToken() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("jbox-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}
