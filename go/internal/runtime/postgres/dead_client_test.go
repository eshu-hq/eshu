// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deadclient"
)

// TestLoadConfigDeadClientBoundReachesBothPools proves the variable reaches
// Config and both pool endpoint configs built from it (#12610).
func TestLoadConfigDeadClientBoundReachesBothPools(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, value, wantUserTimeout string
		want                         time.Duration
	}{
		{name: "default", value: "", want: time.Minute, wantUserTimeout: "60000"},
		{name: "configured", value: "90s", want: 90 * time.Second, wantUserTimeout: "90000"},
		{name: "disabled", value: "0", want: 0, wantUserTimeout: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := map[string]string{
				"ESHU_POSTGRES_DSN":      "postgres://u@writer/db",
				"ESHU_POSTGRES_READ_DSN": "postgres://u@reader/db",
				deadclient.EnvTimeout:    tc.value,
			}
			cfg, err := LoadConfig(func(key string) string { return env[key] })
			if err != nil {
				t.Fatalf("LoadConfig: %v", err)
			}
			if cfg.DeadClient.Timeout != tc.want {
				t.Fatalf("DeadClient.Timeout = %s, want %s", cfg.DeadClient.Timeout, tc.want)
			}
			for _, dsn := range []string{cfg.WriterDSN, cfg.ReadDSN} {
				endpoint, _, err := parseBoundedEndpoint(dsn, cfg.DeadClient)
				if err != nil {
					t.Fatalf("parseBoundedEndpoint: %v", err)
				}
				if got := endpoint.RuntimeParams["tcp_user_timeout"]; got != tc.wantUserTimeout {
					t.Errorf("%s tcp_user_timeout = %q, want %q", endpoint.Host, got, tc.wantUserTimeout)
				}
			}
		})
	}
}

func TestLoadConfigRejectsInvalidDeadClientTimeout(t *testing.T) {
	t.Parallel()
	env := map[string]string{"ESHU_POSTGRES_DSN": "postgres://u@writer/db", deadclient.EnvTimeout: "1s"}
	// LoadConfig replaces base-config causes with one fixed message, so the
	// variable name is the only thing the caller can match.
	_, err := LoadConfig(func(key string) string { return env[key] })
	if err == nil || !strings.Contains(err.Error(), deadclient.EnvTimeout) {
		t.Fatalf("LoadConfig error = %v, want it to name %s", err, deadclient.EnvTimeout)
	}
}

// TestOpenSendsDeadClientBoundToWriter reads the startup packet Open sends for
// the writer. The server hangs up, so Open fails before the reader dials.
func TestOpenSendsDeadClientBoundToWriter(t *testing.T) {
	t.Parallel()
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
	env := map[string]string{
		"ESHU_POSTGRES_DSN":          "postgres://u@" + listener.Addr().String() + "/db?sslmode=disable",
		"ESHU_POSTGRES_PING_TIMEOUT": "500ms",
	}
	cfg, err := LoadConfig(func(key string) string { return env[key] })
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if access, err := Open(context.Background(), cfg, nil); err == nil {
		_ = access.Close()
		t.Fatal("Open succeeded against a server that hangs up")
	}
	select {
	case parameters := <-startups:
		if got := parameters["tcp_user_timeout"]; got != "60000" {
			t.Fatalf("writer startup tcp_user_timeout = %q, want 60000 (%v)", got, parameters)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no startup packet reached the server")
	}
}

func TestOpenRejectsInvalidDeadClientBound(t *testing.T) {
	t.Parallel()
	env := map[string]string{"ESHU_POSTGRES_DSN": "postgres://u@writer.invalid/db"}
	cfg, err := LoadConfig(func(key string) string { return env[key] })
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	for _, timeout := range []time.Duration{-time.Minute, 3 * time.Second} {
		cfg.DeadClient = deadclient.Bound{Timeout: timeout}
		access, err := Open(context.Background(), cfg, nil)
		if access != nil {
			_ = access.Close()
		}
		if !errors.Is(err, deadclient.ErrInvalidTimeout) {
			t.Fatalf("Open with timeout %s error = %v, want ErrInvalidTimeout", timeout, err)
		}
	}
}
