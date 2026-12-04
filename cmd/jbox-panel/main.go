package main

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"jbox/internal/auth"
	"jbox/internal/server"
	"jbox/internal/storage"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] != "serve" {
		log.Fatalf("unknown subcommand %q (usage: jbox-panel serve)", os.Args[1])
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
	port := envOr("PORT", "3036")
	host := envOr("HOST", "::")
	platform := envOr("JBOX_PLATFORM", "systemd")

	store, err := storage.Open(dbPath)
	if err != nil {
		log.Fatalf("open sqlite %s: %v", dbPath, err)
	}
	defer func() { _ = store.Close() }()

	authMgr, err := auth.NewManager(store)
	if err != nil {
		log.Fatalf("init auth: %v", err)
	}

	handler := server.New(server.Dependencies{
		RootDir:  rootDir,
		Platform: platform,
		Store:    store,
		Auth:     authMgr,
	})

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
	if err := srv.Serve(ln); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
