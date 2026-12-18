package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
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
	// The API's security model (session token + Host/Origin checks) assumes
	// only this machine can reach the server; refuse to bind anywhere else.
	if err := requireLoopbackAddr(h.srv.Addr); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", h.srv.Addr)
	if err != nil {
		return err
	}
	go func() { _ = h.srv.Serve(ln) }()
	return nil
}

// requireLoopbackAddr rejects listen addresses that are not host:port on a
// loopback address, so the token-bearing UI and the API are never exposed
// to the network.
func requireLoopbackAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("listen address %q must be host:port", addr)
	}
	if !isLoopbackHost(host) {
		return fmt.Errorf("refusing to listen on non-loopback address %q", addr)
	}
	return nil
}

// isLoopbackHost reports whether host is "localhost" or a loopback IP literal.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (h *httpServer) shutdown(ctx context.Context) error {
	return h.srv.Shutdown(ctx)
}
