// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"bytes"
	"context"
	"database/sql/driver"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/boundederr"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory"
)

// startMinimalPGWireServer accepts pgx startup, WriterSessionSQL, and
// PingContext so OpenPostgres and OpenBoundedPostgres can be exercised
// hermetically without a live database.
func startMinimalPGWireServer(t *testing.T) (dsn string, writerSetSeen *atomic.Int64) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	var seen atomic.Int64
	go func() {
		for {
			raw, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				backend := pgproto3.NewBackend(c, c)
				if _, err := backend.ReceiveStartupMessage(); err != nil {
					return
				}
				backend.Send(&pgproto3.AuthenticationOk{})
				backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
				var parsed string
				for backend.Flush() == nil {
					msg, err := backend.Receive()
					if err != nil {
						return
					}
					switch m := msg.(type) {
					case *pgproto3.Query:
						switch strings.TrimSpace(m.String) {
						case inventory.WriterSessionSQL:
							seen.Add(1)
							backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SET")})
						case "", ";":
							backend.Send(&pgproto3.EmptyQueryResponse{})
						default:
							backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
						}
						backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
					case *pgproto3.Parse:
						parsed = strings.TrimSpace(m.Query)
						if parsed == inventory.WriterSessionSQL {
							seen.Add(1)
						}
						backend.Send(&pgproto3.ParseComplete{})
					case *pgproto3.Describe:
						backend.Send(&pgproto3.ParameterDescription{})
						backend.Send(&pgproto3.NoData{})
					case *pgproto3.Bind:
						backend.Send(&pgproto3.BindComplete{})
					case *pgproto3.Execute:
						if parsed == inventory.WriterSessionSQL {
							backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SET")})
						} else {
							backend.Send(&pgproto3.EmptyQueryResponse{})
						}
					case *pgproto3.Sync:
						backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
					case *pgproto3.Terminate:
						return
					}
				}
			}(raw)
		}
	}()

	return "postgres://testuser@" + listener.Addr().String() + "/eshu?sslmode=disable&connect_timeout=5", &seen
}

func TestOpenBoundedPostgresBoundsDialErrorAndLogs(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	getenv := func(key string) string {
		switch key {
		case "ESHU_POSTGRES_DSN":
			return "postgres://alice:s3cret@127.0.0.1:1/appdb?sslmode=disable&connect_timeout=1"
		case "ESHU_POSTGRES_PING_TIMEOUT":
			return "150ms"
		default:
			return ""
		}
	}

	db, err := OpenBoundedPostgres(context.Background(), getenv, logger)
	if db != nil {
		_ = db.Close()
	}
	if err == nil {
		t.Fatal("OpenBoundedPostgres() error = nil, want dial failure")
	}
	if !strings.Contains(err.Error(), "postgres store unavailable") {
		t.Fatalf("OpenBoundedPostgres() error = %q, want bounded %q", err.Error(), "postgres store unavailable")
	}
	for _, leaked := range []string{"alice", "s3cret", "appdb", "127.0.0.1", "user=", "database="} {
		if strings.Contains(err.Error(), leaked) {
			t.Errorf("OpenBoundedPostgres() error leaks %q: %q", leaked, err.Error())
		}
	}
	var bounded *boundederr.Error
	if !errors.As(err, &bounded) || bounded.Kind() != boundederr.KindUnavailable {
		t.Errorf("errors.As(*boundederr.Error) = (%v), want KindUnavailable", bounded)
	}
	var connectErr *pgconn.ConnectError
	if !errors.As(err, &connectErr) {
		t.Error("errors.As(*pgconn.ConnectError) = false, want underlying connect error reachable")
	}
	for _, want := range []string{`"event_name":"postgres.store.error"`, `"failure_class":"unavailable"`, "user=alice"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("operator log lacks %q:\n%s", want, logs.String())
		}
	}
}

func TestOpenBoundedPostgresRejectsRoleBoundaryBeforeDial(t *testing.T) {
	t.Parallel()

	for _, envKey := range []string{"ESHU_POSTGRES_ROLE_CONTRACT_JSON", "ESHU_POSTGRES_ROLE_BOUNDARY_REQUIRED"} {
		t.Run(envKey, func(t *testing.T) {
			t.Parallel()
			getenv := func(key string) string {
				switch key {
				case envKey:
					return "true"
				case "ESHU_POSTGRES_DSN":
					return "invalid-dsn"
				default:
					return ""
				}
			}
			db, err := OpenBoundedPostgres(context.Background(), getenv, nil)
			if db != nil {
				_ = db.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "OpenPostgresForWorkload") {
				t.Fatalf("OpenBoundedPostgres() error = %v, want role boundary denial before dial", err)
			}
		})
	}
}

