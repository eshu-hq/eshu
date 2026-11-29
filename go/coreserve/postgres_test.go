// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// The fixture values a pgx error would carry: the connection user, the
// database, and the dialed host. A bounded error must contain none of them.
const (
	leakUser = "fixture-user-q7"
	leakDB   = "fixture-db-q7"
	leakHost = "fixture-host-q7.invalid"
)

// storeErrorEvent is core's operator record for a bounded failure.
const storeErrorEvent = "postgres.store.error"

// boundedTexts is core's closed set of client-safe error texts.
var boundedTexts = map[string]bool{
	"postgres store unavailable":      true,
	"postgres store timed out":        true,
	"postgres store request canceled": true,
	"postgres store statement failed": true,
}

// errCause is the driver cause a bounded error must still unwrap to.
var errCause = errors.New("fixture driver cause")

// leakError formats the connection target the way pgx does and unwraps to
// errCause.
type leakError struct{}

func (leakError) Error() string {
	return fmt.Sprintf("failed to connect to `user=%s database=%s`: %s:5432: server error", leakUser, leakDB, leakHost)
}

func (leakError) Unwrap() error { return errCause }

// fakeConnector hands out conn, or fails every dial with dialErr.
type fakeConnector struct {
	dialErr error
	conn    driver.Conn
}

func (f *fakeConnector) Connect(context.Context) (driver.Conn, error) {
	if f.dialErr != nil {
		return nil, f.dialErr
	}
	return f.conn, nil
}

func (f *fakeConnector) Driver() driver.Driver { return fakeDriver{} }

type fakeDriver struct{}

func (fakeDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("fake driver: Open unused")
}

// partialConn implements seven of the eight pgx stdlib driver interfaces the
// bounded connector requires: it has no ResetSession. Every statement fails
// with leakError.
type partialConn struct {
	closes atomic.Int32
}

func (c *partialConn) Prepare(string) (driver.Stmt, error) { return nil, leakError{} }
func (c *partialConn) PrepareContext(context.Context, string) (driver.Stmt, error) {
	return nil, leakError{}
}
func (c *partialConn) Close() error              { c.closes.Add(1); return nil }
func (c *partialConn) Begin() (driver.Tx, error) { return nil, leakError{} }
func (c *partialConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return nil, leakError{}
}
func (c *partialConn) Ping(context.Context) error               { return nil }
func (c *partialConn) CheckNamedValue(*driver.NamedValue) error { return nil }
func (c *partialConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return nil, leakError{}
}

func (c *partialConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return nil, leakError{}
}

// fullConn adds ResetSession, so it implements all eight interfaces.
type fullConn struct {
	partialConn
}

func (c *fullConn) ResetSession(context.Context) error { return nil }

var _ interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.NamedValueChecker
	driver.SessionResetter
} = (*fullConn)(nil)

// recordLog is a JSON slog sink the tests count records in.
type recordLog struct {
	buf bytes.Buffer
}

func (r *recordLog) logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(&r.buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// events counts the records whose event_name is storeErrorEvent.
func (r *recordLog) events(t *testing.T) int {
	t.Helper()
	count := 0
	scanner := bufio.NewScanner(bytes.NewReader(r.buf.Bytes()))
	for scanner.Scan() {
		var record map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatalf("decode log record %q: %v", scanner.Text(), err)
		}
		if record["event_name"] == storeErrorEvent {
			count++
		}
	}
	return count
}

// failure is one database/sql call that reaches the driver and fails.
type failure struct {
	name string
	run  func(ctx context.Context, db *sql.DB) error
	conn func() *fakeConnector
}

func failures() []failure {
	return []failure{
		{
			name: "dial",
			run:  func(ctx context.Context, db *sql.DB) error { return db.PingContext(ctx) },
			conn: func() *fakeConnector { return &fakeConnector{dialErr: leakError{}} },
		},
		{
			name: "exec",
			run: func(ctx context.Context, db *sql.DB) error {
				_, err := db.ExecContext(ctx, "UPDATE fixture SET touched = true")
				return err
			},
			conn: func() *fakeConnector { return &fakeConnector{conn: &fullConn{}} },
		},
		{
			name: "query",
			run: func(ctx context.Context, db *sql.DB) error {
				rows, err := db.QueryContext(ctx, "SELECT id FROM fixture")
				if rows != nil {
					_ = rows.Close()
				}
				return err
			},
			conn: func() *fakeConnector { return &fakeConnector{conn: &fullConn{}} },
		},
	}
}

