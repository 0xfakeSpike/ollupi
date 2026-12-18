package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The automatic port allocator can run out of ephemeral ports on macOS
// even when dialing different listeners. Explicitly binding a reusable
// local port lets distinct destinations share it without changing sysctls.
func benchDialer(source, ports string) (func(context.Context, string, string) (net.Conn, error), error) {
	d := net.Dialer{Timeout: 10 * time.Second}
	if source != "" {
		ip := net.ParseIP(source)
		if ip == nil {
			return nil, fmt.Errorf("invalid source address %q", source)
		}
		d.LocalAddr = &net.TCPAddr{IP: ip}
	}
	if ports == "" {
		return d.DialContext, nil
	}
	lo, hi, _ := strings.Cut(ports, "-")
	first, err1 := strconv.Atoi(lo)
	last, err2 := strconv.Atoi(hi)
	if err1 != nil || err2 != nil || first < 1024 || last > 65535 || first > last {
		return nil, fmt.Errorf("invalid source ports %q: expected low-high within 1024-65535", ports)
	}
	ip := net.IPv4(127, 0, 0, 1)
	if source != "" {
		ip = net.ParseIP(source)
	}
	if !ip.IsLoopback() {
		return nil, fmt.Errorf("explicit port reuse requires a loopback source")
	}
	d.Control = func(_, _ string, c syscall.RawConn) error {
		var inner error
		if err := c.Control(func(fd uintptr) {
			inner = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
		}); err != nil {
			return err
		}
		return inner
	}
	var counters sync.Map // destination -> next source port in this pool
	size := uint64(last - first + 1)
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		counter, _ := counters.LoadOrStore(addr, new(atomic.Uint64))
		dial := d
		// Skip occupied ports, but leave sustained exhaustion to the
		// regular client retry policy rather than spinning in connect.
		for attempt := uint64(0); ; attempt++ {
			port := first + int((counter.(*atomic.Uint64).Add(1)-1)%size)
			dial.LocalAddr = &net.TCPAddr{IP: ip, Port: port}
			conn, err := dial.DialContext(ctx, network, addr)
			if attempt+1 >= min(size, 8) || !errors.Is(err, syscall.EADDRINUSE) {
				return conn, err
			}
		}
	}, nil
}
