// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// testReceiveBuffer stays under the Linux default net.core.rmem_max (212992),
// so the loopback cases pass on an untuned runner with and without -race. Twice
// its value differs from the default tcp_rmem[1] socket buffer (131072), so a
// socket that was never set is visible.
const testReceiveBuffer = 96 << 10

// loopbackAddr listens on 127.0.0.1 and holds every accepted connection open
// until the test ends.
func loopbackAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on loopback: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var accepted []net.Conn
		for {
			conn, err := listener.Accept()
			if err != nil {
				break
			}
			accepted = append(accepted, conn)
		}
		for _, conn := range accepted {
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return listener.Addr().String()
}

// recordingLogger captures what an opener would write with t.Logf.
type recordingLogger struct{ lines []string }

func (r *recordingLogger) Helper() {}

func (r *recordingLogger) Logf(format string, args ...any) {
	r.lines = append(r.lines, strings.TrimSpace(fmt.Sprintf(format, args...)))
}

func applyOptions(t *testing.T, config *pgx.ConnConfig, opts ...OpenOption) openSettings {
	t.Helper()
	settings, err := resolveOpenOptions(opts)
	if err != nil {
		t.Fatalf("resolveOpenOptions: %v", err)
	}
	settings.apply(config)
	return settings
}

func TestWithClientReceiveBufferRejectsNonPositiveAndNilOptions(t *testing.T) {
	t.Parallel()
	for name, option := range map[string]OpenOption{
		"zero":     WithClientReceiveBuffer(0),
		"negative": WithClientReceiveBuffer(-1),
		"nil":      nil,
	} {
		if _, err := resolveOpenOptions([]OpenOption{option}); err == nil {
			t.Errorf("%s option: resolveOpenOptions() = nil error, want a rejection", name)
		}
	}
}

// fatalRecorder records the Fatalf an opener raises, ending the goroutine the
// way testing.T does.
type fatalRecorder struct {
	testing.TB
	message string
}

func (f *fatalRecorder) Fatalf(format string, args ...any) {
	f.message = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// TestOpenersRejectBadOptionBeforeConnecting pins that a bad option fails
// before any connection or DDL: the DSN names a port nothing listens on, so a
// connect attempt would report a ping error instead.
func TestOpenersRejectBadOptionBeforeConnecting(t *testing.T) {
	t.Parallel()
	const dsn = "postgres://u@127.0.0.1:1/postgres?sslmode=disable"
	openers := map[string]func(testing.TB){
		"disposable": func(tb testing.TB) {
			OpenDisposableDatabase(tb, dsn, requiredDisposableOptIn, time.Second, WithClientReceiveBuffer(0))
		},
		"template clone": func(tb testing.TB) {
			OpenBootstrapTemplateClone(tb, dsn, requiredDisposableOptIn, time.Second,
				bootstrapTemplateNamePrefix+"public_00000000", WithClientReceiveBuffer(0))
		},
	}
	for name, open := range openers {
		recorder := &fatalRecorder{TB: t}
		done := make(chan struct{})
		go func() {
			defer close(done)
			open(recorder)
		}()
		<-done
		if !strings.Contains(recorder.message, "client receive buffer must be positive") {
			t.Errorf("%s opener: Fatalf = %q, want the option rejection", name, recorder.message)
		}
	}
}

func TestNoOptionsLeaveTheDialerAlone(t *testing.T) {
	t.Parallel()
	config := &pgx.ConnConfig{}
	settings := applyOptions(t, config)
	if config.DialFunc != nil {
		t.Fatal("DialFunc was set without an option")
	}
	logger := &recordingLogger{}
	settings.log(logger)
	if len(logger.lines) != 0 {
		t.Fatalf("log lines without an option = %q, want none", logger.lines)
	}
}

func TestClientReceiveBufferWrapsTheExistingDialFunc(t *testing.T) {
	t.Parallel()
	addr := loopbackAddr(t)
	var calls []string
	var dialed net.Conn
	config := &pgx.ConnConfig{}
	config.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		calls = append(calls, network+" "+address)
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		dialed = conn
		return conn, err
	}
	applyOptions(t, config, WithClientReceiveBuffer(testReceiveBuffer))
	conn, err := config.DialFunc(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if len(calls) != 1 || calls[0] != "tcp "+addr {
		t.Fatalf("base DialFunc calls = %q, want one for %s", calls, addr)
	}
	if conn != dialed {
		t.Fatal("wrapper returned a different connection than the base DialFunc")
	}
}

func TestClientReceiveBufferPropagatesDialError(t *testing.T) {
	t.Parallel()
	refused := errors.New("refused")
	config := &pgx.ConnConfig{}
	config.DialFunc = func(context.Context, string, string) (net.Conn, error) { return nil, refused }
	applyOptions(t, config, WithClientReceiveBuffer(testReceiveBuffer))
	conn, err := config.DialFunc(context.Background(), "tcp", "127.0.0.1:1")
	if conn != nil || !errors.Is(err, refused) {
		t.Fatalf("dial = (%v, %v), want the base error", conn, err)
	}
}

// TestClientReceiveBufferFailsClosedWhenSetReadBufferFails hands the wrapper a
// real TCP connection that is already closed, so SetReadBuffer returns an error.
func TestClientReceiveBufferFailsClosedWhenSetReadBufferFails(t *testing.T) {
	t.Parallel()
	addr := loopbackAddr(t)
	config := &pgx.ConnConfig{}
	config.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return conn, conn.Close()
	}
	applyOptions(t, config, WithClientReceiveBuffer(testReceiveBuffer))
	conn, err := config.DialFunc(context.Background(), "tcp", addr)
	if conn != nil || !errors.Is(err, net.ErrClosed) {
		t.Fatalf("dial = (%v, %v), want a nil conn and net.ErrClosed", conn, err)
	}
}