func TestOpenPostgresWithConnectorPreservesRoleAttestorAndBoundsFailure(t *testing.T) {
	t.Parallel()

	dsn, _ := startMinimalPGWireServer(t)
	sentinel := errors.New("role attestation denied")
	var attestCalls atomic.Int64
	attestor := func(context.Context, *pgconn.PgConn) error {
		attestCalls.Add(1)
		return sentinel
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	getenv := func(key string) string {
		switch key {
		case "ESHU_POSTGRES_DSN":
			return dsn
		case "ESHU_POSTGRES_PING_TIMEOUT":
			return "150ms"
		default:
			return ""
		}
	}

	db, err := openPostgresWithConnector(
		context.Background(),
		getenv,
		attestor,
		nil,
		func(inner driver.Connector) driver.Connector {
			return boundederr.NewConnector(inner, boundederr.WithLogger(logger))
		},
		logger,
	)
	if db != nil {
		_ = db.Close()
	}
	if err == nil {
		t.Fatal("openPostgresWithConnector() error = nil, want role attestation failure")
	}
	if attestCalls.Load() == 0 {
		t.Fatal("role attestor ValidateConnect hook did not run")
	}
	var bounded *boundederr.Error
	if !errors.As(err, &bounded) {
		t.Fatalf("errors.As(*boundederr.Error) = false for err=%v", err)
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("errors.Is(err, sentinel) = false, want role attestor cause preserved via Unwrap")
	}
}

// TestOpenPostgresStaysUnwrappedForCopyFromCallers pins the boundary between
// shared OpenPostgres (which must expose *stdlib.Conn for bulk CopyFrom
// callers) and core-api's OpenBoundedPostgres (which wraps connections with
// boundederr).
func TestOpenPostgresStaysUnwrappedForCopyFromCallers(t *testing.T) {
	t.Parallel()

	dsn, seen := startMinimalPGWireServer(t)
	getenv := func(key string) string {
		if key == "ESHU_POSTGRES_DSN" {
			return dsn
		}
		return ""
	}

	unwrappedDB, err := OpenPostgres(context.Background(), getenv)
	if err != nil {
		t.Fatalf("OpenPostgres() error = %v", err)
	}
	t.Cleanup(func() { _ = unwrappedDB.Close() })

	unwrappedConn, err := unwrappedDB.Conn(context.Background())
	if err != nil {
		t.Fatalf("unwrappedDB.Conn() error = %v", err)
	}
	t.Cleanup(func() { _ = unwrappedConn.Close() })

	var unwrappedIsStdlib bool
	if err := unwrappedConn.Raw(func(raw any) error {
		_, unwrappedIsStdlib = raw.(*stdlib.Conn)
		return nil
	}); err != nil {
		t.Fatalf("unwrappedConn.Raw() error = %v", err)
	}
	if !unwrappedIsStdlib {
		t.Fatal("OpenPostgres connection is not *stdlib.Conn; CopyFrom callers require an unwrapped pool")
	}

	boundedDB, err := OpenBoundedPostgres(context.Background(), getenv, nil)
	if err != nil {
		t.Fatalf("OpenBoundedPostgres() error = %v", err)
	}
	t.Cleanup(func() { _ = boundedDB.Close() })

	boundedConn, err := boundedDB.Conn(context.Background())
	if err != nil {
		t.Fatalf("boundedDB.Conn() error = %v", err)
	}
	t.Cleanup(func() { _ = boundedConn.Close() })

	var boundedIsStdlib bool
	if err := boundedConn.Raw(func(raw any) error {
		_, boundedIsStdlib = raw.(*stdlib.Conn)
		return nil
	}); err != nil {
		t.Fatalf("boundedConn.Raw() error = %v", err)
	}
	if boundedIsStdlib {
		t.Fatal("OpenBoundedPostgres connection is raw *stdlib.Conn; want boundederr-wrapped connection")
	}
	if seen.Load() < 2 {
		t.Fatalf("writer connect hook ran %d times across two pools, want >= 2", seen.Load())
	}
}
