package main

import (
	"context"
	"net"
	"net/http"
	"time"
)

// httpServer wraps the net/http server used by the desktop client so the
// platform-specific launch code stays out of the main flow.
type httpServer struct {
	srv *http.Server
}

func newHTTPServer(addr string, handler http.Handler) *httpServer {
	return &httpServer{
		srv: &http.Server{
			Addr:              addr,
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		},
	}
}

func (h *httpServer) start() error {
	ln, err := net.Listen("tcp", h.srv.Addr)
	if err != nil {
		return err
	}
	go func() { _ = h.srv.Serve(ln) }()
	return nil
}

func (h *httpServer) shutdown(ctx context.Context) error {
	return h.srv.Shutdown(ctx)
}
