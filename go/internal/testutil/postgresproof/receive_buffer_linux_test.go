// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"context"
	"fmt"
	"net"
	"strings"
	"syscall"
	"testing"

	"github.com/jackc/pgx/v5"
)

// socketReceiveBuffer reads SO_RCVBUF independently of the code under test.
func socketReceiveBuffer(t *testing.T, conn net.Conn) int {
	t.Helper()
	tcp, ok := conn.(*net.TCPConn)
	if !ok {
		t.Fatalf("conn is %T, want *net.TCPConn", conn)
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		t.Fatalf("SyscallConn: %v", err)
	}
	var value int
	var optErr error
	if err := raw.Control(func(fd uintptr) {
		value, optErr = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF)
	}); err != nil || optErr != nil {
		t.Fatalf("read SO_RCVBUF: control=%v getsockopt=%v", err, optErr)
	}
	return value
}

// netConnWrapper hides the TCP connection behind NetConn, as *tls.Conn does.
type netConnWrapper struct{ net.Conn }

func (w netConnWrapper) NetConn() net.Conn { return w.Conn }

// TestClientReceiveBufferSetsAndReadsBackOnLoopback dials a real loopback
// socket with a nil DialFunc and checks the kernel stored twice the request.
func TestClientReceiveBufferSetsAndReadsBackOnLoopback(t *testing.T) {
	t.Parallel()
	addr := loopbackAddr(t)
	config := &pgx.ConnConfig{}
	settings := applyOptions(t, config, WithClientReceiveBuffer(testReceiveBuffer))
	for range 2 { // a second dial must not add a second log line
		conn, err := config.DialFunc(context.Background(), "tcp", addr)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if got := socketReceiveBuffer(t, conn); got != 2*testReceiveBuffer {
			t.Fatalf("SO_RCVBUF = %d, want %d (Linux doubles the request)", got, 2*testReceiveBuffer)
		}
	}
	logger := &recordingLogger{}
	settings.log(logger)
	want := fmt.Sprintf("client SO_RCVBUF: requested=98304 reported=196608 rmem_max=%d", readRmemMax())
	if len(logger.lines) != 1 || logger.lines[0] != want {
		t.Fatalf("log lines = %q, want [%q]", logger.lines, want)
	}
}

func TestClientReceiveBufferSetsTheUnwrappedTCPConn(t *testing.T) {
	t.Parallel()
	addr := loopbackAddr(t)
	var inner net.Conn
	config := &pgx.ConnConfig{}
	config.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		inner = conn
		return netConnWrapper{conn}, err
	}
	applyOptions(t, config, WithClientReceiveBuffer(testReceiveBuffer))
	conn, err := config.DialFunc(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if got := socketReceiveBuffer(t, inner); got != 2*testReceiveBuffer {
		t.Fatalf("SO_RCVBUF = %d, want %d", got, 2*testReceiveBuffer)
	}
}

// TestClientReceiveBufferCappedRequest asks for one byte more than rmem_max:
// -race refuses the connection, and a build without -race keeps it.
func TestClientReceiveBufferCappedRequest(t *testing.T) {
	t.Parallel()
	limit := readRmemMax()
	if limit <= 0 {
		t.Skip("net.core.rmem_max is not readable in this network namespace")
	}
	addr := loopbackAddr(t)
	config := &pgx.ConnConfig{}
	applyOptions(t, config, WithClientReceiveBuffer(limit+1))
	conn, err := config.DialFunc(context.Background(), "tcp", addr)
	if conn != nil {
		defer func() { _ = conn.Close() }()
	}
	if !raceDetectorEnabled {
		if err != nil {
			t.Fatalf("dial without -race: %v", err)
		}
		return
	}
	wantFix := fmt.Sprintf("sudo sysctl -w net.core.rmem_max=%d", max(4<<20, limit+1))
	if conn != nil || err == nil || !strings.Contains(err.Error(), wantFix) {
		t.Fatalf("dial under -race = (%v, %v), want capped-buffer refusal naming %q", conn, err, wantFix)
	}
}
