// Command jbox-desktop runs the J-Box desktop client: a local REST API with
// an embedded frontend, launched in an app-mode browser window, plus a
// background Wi-Fi pause watcher. On SIGINT/SIGTERM the system proxy is
// restored before exit.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	coreruntime "jbox/clients/core/runtime"
	"jbox/clients/core/store"
	"jbox/clients/daemon/controller"
	"jbox/clients/daemon/platform"
	"jbox/clients/desktop"
	"jbox/clients/desktop/webapi"
)

const (
	appVersion   = "0.5.0"
	defaultBind  = "127.0.0.1:17779"
	wifiInterval = 10 * time.Second
)

func main() {
	logger := log.New(os.Stdout, "jbox-desktop ", log.LstdFlags)

	var (
		dataDir = flag.String("data-dir", defaultDataDir(), "directory for profiles, prefs and generated configs")
		listen  = flag.String("listen", defaultBind, "local HTTP listen address (loopback only)")
		noOpen  = flag.Bool("no-browser", false, "do not open the desktop window (headless testing)")
		singBox = flag.String("sing-box", "", "path to the sing-box binary (default: auto-detect bin/sing-box)")
		mihomo  = flag.String("mihomo", "", "path to the mihomo binary (default: auto-detect bin/mihomo)")
	)
	flag.Parse()

	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		logger.Fatalf("create data dir: %v", err)
	}
	st, err := store.Open(*dataDir)
	if err != nil {
		logger.Fatalf("open store: %v", err)
	}

	// Kernel binaries: explicit flags win, then prefs, then auto-detection
	// next to this executable (bin/<kernel>[.exe]).
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	prefs := st.GetPrefs()
	binaries := map[string]string{}
	if *singBox != "" {
		binaries[store.KernelSingBox] = *singBox
	} else if prefs.SingBoxPath != "" {
		binaries[store.KernelSingBox] = prefs.SingBoxPath
	} else if p := findKernelBinary(exeDir, store.KernelSingBox); p != "" {
		binaries[store.KernelSingBox] = p
	}
	if *mihomo != "" {
		binaries[store.KernelMihomo] = *mihomo
	} else if prefs.MihomoPath != "" {
		binaries[store.KernelMihomo] = prefs.MihomoPath
	} else if p := findKernelBinary(exeDir, store.KernelMihomo); p != "" {
		binaries[store.KernelMihomo] = p
	}

	rt := coreruntime.New(*dataDir, binaries)
	hooks := platform.DefaultHooks()
	ctrl := controller.New(*dataDir, st, rt, hooks)
	if exeDir != "" {
		rsDir := filepath.Join(exeDir, "bin", "rulesets")
		if fi, err := os.Stat(rsDir); err == nil && fi.IsDir() {
			ctrl.SetRulesetDir(rsDir)
		}
	}

	srv := webapi.New(ctrl, st, hooks, appVersion, desktop.DistFS())
	srv.SetListenAddr(*listen)

	httpServer := newHTTPServer(*listen, srv.Handler())
	if err := httpServer.start(); err != nil {
		// Another jbox-desktop instance is likely already running in the tray:
		// focus its existing window (or reopen one) before exiting.
		if !*noOpen {
			_ = openBrowserWindow("http://" + *listen)
		}
		logger.Fatalf("start web server on %s: %v", *listen, err)
	}
	logger.Printf("listening on http://%s (data dir %s, version %s)", *listen, *dataDir, appVersion)

	// Startup self-heal: owning the listen port proves no other
	// jbox-desktop instance is running, so a loopback system proxy that is
	// still enabled with no kernel up is residue from a crashed or killed
	// previous run. The controller skips the cleanup whenever a kernel is
	// running or starting, and the platform layer leaves non-loopback
	// proxy settings untouched.
	ctrl.CleanupStaleSystemProxy()

	// Startup auto-connect: when enabled and an active profile is selected,
	// fire a connection off the hot path so the window opens immediately.
	// Failures are logged, never fatal.
	if prefs.ConnectOnStartup {
		if _, ok := st.ActiveProfile(); ok {
			go func() {
				if err := ctrl.Connect(context.Background()); err != nil {
					logger.Printf("auto-connect on startup: %v", err)
				}
			}()
		}
	}

	// Background Wi-Fi pause patrol: every 10 seconds check whether we are
	// on a paused network and connect/disconnect accordingly.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		ticker := time.NewTicker(wifiInterval)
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

	// Shutdown runs exactly once, from whichever exit path fires first (tray
	// menu, SIGINT/SIGTERM, or the tray loop ending). It must always restore
	// the system proxy and stop the kernel.
	var shutdownOnce sync.Once
	done := make(chan struct{})
	shutdown := func() {
		shutdownOnce.Do(func() {
			cancel() // stop the Wi-Fi patrol
			if err := ctrl.Disconnect(); err != nil {
				logger.Printf("disconnect on shutdown: %v", err)
			}
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutdownCancel()
			if err := httpServer.shutdown(shutdownCtx); err != nil {
				logger.Printf("web server shutdown: %v", err)
			}
			close(done)
		})
	}

	// The frontend can ask for a full shutdown via POST /api/quit: the
	// system proxy is restored and the tray icon is removed.
	srv.SetOnQuit(func() {
		shutdown()
		requestTrayExit()
	})

	// Launch the elevated replacement first. Only a successful ShellExecute
	// triggers asynchronous teardown of this unelevated instance.
	srv.OnElevate = func() error {
		if err := relaunchElevated(); err != nil {
			return err
		}
		go func() {
			time.Sleep(300 * time.Millisecond)
			shutdown()
			requestTrayExit()
		}()
		return nil
	}

	// SIGINT/SIGTERM still work in the tray build (Ctrl+C in a console, or a
	// service manager); the handler also wakes the tray loop.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		logger.Printf("received %s, shutting down", sig)
		shutdown()
		requestTrayExit()
	}()

	url := "http://" + *listen

	// Headless mode: no window, no tray, just wait for a shutdown trigger.
	if *noOpen {
		<-done
		return
	}

	// Open the desktop window, then block the main thread on the tray icon.
	// The tray loop owns the message pump, so it must stay on this goroutine.
	if err := openBrowserWindow(url); err != nil {
		logger.Printf("open desktop window: %v (the UI is still reachable at %s)", err, url)
	}
	runTray(url, ctrl, shutdown)

	// The tray loop exited; guarantee the proxy is restored before we return.
	shutdown()
	<-done
}

// defaultDataDir returns the per-user config directory for the desktop
// client (Windows %AppData%\JBoxClient, macOS ~/Library/Application
// Support/JBoxClient, Linux ~/.config/JBoxClient).
func defaultDataDir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		home, herr := os.UserHomeDir()
		if herr != nil || home == "" {
			return filepath.Join(os.TempDir(), "JBoxClient")
		}
		base = home
	}
	return filepath.Join(base, "JBoxClient")
}

// findKernelBinary looks for <exeDir>/bin/<name>[.exe]; returns "" when the
// binary is not present there.
func findKernelBinary(exeDir, name string) string {
	if exeDir == "" {
		return ""
	}
	p := filepath.Join(exeDir, "bin", name)
	if runtime.GOOS == "windows" {
		p += ".exe"
	}
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		return p
	}
	return ""
}

// startExec launches a detached child process, ignoring launch errors (the
// caller falls back to another mechanism).
func startExec(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
