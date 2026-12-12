// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deadclient"
)

// TestOpenPostgresSendsDeadClientBound proves the writer pool every service
// runtime opens asks the server for the dead-client bound in its startup packet
// (#12610). The fake server records the packet and hangs up.
func TestOpenPostgresSendsDeadClientBound(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, value, wantUserTimeout string
	}{
		{name: "default", value: "", wantUserTimeout: "60000"},
		{name: "configured", value: "90s", wantUserTimeout: "90000"},
		{name: "disabled", value: "0", wantUserTimeout: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			address, startups := startupRecorder(t)
			env := map[string]string{
				"ESHU_POSTGRES_DSN":          "postgres://u@" + address + "/db?sslmode=disable",
				"ESHU_POSTGRES_PING_TIMEOUT": "200ms",
				deadclient.EnvTimeout:        tc.value,
			}
			if _, err := OpenPostgres(context.Background(), func(key string) string { return env[key] }); err == nil {
				t.Fatal("OpenPostgres succeeded against a server that hangs up")
			}
			select {
			case parameters := <-startups:
				if got := parameters["tcp_user_timeout"]; got != tc.wantUserTimeout {
					t.Fatalf("startup tcp_user_timeout = %q, want %q (%v)", got, tc.wantUserTimeout, parameters)
				}
				_, sentIdle := parameters["tcp_keepalives_idle"]
				if sentIdle != (tc.wantUserTimeout != "") {
					t.Fatalf("startup tcp_keepalives_idle sent = %t (%v)", sentIdle, parameters)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("no startup packet reached the server")
			}
		})
	}
}

func TestLoadPostgresConfigRejectsInvalidDeadClientTimeout(t *testing.T) {
	t.Parallel()
	env := map[string]string{"ESHU_POSTGRES_DSN": "postgres://u@localhost/db", deadclient.EnvTimeout: "1s"}
	_, err := LoadPostgresConfig(func(key string) string { return env[key] })
	if !errors.Is(err, deadclient.ErrInvalidTimeout) {
		t.Fatalf("LoadPostgresConfig error = %v, want ErrInvalidTimeout", err)
	}
}

// TestOpenBoundedPostgresLogsDeadClientBoundOnCallerLogger proves the record
// reaches the structured logger the API passes in, not slog.Default.
func TestOpenBoundedPostgresLogsDeadClientBoundOnCallerLogger(t *testing.T) {
	t.Parallel()
	dsn, _ := startMinimalPGWireServer(t)
	var logs bytes.Buffer
	db, err := OpenBoundedPostgres(context.Background(), func(key string) string {
		if key == "ESHU_POSTGRES_DSN" {
			return dsn
		}
		return ""
	}, slog.New(slog.NewJSONHandler(&logs, nil)))
	if err != nil {
		t.Fatalf("OpenBoundedPostgres() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if want := `"event_name":"postgres.session.dead_client_bound"`; !strings.Contains(logs.String(), want) {
		t.Fatalf("caller logger lacks %s:\n%s", want, logs.String())
	}
}

// startupRecorder listens on loopback, reads each connection's startup message,
// reports its parameters, and closes the connection.
func startupRecorder(t *testing.T) (string, <-chan map[string]string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	startups := make(chan map[string]string, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			message, err := pgproto3.NewBackend(conn, conn).ReceiveStartupMessage()
			if startup, ok := message.(*pgproto3.StartupMessage); ok && err == nil {
				select {
				case startups <- startup.Parameters:
				default:
				}
			}
			_ = conn.Close()
		}
	}()
	return listener.Addr().String(), startups
}
