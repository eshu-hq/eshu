// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package boundederr

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/stdlib"
)

// encodeLeak is an int8 argument pgx cannot encode into int4; pgx writes it
// into the encode failure.
const encodeLeak = "4242424242"

// rejectWithValue answers every prepare with a data exception that echoes the
// bound value, as PostgreSQL does for invalid text input.
func rejectWithValue() *pgproto3.ErrorResponse {
	return &pgproto3.ErrorResponse{
		Severity: "ERROR", Code: "22P02",
		Message: `invalid input syntax for type integer: "` + secret + `"`,
	}
}

// A connect hook can run statements, so connect is not argument-free. A stdlib
// AfterConnect hook's encode failure, and a data exception from any connect
// hook, including one pgx wraps in a *pgconn.ConnectError, must not put the
// bound value in the record (eshu-hq/eshu#12063). A class 22 error there logs
// at ERROR: a failed connect means the pool could not open a connection, which
// an operator has to see.
func TestConnectHookFailureKeepsTheBoundValueOutOfTheRecord(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		reject *pgproto3.ErrorResponse
		hook   func(cfg *pgx.ConnConfig) []stdlib.OptionOpenDB
		leak   string
		want   []string
	}{
		{
			name: "stdlib AfterConnect encode failure",
			hook: func(*pgx.ConnConfig) []stdlib.OptionOpenDB {
				return []stdlib.OptionOpenDB{stdlib.OptionAfterConnect(func(ctx context.Context, conn *pgx.Conn) error {
					_, err := conn.Exec(ctx, "SELECT $1::int4", int64(4242424242))
					return err
				})}
			},
			leak: encodeLeak,
			want: []string{"level=ERROR", "postgres_store.sqlstate=\"\"", "driver error text withheld"},
		},
		{
			name:   "stdlib AfterConnect data exception",
			reject: rejectWithValue(),
			hook: func(*pgx.ConnConfig) []stdlib.OptionOpenDB {
				return []stdlib.OptionOpenDB{stdlib.OptionAfterConnect(func(ctx context.Context, conn *pgx.Conn) error {
					_, err := conn.Exec(ctx, "SELECT $1::text::int4", secret)
					return err
				})}
			},
			leak: secret,
			want: []string{"level=ERROR", "postgres_store.sqlstate=22P02", "data exception message withheld (SQLSTATE 22P02)"},
		},
		{
			name:   "pgconn ValidateConnect data exception inside a ConnectError",
			reject: rejectWithValue(),
			hook: func(cfg *pgx.ConnConfig) []stdlib.OptionOpenDB {
				cfg.ValidateConnect = func(ctx context.Context, conn *pgconn.PgConn) error {
					return conn.ExecParams(ctx, "SELECT $1::text::int4", [][]byte{[]byte(secret)}, nil, nil, nil).Read().Err
				}
				return nil
			},
			leak: secret,
			want: []string{"level=ERROR", "postgres_store.sqlstate=22P02", "data exception message withheld (SQLSTATE 22P02)"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := wireServer(t, tt.reject)
			db, logs := openWire(t, cfg, tt.hook(cfg)...)
			err := db.PingContext(context.Background())
			requireBounded(t, err, KindFailed, tt.leak)
			if cause := errors.Unwrap(err); !strings.Contains(cause.Error(), tt.leak) {
				t.Fatalf("control: driver error %q lacks the value; the fixture proves nothing", cause)
			}
			requireLog(t, logs.String(), []string{tt.leak, "invalid input syntax"},
				append(tt.want, "postgres_store.operation=connect")...)
		})
	}
}

// A server error outside class 22 from a connect hook keeps the ConnectError
// text, so the record still names the connection target and the hook. A class
// 23 error there logs at ERROR rather than taking the WARN a statement's
// integrity error gets: a failed connect means the pool could not open a
// connection, which an operator has to see.
func TestConnectErrorOutsideClass22KeepsTheConnectionTarget(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		code    string
		message string
	}{
		{"42501", "permission denied for table probe"},
		{"23505", "duplicate key value violates unique constraint probe_pkey"},
	} {
		t.Run(tt.code, func(t *testing.T) {
			t.Parallel()

			cfg := wireServer(t, &pgproto3.ErrorResponse{Severity: "ERROR", Code: tt.code, Message: tt.message})
			cfg.ValidateConnect = func(ctx context.Context, conn *pgconn.PgConn) error {
				return conn.ExecParams(ctx, "SELECT 1 FROM probe", nil, nil, nil, nil).Read().Err
			}
			db, logs := openWire(t, cfg)
			if err := db.PingContext(context.Background()); err == nil {
				t.Fatal("PingContext() error = nil, want the ValidateConnect failure")
			}
			requireLog(t, logs.String(), []string{"withheld", "level=WARN"},
				"level=ERROR", "postgres_store.operation=connect", "postgres_store.sqlstate="+tt.code,
				"user=u database=d", "ValidateConnect failed", tt.message)
		})
	}
}

