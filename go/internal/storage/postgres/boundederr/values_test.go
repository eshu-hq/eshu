// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package boundederr

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
)

// secret stands for a value a client bound to a statement.
const secret = "tenant-secret-q7"

// wireServer is a minimal PostgreSQL wire server. It accepts any startup, then
// answers each prepare with one int4 parameter, or with reject when it is set,
// so the real pgx stdlib connector runs its own argument encoding without a
// database.
func wireServer(t *testing.T, reject *pgproto3.ErrorResponse) *pgx.ConnConfig {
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
			go serveWire(raw, reject)
		}
	}()
	cfg, err := pgx.ParseConfig("postgres://u@" + listener.Addr().String() + "/d?sslmode=disable&connect_timeout=5")
	if err != nil {
		t.Fatalf("ParseConfig() error = %v", err)
	}
	return cfg
}

func serveWire(raw net.Conn, reject *pgproto3.ErrorResponse) {
	defer func() { _ = raw.Close() }()
	backend := pgproto3.NewBackend(raw, raw)
	if _, err := backend.ReceiveStartupMessage(); err != nil {
		return
	}
	backend.Send(&pgproto3.AuthenticationOk{})
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	failed := false
	for backend.Flush() == nil {
		message, err := backend.Receive()
		if err != nil {
			return
		}
		switch message.(type) {
		case *pgproto3.Parse:
			if reject != nil {
				failed = true
				backend.Send(reject)
				continue
			}
			backend.Send(&pgproto3.ParseComplete{})
		case *pgproto3.Describe:
			if !failed {
				backend.Send(&pgproto3.ParameterDescription{ParameterOIDs: []uint32{pgtype.Int4OID}})
				backend.Send(&pgproto3.NoData{})
			}
		case *pgproto3.Bind:
			// Reached only when encoding succeeded: fail instead of hanging.
			if !failed {
				failed = true
				backend.Send(&pgproto3.ErrorResponse{Severity: "ERROR", Code: "XX000", Message: "unexpected bind"})
			}
		case *pgproto3.Sync:
			failed = false
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		case *pgproto3.Terminate:
			return
		}
	}
}

// openWire builds the pool the way the API writer pool and
// coreserve.NewBoundedConnector do: the pgx stdlib connector behind
// NewConnector.
func openWire(t *testing.T, cfg *pgx.ConnConfig, opts ...stdlib.OptionOpenDB) (*sql.DB, *bytes.Buffer) {
	t.Helper()

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	db := sql.OpenDB(NewConnector(stdlib.GetConnector(*cfg, opts...), WithLogger(logger)))
	t.Cleanup(func() { _ = db.Close() })
	return db, &logs
}

func requireLog(t *testing.T, logs string, absent []string, present ...string) {
	t.Helper()

	for _, value := range absent {
		if strings.Contains(logs, value) {
			t.Errorf("operator log carries %q:\n%s", value, logs)
		}
	}
	for _, want := range present {
		if !strings.Contains(logs, want) {
			t.Errorf("operator log lacks %q:\n%s", want, logs)
		}
	}
}

func TestEncodeFailureKeepsTheBoundValueOutOfTheRecord(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		arg  any
		leak string
	}{
		{"integer above int4", int64(4242424242), "4242424242"},
		{"slice for an integer", []string{secret}, secret},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			db, logs := openWire(t, wireServer(t, nil))
			rows, err := db.QueryContext(context.Background(), "SELECT 1 WHERE $1::int4 > 0", tt.arg)
			if rows != nil {
				_ = rows.Close()
			}
			requireBounded(t, err, KindFailed, tt.leak)
			if cause := errors.Unwrap(err); !strings.Contains(cause.Error(), tt.leak) {
				t.Fatalf("control: pgx error %q lacks the value; the fixture proves nothing", cause)
			}
			requireLog(t, logs.String(), []string{tt.leak},
				"level=WARN", "postgres_store.operation=query", "failure_class=failed",
				"driver error text withheld", "SELECT 1 WHERE $1::int4 > 0")
		})
	}
}

