// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

type observed struct {
	mu   sync.Mutex
	seen map[Stage]map[Outcome]int
}

func TestAccessRoleAttestorsCoverNewPhysicalConnections(t *testing.T) {
	dsn := os.Getenv("ESHU_READER_TEST_WRITER_DSN")
	if dsn == "" {
		t.Skip("owned disposable PostgreSQL fixture not configured")
	}
	cfg, err := LoadConfig(func(key string) string {
		if key == "ESHU_POSTGRES_DSN" {
			return dsn
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	var writerChecks, readerChecks atomic.Int32
	cfg.WriterRoleAttestor = func(_ context.Context, _ *pgconn.PgConn) error {
		writerChecks.Add(1)
		return nil
	}
	cfg.ReaderRoleAttestor = func(_ context.Context, _ *pgconn.PgConn) error {
		readerChecks.Add(1)
		return nil
	}
	access, err := Open(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = access.Close() }()
	if writerChecks.Load() < 2 || readerChecks.Load() < 1 {
		t.Fatalf("startup checks writer=%d reader=%d, want bootstrap and both pools", writerChecks.Load(), readerChecks.Load())
	}
	access.writer.SetMaxIdleConns(0)
	access.reader.SetMaxIdleConns(0)
	for range 2 {
		if err := access.writer.PingContext(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := access.reader.PingContext(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if writerChecks.Load() < 4 || readerChecks.Load() < 3 {
		t.Fatalf("new physical connections unchecked: writer=%d reader=%d", writerChecks.Load(), readerChecks.Load())
	}
}

func TestAccessRoleAttestorRefusalFailsClosed(t *testing.T) {
	dsn := os.Getenv("ESHU_READER_TEST_WRITER_DSN")
	if dsn == "" {
		t.Skip("owned disposable PostgreSQL fixture not configured")
	}
	cfg, err := LoadConfig(func(key string) string {
		if key == "ESHU_POSTGRES_DSN" {
			return dsn
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.WriterRoleAttestor = func(_ context.Context, _ *pgconn.PgConn) error {
		return errors.New("writer role refused")
	}
	if access, err := Open(context.Background(), cfg, nil); err == nil {
		_ = access.Close()
		t.Fatal("refused writer role reached a usable pool")
	}
}

func (o *observed) Observe(_ string, stage Stage, outcome Outcome, _ time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.seen[stage] == nil {
		o.seen[stage] = map[Outcome]int{}
	}
	o.seen[stage][outcome]++
}

func testAccess(t *testing.T, reader string, readMax ...int) *Access {
	t.Helper()
	writer := os.Getenv("ESHU_READER_TEST_WRITER_DSN")
	if writer == "" {
		t.Skip("owned disposable PostgreSQL fixture not configured")
	}
	cfg, err := LoadConfig(func(key string) string {
		switch key {
		case "ESHU_POSTGRES_DSN":
			return writer
		case "ESHU_POSTGRES_READ_DSN":
			return reader
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(readMax) > 0 {
		cfg.ReadMaxOpenConns = readMax[0]
		if cfg.ReadMaxIdleConns > cfg.ReadMaxOpenConns {
			cfg.ReadMaxIdleConns = cfg.ReadMaxOpenConns
		}
	}
	cfg.ReplayTimeout = 500 * time.Millisecond
	declareFixtureSnapshotExport(t, &cfg)
	access, err := Open(context.Background(), cfg, &observed{seen: map[Stage]map[Outcome]int{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := access.Close(); err != nil {
			t.Error(err)
		}
	})
	return access
}

func TestAccessSamePrimaryReaderReadOnly(t *testing.T) {
	access := testAccess(t, "")
	ctx := context.Background()
	if err := access.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := access.reader.ExecContext(ctx, "CREATE TABLE eshu_reader_forbidden(id integer)"); err == nil {
		t.Fatal("same-primary reader accepted write")
	}
	access.reader.SetConnMaxLifetime(time.Nanosecond)
	if _, err := access.reader.ExecContext(ctx, "CREATE TABLE eshu_reader_forbidden(id integer)"); err == nil {
		t.Fatal("reconnected reader accepted write")
	}
}

func TestAccessStreamingRoleFailsClosed(t *testing.T) {
	reader := os.Getenv("ESHU_READER_TEST_READER_DSN")
	if reader == "" {
		t.Skip("owned streaming reader fixture not configured")
	}
	writer := os.Getenv("ESHU_READER_TEST_WRITER_DSN")
	cfg, err := LoadConfig(func(key string) string {
		switch key {
		case "ESHU_POSTGRES_DSN":
			return writer
		case "ESHU_POSTGRES_READ_DSN":
			return writer + "&application_name=wrong-role"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := Open(context.Background(), cfg, nil)
	if err == nil {
		_ = wrong.Close()
		t.Fatal("writer mislabeled reader was accepted")
	}
	if !strings.Contains(err.Error(), "PostgreSQL reader unavailable") || strings.Contains(err.Error(), "hot standby") {
		t.Fatalf("wrong role error was not public-safe: %v", err)
	}
}

func TestPhysicalHelpersAndValidators(t *testing.T) {
	t.Parallel()

	if n, err := parseServerVersionNum("180007"); err != nil || n != 180007 {
		t.Fatalf("parseServerVersionNum(180007) = %d, %v", n, err)
	}
	for _, bad := range []string{"", "0", "-1", "18.7"} {
		if _, err := parseServerVersionNum(bad); err == nil {
			t.Fatalf("parseServerVersionNum(%q) accepted invalid input", bad)
		}
	}

	okFn := func(context.Context, *pgconn.PgConn) error { return nil }
	errA := errors.New("first")
	errB := errors.New("second")
	failA := func(context.Context, *pgconn.PgConn) error { return errA }
	failB := func(context.Context, *pgconn.PgConn) error { return errB }

	if validateThenValidate(nil, okFn) == nil || validateThenValidate(okFn, nil) == nil {
		t.Fatal("validateThenValidate dropped non-nil validator")
	}
	if err := validateThenValidate(okFn, okFn)(t.Context(), nil); err != nil {
		t.Fatalf("validateThenValidate(ok, ok) = %v", err)
	}
	if err := validateThenValidate(failA, okFn)(t.Context(), nil); !errors.Is(err, errA) {
		t.Fatalf("validateThenValidate(failA, ok) = %v, want errA", err)
	}
	if err := validateThenValidate(okFn, failB)(t.Context(), nil); !errors.Is(err, errB) {
		t.Fatalf("validateThenValidate(ok, failB) = %v, want errB", err)
	}

	if attestThenValidate(nil, okFn) == nil || attestThenValidate(okFn, nil) == nil {
		t.Fatal("attestThenValidate dropped non-nil validator")
	}
	if err := attestThenValidate(okFn, okFn)(t.Context(), nil); err != nil {
		t.Fatalf("attestThenValidate(ok, ok) = %v", err)
	}
	if err := attestThenValidate(failA, okFn)(t.Context(), nil); !errors.Is(err, errA) {
		t.Fatalf("attestThenValidate(failA, ok) = %v, want errA", err)
	}
	if err := attestThenValidate(okFn, failB)(t.Context(), nil); !errors.Is(err, errB) {
		t.Fatalf("attestThenValidate(ok, failB) = %v, want errB", err)
	}

	if err := (&Access{}).attestReaderMember(t.Context(), nil); err != nil {
		t.Fatalf("nil attestor attestReaderMember = %v", err)
	}
}

func TestLoadConfigRedactsMalformedEndpoint(t *testing.T) {
	for _, bad := range []string{"postgres://secret:password@%", "host=oops password=secret badarg"} {
		_, err := LoadConfig(func(key string) string {
			if key == "ESHU_POSTGRES_DSN" {
				return bad
			}
			return ""
		})
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "password") {
			t.Fatalf("parse error = %v", err)
		}
	}
}

func TestOpenRejectsInconsistentSamePrimaryBeforeDial(t *testing.T) {
	cfg := Config{
		WriterDSN: "postgres://user:secret@writer/db", ReadDSN: "postgres://user:secret@reader/db", SamePrimary: true,
		WriterMaxOpenConns: 15, ReadMaxOpenConns: 15, WriterMaxIdleConns: 5, ReadMaxIdleConns: 5, PingTimeout: time.Second, ReplayTimeout: time.Second,
	}
	_, err := Open(context.Background(), cfg, nil)
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("Open error = %v", err)
	}
}

func TestOpenRejectsFleetIdleBelowSnapshotWidthBeforeDial(t *testing.T) {
	cfg := Config{
		WriterDSN: "postgres://user:secret@127.0.0.1:1/db?sslmode=disable",
		ReadDSN:   "postgres://user:secret@127.0.0.1:2/db?sslmode=disable",
		ReadMembers: []ReaderMember{
			{ID: "a", Host: "reader-a", Port: 5432},
			{ID: "b", Host: "reader-b", Port: 5432},
		},
		WriterMaxOpenConns: 8, ReadMaxOpenConns: 8,
		WriterMaxIdleConns: 3, ReadMaxIdleConns: 7,
		PingTimeout: time.Second, ReplayTimeout: time.Second,
	}
	_, err := Open(context.Background(), cfg, nil)
	if err == nil || !strings.Contains(err.Error(), "invalid physical reader member configuration") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("Open error = %v, want fleet idle validation before dial without credentials", err)
	}
}

func TestAccessExpectedSystemIDAndCandidateFallback(t *testing.T) {
	writerCandidates := os.Getenv("ESHU_READER_TEST_WRITER_CANDIDATES_DSN")
	readerCandidates := os.Getenv("ESHU_READER_TEST_READ_CANDIDATES_DSN")
	if writerCandidates == "" || readerCandidates == "" {
		t.Skip("owned writer and reader candidate DSNs not configured")
	}
	cfg, err := LoadConfig(func(key string) string {
		switch key {
		case "ESHU_POSTGRES_DSN":
			return writerCandidates
		case "ESHU_POSTGRES_READ_DSN":
			return readerCandidates
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	expectedID := os.Getenv("ESHU_READER_TEST_EXPECTED_SYSTEM_ID")
	if expectedID == "" {
		t.Skip("independently supplied expected system ID required")
	}
	wrongID := "0"
	if expectedID == wrongID {
		wrongID = "1"
	}
	cfg.ExpectedSystemID = wrongID
	if access, err := Open(context.Background(), cfg, nil); err == nil {
		_ = access.Close()
		t.Fatal("wrong expected system accepted")
	}
	cfg.ExpectedSystemID = expectedID
	access, err := Open(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer access.Close()
	if got := access.writer.Stats().MaxOpenConnections + access.reader.Stats().MaxOpenConnections; got != 30 {
		t.Fatalf("candidate pools cap=%d", got)
	}
	if err := access.Ping(context.Background()); err != nil {
		t.Fatalf("candidate ping err=%v", err)
	}
}