func TestClientReceiveBufferLeavesNonTCPConnectionsAlone(t *testing.T) {
	t.Parallel()
	client, server := net.Pipe()
	defer func() { _ = client.Close(); _ = server.Close() }()
	config := &pgx.ConnConfig{}
	config.DialFunc = func(context.Context, string, string) (net.Conn, error) { return client, nil }
	settings := applyOptions(t, config, WithClientReceiveBuffer(testReceiveBuffer))
	conn, err := config.DialFunc(context.Background(), "unix", "/tmp/pg.sock")
	if err != nil || conn != client {
		t.Fatalf("dial = (%v, %v), want the pipe untouched", conn, err)
	}
	logger := &recordingLogger{}
	settings.log(logger)
	want := "client SO_RCVBUF: requested=98304 not applied: no TCP connection was dialed"
	if len(logger.lines) != 1 || logger.lines[0] != want {
		t.Fatalf("log lines = %q, want [%q]", logger.lines, want)
	}
}

func TestReceiveBufferShortfall(t *testing.T) {
	t.Parallel()
	const asked = 2 << 20
	tests := map[string]struct {
		reading receiveBufferReading
		short   bool
	}{
		"granted and doubled":          {receiveBufferReading{reported: 2 * asked, rmemMax: asked}, false},
		"rmem_max above the request":   {receiveBufferReading{reported: 2 * asked, rmemMax: 4 << 20}, false},
		"rmem_max unreadable, granted": {receiveBufferReading{reported: 2 * asked}, false},
		"default runner cap":           {receiveBufferReading{reported: 425984, rmemMax: 212992}, true},
		"capped above the request":     {receiveBufferReading{reported: 3 << 20, rmemMax: 3 << 19}, true},
		"capped, rmem_max unreadable":  {receiveBufferReading{reported: 3 << 20}, true},
		"one byte short of doubled":    {receiveBufferReading{reported: 2*asked - 1}, true},
		"low rmem_max alone":           {receiveBufferReading{reported: 2 * asked, rmemMax: asked - 1}, true},
	}
	for name, tc := range tests {
		tc.reading.requested = asked
		err := receiveBufferShortfall(tc.reading)
		if (err != nil) != tc.short {
			t.Errorf("%s: receiveBufferShortfall(%+v) = %v, want short=%v", name, tc.reading, err, tc.short)
		}
		if err != nil && !strings.Contains(err.Error(), "sudo sysctl -w net.core.rmem_max=4194304") {
			t.Errorf("%s: error %q does not name the fix", name, err)
		}
	}
	large := receiveBufferReading{requested: (4 << 20) + 1, reported: 8 << 20, rmemMax: 4 << 20}
	err := receiveBufferShortfall(large)
	if err == nil || !strings.Contains(err.Error(), "sudo sysctl -w net.core.rmem_max=4194305") {
		t.Fatalf("receiveBufferShortfall(%+v) = %v, want recommendation >= requested", large, err)
	}
}

type selfWrappingConn struct{ net.Conn }

func (c *selfWrappingConn) NetConn() net.Conn { return c }

func TestTCPConnStopsOnCyclicWrapper(t *testing.T) {
	t.Parallel()
	client, server := net.Pipe()
	defer func() { _ = client.Close(); _ = server.Close() }()
	if got, ok := tcpConn(&selfWrappingConn{Conn: client}); ok || got != nil {
		t.Fatalf("tcpConn(self-wrapper) = (%v, %v), want (nil, false)", got, ok)
	}
}
