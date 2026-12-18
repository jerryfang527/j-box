package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"jbox/internal/auth"
	"jbox/internal/server"
	"jbox/internal/storage"
)

func main() {
	subcmd := "serve"
	if len(os.Args) > 1 {
		subcmd = os.Args[1]
	}

	rootDir := envOr("JBOX_ROOT", "/opt/jbox")
	if _, err := os.Stat(rootDir); err != nil {
		// Fallback to ./runtime or current working directory for local development.
		if cwd, cerr := os.Getwd(); cerr == nil {
			rtDir := filepath.Join(cwd, "runtime")
			if _, rerr := os.Stat(filepath.Join(rtDir, "panel", "dist")); rerr == nil {
				rootDir = rtDir
			} else {
				rootDir = cwd
			}
		}
	}

	dbPath := envOr("ZASHBOARD_DB_PATH", filepath.Join(rootDir, "data", "jbox.sqlite"))
	port := envOr("PORT", "7777")
	host := envOr("HOST", "::")
	platform := envOr("JBOX_PLATFORM", "systemd")

	store, recovered, err := storage.OpenWithRecovery(dbPath)
	if err != nil {
		log.Fatalf("open sqlite %s: %v", dbPath, err)
	}
	if recovered {
		log.Printf("WARNING: sqlite %s was corrupted and has been automatically recovered (corrupt backup preserved)", dbPath)
	}
	defer func() { _ = store.Close() }()

	authMgr, err := auth.NewManager(store)
	if err != nil {
		log.Fatalf("init auth: %v", err)
	}

	switch subcmd {
	case "serve":
	case "password":
		pw, set := authMgr.GetPlainPassword()
		if !set {
			fmt.Println("(未设置，请打开面板设置初始密码)")
		} else {
			fmt.Println(pw)
		}
		return
	case "reset-password":
		newPW := ""
		if len(os.Args) > 2 {
			newPW = os.Args[2]
		}
		if err := authMgr.ResetPassword(newPW); err != nil {
			log.Fatalf("reset password: %v", err)
		}
		if newPW == "" {
			fmt.Println("面板密码已清除，下次打开面板可重新设置")
		} else {
			fmt.Println("面板密码已重置")
		}
		return
	default:
		log.Fatalf("unknown subcommand %q (usage: jbox-panel [serve|password|reset-password])", subcmd)
	}

	panel := server.New(server.Dependencies{
		RootDir:  rootDir,
		Platform: platform,
		Store:    store,
		Auth:     authMgr,
	})
	handler := panel

	addr := net.JoinHostPort(host, port)
	ln, err := net.Listen("tcp", addr)
	if err != nil && host == "::" {
		// Fallback to IPv4 if IPv6 is disabled.
		addr = net.JoinHostPort("0.0.0.0", port)
		ln, err = net.Listen("tcp", addr)
	}
	if err != nil {
		log.Fatalf("listen %s: %v", addr, err)
	}

	logged := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.Printf("%s %s", r.Method, r.URL.Path)
		handler.ServeHTTP(w, r)
	})

	srv := &http.Server{
		Handler:           logged,
		ReadHeaderTimeout: 15 * time.Second,
	}

	log.Printf("jbox panel listening on http://%s (root=%s, db=%s, platform=%s)",
		addr, rootDir, dbPath, platform)

	// Graceful shutdown: SIGINT/SIGTERM cancel all background loops (panel
	// lifecycle ctx) and drain in-flight HTTP requests before exiting.
	shutdownDone := make(chan struct{})
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		received := <-sig
		log.Printf("received %s, shutting down...", received)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := panel.Shutdown(ctx); err != nil {
			log.Printf("panel shutdown: %v", err)
		}
		if err := srv.Shutdown(ctx); err != nil {
			log.Printf("http shutdown: %v", err)
		}
		close(shutdownDone)
	}()

	serveErr := srv.Serve(ln)
	<-shutdownDone
	if serveErr != nil && serveErr != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "server error: %v\n", serveErr)
		os.Exit(1)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