func TestDataExceptionMessageIsWithheld(t *testing.T) {
	t.Parallel()

	db, logs := openWire(t, wireServer(t, &pgproto3.ErrorResponse{
		Severity: "ERROR", Code: "22P02",
		Message: `invalid input syntax for type integer: "` + secret + `"`,
	}))
	_, err := db.ExecContext(context.Background(), "SELECT $1::text::int4", secret)
	requireBounded(t, err, KindFailed, secret)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || !strings.Contains(pgErr.Message, secret) {
		t.Fatalf("control: errors.As(PgError) = %v, want the echoed message behind Unwrap", pgErr)
	}
	requireLog(t, logs.String(), []string{secret, "invalid input syntax"},
		"level=WARN", "postgres_store.sqlstate=22P02", "data exception message withheld")
}

func TestStatementFailureDetailIsBuiltFromFixedCauses(t *testing.T) {
	t.Parallel()

	reset := &net.OpError{
		Op: "read", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 7), Port: 5432},
		Err: os.NewSyscallError("read", syscall.ECONNRESET),
	}
	server := &pgconn.PgError{Severity: "ERROR", Code: "XX000", Message: "boom"}
	// Only a failed statement the server did not report drops to WARN: a client
	// can trigger it with an argument pgx cannot encode. A connection lost
	// mid-statement (failure_class=unavailable) is not client-triggerable and
	// stays at ERROR.
	for _, tt := range []struct {
		name  string
		cause error
		level string
		want  []string
	}{
		{"opaque", fmt.Errorf("convert field 0 failed: %s", secret), "WARN", []string{"failure_class=failed", "*errors.errorString"}},
		{"network", fmt.Errorf("%s: %w", secret, reset), "ERROR", []string{"failure_class=unavailable", "read tcp 10.0.0.7:5432", "connection reset by peer"}},
		{"unexpected eof", fmt.Errorf("%s: %w", secret, io.ErrUnexpectedEOF), "ERROR", []string{"failure_class=unavailable", "unexpected EOF"}},
		// A call on a connection pgx already closed keeps failure_class=failed
		// (the client text is unchanged) but is connection loss, so ERROR.
		{"conn closed", fmt.Errorf("%s: %w", secret, pgconn.ErrConnClosed), "ERROR", []string{"failure_class=failed", "conn closed"}},
		{"deadline", fmt.Errorf("%s: %w", secret, context.DeadlineExceeded), "WARN", []string{"failure_class=timeout", "context deadline exceeded"}},
		{"wrapped server error", fmt.Errorf("%s: %w", secret, server), "ERROR", []string{"failure_class=failed", "ERROR: boom (SQLSTATE XX000)"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			db, _, logs := openFake(t, &script{execErr: tt.cause})
			if _, err := db.ExecContext(context.Background(), "UPDATE t SET x = $1", 1); err == nil {
				t.Fatal("ExecContext() error = nil, want the scripted failure")
			}
			requireLog(t, logs.String(), []string{secret}, append(tt.want, "level="+tt.level)...)
		})
	}
}

func TestNonStatementFailureStaysAtErrorWithoutDriverText(t *testing.T) {
	t.Parallel()

	db, _, logs := openFake(t, &script{commitErr: errors.New(secret)})
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("BeginTx() error = %v, want nil", err)
	}
	if err := tx.Commit(); err == nil {
		t.Fatal("Commit() error = nil, want the scripted failure")
	}
	requireLog(t, logs.String(), []string{secret},
		"level=ERROR", "postgres_store.operation=commit", "driver error text withheld")
}

// A dial failure is a *pgconn.ConnectError built from the connection target and
// the network error, with no statement behind it, so its driver text stays in
// the record.
func TestConnectFailureKeepsTheDriverText(t *testing.T) {
	t.Parallel()

	cfg, err := pgx.ParseConfig("postgres://alice@127.0.0.1:1/appdb?sslmode=disable&connect_timeout=2")
	if err != nil {
		t.Fatalf("ParseConfig() error = %v", err)
	}
	db, logs := openWire(t, cfg)
	if err := db.PingContext(context.Background()); err == nil {
		t.Fatal("PingContext() error = nil, want a dial failure")
	}
	requireLog(t, logs.String(), []string{"withheld"},
		"level=ERROR", "postgres_store.operation=connect", "user=alice database=appdb", "127.0.0.1:1", "connection refused")
}
