// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	"github.com/jackc/pgx/v5"
)

// OpenOption adjusts how a disposable proof database handle connects. Passing
// none keeps the pgx connection settings of the administrative DSN.
type OpenOption func(*openSettings) error

// openSettings is what the options of one opened database handle ask for.
type openSettings struct {
	receiveBuffer *receiveBuffer
}

// WithClientReceiveBuffer sets the client socket receive buffer (SO_RCVBUF) of
// every TCP connection the handle dials, and logs what the kernel granted once
// for the handle. A latency proof that reads large result sets uses it so a
// small initial receive window cannot stall a read until the server's next
// window probe (#12583).
//
// bytes must be positive. A failed set or read-back fails the dial. On Linux
// under -race a buffer capped by net.core.rmem_max fails the dial too, so the
// proof never runs with a smaller window than it asked for. Connections that
// are not TCP, such as a Unix socket, are left alone.
func WithClientReceiveBuffer(bytes int) OpenOption {
	return func(settings *openSettings) error {
		if bytes <= 0 {
			return fmt.Errorf("client receive buffer must be positive, got %d", bytes)
		}
		settings.receiveBuffer = &receiveBuffer{requested: bytes}
		return nil
	}
}

func resolveOpenOptions(opts []OpenOption) (openSettings, error) {
	var settings openSettings
	for _, opt := range opts {
		if opt == nil {
			return openSettings{}, errors.New("nil proof database open option")
		}
		if err := opt(&settings); err != nil {
			return openSettings{}, err
		}
	}
	return settings, nil
}

// apply installs the settings on the connection config of one handle. config
// must be the handle's own copy.
func (s openSettings) apply(config *pgx.ConnConfig) {
	if s.receiveBuffer == nil {
		return
	}
	dial := config.DialFunc
	if dial == nil {
		// The dialer pgx builds itself, with Go's default TCP keepalive.
		dial = (&net.Dialer{}).DialContext
	}
	buffer := s.receiveBuffer
	config.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		if err := buffer.configure(conn); err != nil {
			_ = conn.Close()
			return nil, err
		}
		return conn, nil
	}
}

// openLogger is the part of testing.TB the handle's log line needs.
type openLogger interface {
	Helper()
	Logf(format string, args ...any)
}

// log writes what the settings did. The opener calls it on the test goroutine
// after its first ping, because pgx also dials from database/sql goroutines
// that may outlive the test.
func (s openSettings) log(t openLogger) {
	t.Helper()
	if s.receiveBuffer != nil {
		t.Logf("%s", s.receiveBuffer.describe())
	}
}

// receiveBufferReading is one SO_RCVBUF request and what the kernel reports.
// rmemMax is 0 when net.core.rmem_max cannot be read.
type receiveBufferReading struct {
	requested int
	reported  int
	rmemMax   int
}

// receiveBuffer applies one requested size to a handle's connections and keeps
// the first reading for the log.
type receiveBuffer struct {
	requested int

	mu    sync.Mutex
	first *receiveBufferReading
}

const maxNetConnDepth = 16

// tcpConn returns the TCP connection behind conn, following the NetConn method
// that wrappers such as *tls.Conn expose. Unwrapping stops on a nil, self, or
// overly deep wrapper chain so a malformed wrapper cannot loop forever.
func tcpConn(conn net.Conn) (*net.TCPConn, bool) {
	for range maxNetConnDepth {
		switch c := conn.(type) {
		case *net.TCPConn:
			return c, true
		case interface{ NetConn() net.Conn }:
			next := c.NetConn()
			if next == nil || next == conn {
				return nil, false
			}
			conn = next
		default:
			return nil, false
		}
	}
	return nil, false
}

func (b *receiveBuffer) configure(conn net.Conn) error {
	tcp, ok := tcpConn(conn)
	if !ok {
		return nil
	}
	if err := tcp.SetReadBuffer(b.requested); err != nil {
		return fmt.Errorf("set client receive buffer to %d bytes: %w", b.requested, err)
	}
	reported, err := readReceiveBuffer(tcp)
	if err != nil {
		return fmt.Errorf("read back client SO_RCVBUF: %w", err)
	}
	reading := receiveBufferReading{requested: b.requested, reported: reported, rmemMax: readRmemMax()}
	b.mu.Lock()
	if b.first == nil {
		b.first = &reading
	}
	b.mu.Unlock()
	if raceDetectorEnabled && receiveBufferReadable {
		return receiveBufferShortfall(reading)
	}
	return nil
}

func (b *receiveBuffer) describe() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.first == nil {
		return fmt.Sprintf("client SO_RCVBUF: requested=%d not applied: no TCP connection was dialed", b.requested)
	}
	if !receiveBufferReadable {
		return fmt.Sprintf("client SO_RCVBUF: requested=%d set; reported and rmem_max are not read on this platform", b.requested)
	}
	return fmt.Sprintf("client SO_RCVBUF: requested=%d reported=%d rmem_max=%d",
		b.first.requested, b.first.reported, b.first.rmemMax)
}

// receiveBufferShortfall reports a Linux socket that did not get its requested
// receive buffer. Linux stores twice min(requested, net.core.rmem_max) and
// getsockopt returns that stored value, so a granted request reads back as at
// least 2*requested. A cap just below the request still reads back above
// requested, which is why the comparison is against the doubled value.
func receiveBufferShortfall(r receiveBufferReading) error {
	if r.reported/2 >= r.requested && (r.rmemMax <= 0 || r.rmemMax >= r.requested) {
		return nil
	}
	recommended := max(4<<20, r.requested)
	return fmt.Errorf("client receive buffer capped: requested=%d reported=%d rmem_max=%d; "+
		"raise the kernel limit with: sudo sysctl -w net.core.rmem_max=%d", r.requested, r.reported, r.rmemMax, recommended)
}
