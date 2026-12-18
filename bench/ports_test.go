package main

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"
)

func TestPortReuseAcrossListeners(t *testing.T) {
	listen := func() net.Listener {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return ln
	}
	a, b := listen(), listen()
	defer a.Close()
	defer b.Close()
	src := listen()
	port := src.Addr().(*net.TCPAddr).Port
	value := strconv.Itoa(port)
	dial, err := benchDialer("", value+"-"+value)
	src.Close()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, ln := range []net.Listener{a, b} {
		conn, err := dial(ctx, "tcp4", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if addr := conn.LocalAddr().(*net.TCPAddr); addr.Port != port || !addr.IP.IsLoopback() {
			t.Fatal(addr)
		}
	}
}

func TestInvalidSourcePorts(t *testing.T) {
	for _, s := range []string{"0-9", "1-5000", "2000-1000", "1024-65536", "2000", "x-y"} {
		if _, err := benchDialer("", s); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
	if _, err := benchDialer("192.0.2.1", "2000-3000"); err == nil {
		t.Error("accepted non-loopback reuse")
	}
}
