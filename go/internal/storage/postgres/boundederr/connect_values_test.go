// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package boundederr

import (
	"context"
	"errors"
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
// bound value in the record (eshu-hq/eshu#12063).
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
			want: []string{"level=WARN", "postgres_store.sqlstate=22P02", "data exception message withheld (SQLSTATE 22P02)"},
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
			want: []string{"level=WARN", "postgres_store.sqlstate=22P02", "data exception message withheld (SQLSTATE 22P02)"},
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
// text, so the record still names the connection target and the hook.
func TestConnectErrorOutsideClass22KeepsTheConnectionTarget(t *testing.T) {
	t.Parallel()

	cfg := wireServer(t, &pgproto3.ErrorResponse{Severity: "ERROR", Code: "42501", Message: "permission denied for table probe"})
	cfg.ValidateConnect = func(ctx context.Context, conn *pgconn.PgConn) error {
		return conn.ExecParams(ctx, "SELECT 1 FROM probe", nil, nil, nil, nil).Read().Err
	}
	db, logs := openWire(t, cfg)
	if err := db.PingContext(context.Background()); err == nil {
		t.Fatal("PingContext() error = nil, want the ValidateConnect failure")
	}
	requireLog(t, logs.String(), []string{"withheld"},
		"level=ERROR", "postgres_store.operation=connect", "postgres_store.sqlstate=42501",
		"user=u database=d", "ValidateConnect failed", "permission denied for table probe")
}