func openDB(t *testing.T, connector driver.Connector) *sql.DB {
	t.Helper()
	db := sql.OpenDB(connector)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// assertBounded checks the three properties of a bounded error: fixed text,
// no connection target, and the cause still reachable.
func assertBounded(t *testing.T, err error, leaks ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("error = nil; want a bounded failure")
	}
	text := err.Error()
	if !boundedTexts[text] {
		t.Errorf("error text = %q; want one of core's fixed bounded texts", text)
	}
	for _, leak := range leaks {
		if strings.Contains(text, leak) {
			t.Errorf("error text %q carries %q", text, leak)
		}
	}
	if !errors.Is(err, errCause) {
		t.Errorf("errors.Is(err, cause) = false for %q; the cause must stay behind Unwrap", text)
	}
}

// TestBoundedConnectorDialErrorIsBounded covers the dial path: a connect
// failure that names the user, database, and host reaches the caller as a
// fixed text with the cause still reachable.
func TestBoundedConnectorDialErrorIsBounded(t *testing.T) {
	db := openDB(t, coreserve.NewBoundedConnector(&fakeConnector{dialErr: leakError{}}, (&recordLog{}).logger()))
	assertBounded(t, db.PingContext(context.Background()), leakUser, leakDB, leakHost)
}

// TestBoundedConnectorStatementErrorsAreBounded covers the statement path on a
// connection that implements every pgx stdlib interface.
func TestBoundedConnectorStatementErrorsAreBounded(t *testing.T) {
	for _, tc := range failures()[1:] {
		t.Run(tc.name, func(t *testing.T) {
			db := openDB(t, coreserve.NewBoundedConnector(tc.conn(), (&recordLog{}).logger()))
			assertBounded(t, tc.run(context.Background(), db), leakUser, leakDB, leakHost)
		})
	}
}

// TestBoundedConnectorNegativeControlLeaks proves the fixture carries leakable
// text: the same fakes through a bare database/sql pool expose all three values.
func TestBoundedConnectorNegativeControlLeaks(t *testing.T) {
	for _, tc := range failures() {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run(context.Background(), openDB(t, tc.conn()))
			if err == nil {
				t.Fatal("bare pool error = nil; want the fixture failure")
			}
			for _, leak := range []string{leakUser, leakDB, leakHost} {
				if !strings.Contains(err.Error(), leak) {
					t.Errorf("bare pool error %q lacks %q; the fixture must carry leakable text", err, leak)
				}
			}
		})
	}
}

// TestBoundedConnectorFailsClosedOnNonPgxConn covers a driver connection that
// lacks one of the eight required interfaces: Connect fails and closes it.
func TestBoundedConnectorFailsClosedOnNonPgxConn(t *testing.T) {
	raw := &partialConn{}
	if _, ok := any(raw).(driver.SessionResetter); ok {
		t.Fatal("fixture implements driver.SessionResetter; it must lack one required interface")
	}
	db := openDB(t, coreserve.NewBoundedConnector(&fakeConnector{conn: raw}, (&recordLog{}).logger()))
	if err := db.PingContext(context.Background()); err == nil {
		t.Fatal("PingContext error = nil; want Connect to fail closed on a non-pgx connection")
	}
	if got := raw.closes.Load(); got != 1 {
		t.Errorf("raw connection closed %d times; want 1", got)
	}
}

// TestBoundedConnectorLogsOneRecordPerFailure covers the operator record: the
// supplied logger gets exactly one postgres.store.error per bounded failure
// except a caller-canceled one (see TestBoundedConnectorCanceledRequestLogsNothing).
func TestBoundedConnectorLogsOneRecordPerFailure(t *testing.T) {
	for _, tc := range failures() {
		t.Run(tc.name, func(t *testing.T) {
			var sink recordLog
			db := openDB(t, coreserve.NewBoundedConnector(tc.conn(), sink.logger()))
			if err := tc.run(context.Background(), db); err == nil {
				t.Fatal("error = nil; want the fixture failure")
			}
			if got := sink.events(t); got != 1 {
				t.Errorf("%s records = %d; want 1\n%s", storeErrorEvent, got, sink.buf.String())
			}
		})
	}
}

// canceledError carries the same leakable connection target as leakError but
// unwraps to context.Canceled, the way a caller-canceled pgx call does.
type canceledError struct{ leakError }

func (canceledError) Unwrap() error { return context.Canceled }

// canceledConn fails every exec with canceledError.
type canceledConn struct {
	fullConn
}

func (c *canceledConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return nil, canceledError{}
}

