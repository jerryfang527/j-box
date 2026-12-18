package main

import "testing"

func TestRequireLoopbackAddr(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:17779", "localhost:17779", "[::1]:17779", "127.0.0.1:0"} {
		if err := requireLoopbackAddr(addr); err != nil {
			t.Errorf("requireLoopbackAddr(%q) = %v, want nil", addr, err)
		}
	}
	for _, addr := range []string{"0.0.0.0:17779", ":17779", "192.168.1.10:17779", "172.16.17.254:17779", "127.0.0.1", ""} {
		if err := requireLoopbackAddr(addr); err == nil {
			t.Errorf("requireLoopbackAddr(%q) = nil, want error", addr)
		}
	}
}

func TestStartRefusesNonLoopback(t *testing.T) {
	h := newHTTPServer("0.0.0.0:0", nil)
	if err := h.start(); err == nil {
		t.Fatal("start on 0.0.0.0 succeeded, want refusal")
	}
}