// startingUp is a wire server that answers every startup with FATAL 57P03, as
// a standby still starting or a primary shutting down does.
func startingUp(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			raw, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer func() { _ = raw.Close() }()
				backend := pgproto3.NewBackend(raw, raw)
				if _, err := backend.ReceiveStartupMessage(); err != nil {
					return
				}
				backend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: "57P03", Message: "the database system is starting up"})
				_ = backend.Flush()
			}()
		}
	}()
	return listener.Addr().String()
}

// pgconn joins every host's failure into one ConnectError, and errors.As finds
// only the first PgError in it. A class 22 echo from a later host must still
// be withheld, and the record names that SQLSTATE.
func TestMultiHostConnectErrorWithholdsAClass22FromAnyHost(t *testing.T) {
	t.Parallel()

	second := wireServer(t, rejectWithValue())
	cfg, err := pgx.ParseConfig("postgres://u@" + startingUp(t) + "," +
		net.JoinHostPort(second.Host, strconv.Itoa(int(second.Port))) + "/d?sslmode=disable&connect_timeout=5")
	if err != nil {
		t.Fatalf("ParseConfig() error = %v", err)
	}
	cfg.ValidateConnect = func(ctx context.Context, conn *pgconn.PgConn) error {
		return conn.ExecParams(ctx, "SELECT $1::text::int4", [][]byte{[]byte(secret)}, nil, nil, nil).Read().Err
	}
	db, logs := openWire(t, cfg)
	err = db.PingContext(context.Background())
	if err == nil {
		t.Fatal("PingContext() error = nil, want the joined connect failure")
	}
	cause := errors.Unwrap(err)
	var first *pgconn.PgError
	if !strings.Contains(cause.Error(), secret) || !errors.As(cause, &first) || first.Code != "57P03" {
		t.Fatalf("control: want the value in the driver error and 57P03 as the first PgError, got %v", cause)
	}
	requireLog(t, logs.String(), []string{secret, "invalid input syntax", "starting up"},
		"level=ERROR", "postgres_store.operation=connect", "postgres_store.sqlstate=22P02",
		"data exception message withheld (SQLSTATE 22P02)")
}

// The same whole-tree rule holds for any operation: a joined error keeps no
// text when any PgError in it is class 22, and keeps the first PgError's
// message when none is.
func TestJoinedErrorDetailChecksEveryPgError(t *testing.T) {
	t.Parallel()

	starting := &pgconn.PgError{Severity: "FATAL", Code: "57P03", Message: "the database system is starting up"}
	echo := &pgconn.PgError{Severity: "ERROR", Code: "22P02", Message: `invalid input syntax for type integer: "` + secret + `"`}
	denied := &pgconn.PgError{Severity: "ERROR", Code: "42501", Message: "permission denied for table probe"}
	for _, tt := range []struct {
		name      string
		err       error
		detail    string
		sqlState  string
		forbidden string
	}{
		{"class 22 behind another PgError", fmt.Errorf("x: %w", errors.Join(starting, fmt.Errorf("y: %w", echo))), "data exception message withheld (SQLSTATE 22P02)", "22P02", secret},
		{"no class 22", errors.Join(starting, denied), "FATAL: the database system is starting up (SQLSTATE 57P03)", "57P03", "permission denied"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for _, operation := range []string{opConnect, opQuery} {
				got := detail(operation, tt.err)
				if got != tt.detail || strings.Contains(got, tt.forbidden) {
					t.Errorf("detail(%s) = %q, want %q", operation, got, tt.detail)
				}
			}
			if got := pgErrorOf(tt.err); got == nil || got.Code != tt.sqlState {
				t.Errorf("pgErrorOf() = %v, want SQLSTATE %s", got, tt.sqlState)
			}
		})
	}
}