// TestBoundedConnectorCanceledRequestLogsNothing covers the one exception to
// the one-record rule: a caller-canceled request is not a fault, so the error
// is bounded to the cancel text and the logger gets no record.
func TestBoundedConnectorCanceledRequestLogsNothing(t *testing.T) {
	cases := []struct {
		name string
		conn *fakeConnector
		run  func(ctx context.Context, db *sql.DB) error
	}{
		{
			name: "dial",
			conn: &fakeConnector{dialErr: canceledError{}},
			run:  func(ctx context.Context, db *sql.DB) error { return db.PingContext(ctx) },
		},
		{
			name: "exec",
			conn: &fakeConnector{conn: &canceledConn{}},
			run: func(ctx context.Context, db *sql.DB) error {
				_, err := db.ExecContext(ctx, "UPDATE fixture SET touched = true")
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sink recordLog
			db := openDB(t, coreserve.NewBoundedConnector(tc.conn, sink.logger()))
			err := tc.run(context.Background(), db)
			if err == nil {
				t.Fatal("error = nil; want the canceled fixture failure")
			}
			const want = "postgres store request canceled"
			if err.Error() != want {
				t.Errorf("error text = %q; want %q", err, want)
			}
			for _, leak := range []string{leakUser, leakDB, leakHost} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("error text %q carries %q", err, leak)
				}
			}
			if !errors.Is(err, context.Canceled) {
				t.Errorf("errors.Is(err, context.Canceled) = false for %q; the cause must stay behind Unwrap", err)
			}
			if sink.buf.Len() != 0 {
				t.Errorf("canceled request wrote log records; want none\n%s", sink.buf.String())
			}
		})
	}
}

// TestBoundedConnectorNilLoggerUsesDefault covers a nil logger: no panic, the
// error is still bounded, and the record goes to slog.Default.
func TestBoundedConnectorNilLoggerUsesDefault(t *testing.T) {
	var sink recordLog
	previous := slog.Default()
	slog.SetDefault(sink.logger())
	t.Cleanup(func() { slog.SetDefault(previous) })

	tc := failures()[1]
	db := openDB(t, coreserve.NewBoundedConnector(tc.conn(), nil))
	assertBounded(t, tc.run(context.Background(), db), leakUser, leakDB, leakHost)
	if got := sink.events(t); got != 1 {
		t.Errorf("default-logger %s records = %d; want 1", storeErrorEvent, got)
	}
}

// TestBoundedConnectorLive wraps the real pgx stdlib connector. It skips
// without ESHU_POSTGRES_DSN; run it against a disposable Postgres with
// password auth (scripts/run-coreserve-live-consumer.sh does, in CI).
func TestBoundedConnectorLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse ESHU_POSTGRES_DSN: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	t.Run("accepts a real connection", func(t *testing.T) {
		db := openDB(t, coreserve.NewBoundedConnector(stdlib.GetConnector(*cfg), (&recordLog{}).logger()))
		var one int
		if err := db.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
			t.Fatalf("SELECT 1 = %d, %v; want 1, nil", one, err)
		}
	})

	t.Run("statement failure is bounded", func(t *testing.T) {
		db := openDB(t, coreserve.NewBoundedConnector(stdlib.GetConnector(*cfg), (&recordLog{}).logger()))
		_, err := db.ExecContext(ctx, "SELECT 1/0")
		if err == nil || err.Error() != "postgres store statement failed" {
			t.Fatalf("SELECT 1/0 error = %v; want %q", err, "postgres store statement failed")
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "22012" {
			t.Fatalf("errors.As(*pgconn.PgError) = %v (%v); want SQLSTATE 22012", pgErr, err)
		}
	})

	t.Run("wrong credentials are bounded", func(t *testing.T) {
		bad := cfg.Copy()
		bad.Password = "coreserve-bounded-connector-wrong-password"
		leaks := liveLeakTokens(bad)

		bareErr := openDB(t, stdlib.GetConnector(*bad)).PingContext(ctx)
		if bareErr == nil {
			t.Fatal("bare wrong-password ping succeeded; the server must enforce password auth")
		}
		if !strings.Contains(bareErr.Error(), "user="+bad.User) {
			t.Fatalf("bare error %q lacks %q; the control must carry leakable text", bareErr, "user="+bad.User)
		}

		err := openDB(t, coreserve.NewBoundedConnector(stdlib.GetConnector(*bad), (&recordLog{}).logger())).PingContext(ctx)
		if err == nil {
			t.Fatal("bounded wrong-password ping succeeded")
		}
		if !boundedTexts[err.Error()] {
			t.Errorf("error text = %q; want one of core's fixed bounded texts", err)
		}
		for _, leak := range leaks {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("error text %q carries %q", err, leak)
			}
		}
	})
}

// liveLeakTokens returns the connection-target strings a bounded error must not
// carry. The user and database are matched in pgx's "user=" and "database="
// shape, not bare, so a stock "postgres" user or database cannot collide with
// the fixed texts. An empty value is dropped (every text contains ""), and so
// is any value that is a substring of a fixed text, which no pgx error text
// could be told apart from.
func liveLeakTokens(cfg *pgx.ConnConfig) []string {
	var tokens []string
	for _, token := range []string{"user=" + cfg.User, "database=" + cfg.Database, cfg.Host} {
		if token == "user=" || token == "database=" || token == "" {
			continue
		}
		collides := false
		for text := range boundedTexts {
			if strings.Contains(text, token) {
				collides = true
			}
		}
		if !collides {
			tokens = append(tokens, token)
		}
	}
	return tokens
}
