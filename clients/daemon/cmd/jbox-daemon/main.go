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

func main() {
	var (
		dataDir  = flag.String("data-dir", defaultDataDir(), "directory for profiles, prefs and generated configs")
		listen   = flag.String("listen", ipc.DefaultListenAddr, "local IPC listen address")
		token    = flag.String("token", "", "bearer token required by the IPC API (generated when empty)")
		singBox  = flag.String("sing-box", "", "path to the sing-box binary")
		mihomo   = flag.String("mihomo", "", "path to the mihomo binary")
		pauseChk = flag.Duration("wifi-poll", 0, "interval for the Wi-Fi pause check (0 disables it)")
	)
	flag.Parse()

	logger := log.New(os.Stdout, "jbox-daemon ", log.LstdFlags)

	apiToken := *token
	if apiToken == "" {
		apiToken = generateToken()
		logger.Printf("no --token given, generated ephemeral token: %s", apiToken)
	}

	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		logger.Fatalf("create data dir: %v", err)
	}
	st, err := store.Open(*dataDir)
	if err != nil {
		logger.Fatalf("open store: %v", err)
	}

	binaries := map[string]string{}
	if *singBox != "" {
		binaries[store.KernelSingBox] = *singBox
	}
	if *mihomo != "" {
		binaries[store.KernelMihomo] = *mihomo
	}
	// Persist the binary paths so later runs reuse them.
	prefs := st.GetPrefs()
	if *singBox != "" {
		prefs.SingBoxPath = *singBox
	}
	if *mihomo != "" {
		prefs.MihomoPath = *mihomo
	}
	if err := st.SavePrefs(prefs); err != nil {
		logger.Fatalf("save prefs: %v", err)
	}

	rt := runtime.New(*dataDir, binaries)
	hooks := platform.DefaultHooks()
	ctrl := controller.New(*dataDir, st, rt, hooks)

	srv, err := ipc.New(ctrl, apiToken)
	if err != nil {
		logger.Fatalf("create ipc server: %v", err)
	}
	if err := srv.Start(*listen); err != nil {
		logger.Fatalf("start ipc server: %v", err)
	}
	logger.Printf("ipc listening on %s (data dir %s)", srv.Addr(), *dataDir)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Optional Wi-Fi pause watcher.
	if *pauseChk > 0 {
		go func() {
			ticker := time.NewTicker(*pauseChk)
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

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh
	logger.Printf("received %s, shutting down", sig)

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
}

// defaultDataDir returns the per-user data directory for the daemon.
func defaultDataDir() string {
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
