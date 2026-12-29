// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenancestore_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/maintenance"
)

func TestStatusRequestStoreRequestScanExecutesUpsert(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{}
	store := maintenancestore.NewStatusRequestStore(database)
	now := time.Date(2026, 4, 13, 12, 0, 0, 0, time.UTC)

	if err := store.RequestScan(context.Background(), "ingester-1", now); err != nil {
		t.Fatalf("RequestScan() error = %v, want nil", err)
	}
	if got, want := len(database.Execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(database.Execs[0].Query, "scan_request_status = 'pending'") {
		t.Fatalf("query missing pending transition: %s", database.Execs[0].Query)
	}
}

func TestStatusRequestStoreClaimScanQueryReturnsScanRequest(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 13, 12, 0, 0, 0, time.UTC)
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{"ingester-1", "running", now, now}}},
		},
	}
	store := maintenancestore.NewStatusRequestStore(database)

	result, err := store.ClaimScanRequest(context.Background(), "ingester-1", now)
	if err != nil {
		t.Fatalf("ClaimScanRequest() error = %v, want nil", err)
	}
	if got, want := result.Ingester, "ingester-1"; got != want {
		t.Fatalf("result.Ingester = %q, want %q", got, want)
	}
	if got, want := result.State, runtime.RequestStateRunning; got != want {
		t.Fatalf("result.State = %q, want %q", got, want)
	}
}

func TestStatusRequestStoreClaimScanReturnsErrorWhenNoPending(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 13, 12, 0, 0, 0, time.UTC)
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{}},
		},
	}
	store := maintenancestore.NewStatusRequestStore(database)

	_, err := store.ClaimScanRequest(context.Background(), "ingester-1", now)
	if err == nil {
		t.Fatal("ClaimScanRequest() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "no pending scan request") {
		t.Fatalf("error = %q, want 'no pending scan request'", err.Error())
	}
}

func TestStatusRequestStoreCompleteScanExecutesUpdate(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{}
	store := maintenancestore.NewStatusRequestStore(database)
	now := time.Date(2026, 4, 13, 12, 0, 0, 0, time.UTC)

	if err := store.CompleteScanRequest(context.Background(), "ingester-1", now, ""); err != nil {
		t.Fatalf("CompleteScanRequest() error = %v, want nil", err)
	}
	if got, want := len(database.Execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(database.Execs[0].Query, "scan_request_status = CASE") {
		t.Fatalf("query missing status CASE: %s", database.Execs[0].Query)
	}
}

func TestStatusRequestStoreRequestReindexReturnsMonotonicDBWatermark(t *testing.T) {
	t.Parallel()

	stored := time.Date(2026, 4, 13, 12, 0, 0, 0, time.FixedZone("EDT", -4*3600))
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{{stored}}}},
	}
	store := maintenancestore.NewStatusRequestStore(database)

	requestedAt, err := store.RequestReindex(context.Background(), "repository")
	if err != nil {
		t.Fatalf("RequestReindex() error = %v, want nil", err)
	}
	if !requestedAt.Equal(stored) || requestedAt.Location() != time.UTC {
		t.Fatalf("RequestReindex() = %v, want %v in UTC", requestedAt, stored.UTC())
	}
	if got, want := len(database.Queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	if got := len(database.Execs); got != 0 {
		t.Fatalf("exec count = %d, want 0 (the watermark must be read back)", got)
	}
	query := database.Queries[0].Query
	for _, want := range []string{
		"reindex_request_status = 'pending'",
		"GREATEST(",
		"now()",
		"RETURNING reindex_request_requested_at",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("request reindex query missing %q: %s", want, query)
		}
	}
	if got, want := len(database.Queries[0].Args), 1; got != want {
		t.Fatalf("query args = %d, want %d (the timestamp must come from the database clock)", got, want)
	}
}

func TestStatusRequestStoreRequestReindexErrorsWhenNoRowReturned(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{}}}}
	store := maintenancestore.NewStatusRequestStore(database)

	if _, err := store.RequestReindex(context.Background(), "repository"); err == nil {
		t.Fatal("RequestReindex() error = nil, want non-nil when RETURNING yields no row")
	}
}

func TestStatusRequestStoreGetScanStateReturnsIdleWhenNotFound(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{}},
		},
	}
	store := maintenancestore.NewStatusRequestStore(database)

	result, err := store.GetScanState(context.Background(), "ingester-1")
	if err != nil {
		t.Fatalf("GetScanState() error = %v, want nil", err)
	}
	if got, want := result.State, runtime.RequestStateIdle; got != want {
		t.Fatalf("result.State = %q, want %q", got, want)
	}
	if got, want := result.Ingester, "ingester-1"; got != want {
		t.Fatalf("result.Ingester = %q, want %q", got, want)
	}
}

func TestStatusRequestStoreGetReindexStateReturnsIdleWhenNotFound(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{}},
		},
	}
	store := maintenancestore.NewStatusRequestStore(database)

	result, err := store.GetReindexState(context.Background(), "ingester-1")
	if err != nil {
		t.Fatalf("GetReindexState() error = %v, want nil", err)
	}
	if got, want := result.State, runtime.RequestStateIdle; got != want {
		t.Fatalf("result.State = %q, want %q", got, want)
	}
}

func TestStatusRequestStoreRequiresDB(t *testing.T) {
	t.Parallel()

	store := maintenancestore.NewStatusRequestStore(nil)

	if err := store.RequestScan(context.Background(), "ingester-1", time.Now()); err == nil {
		t.Fatal("RequestScan() error = nil, want non-nil")
	}
	if _, err := store.RequestReindex(context.Background(), "ingester-1"); err == nil {
		t.Fatal("RequestReindex() error = nil, want non-nil")
	}
}

func TestStatusRequestStoreControlSchemaIncludesExpectedColumns(t *testing.T) {
	t.Parallel()

	// The gocritic argOrder heuristic misfires on the qualified
	// maintenancestore.ControlSchemaSQL form inside strings.Contains
	// assertions; a bare identifier of the same name passes. See
	// go/internal/query/compat_supply_chain.go for the same workaround.
	controlSchemaSQL := maintenancestore.ControlSchemaSQL
	for _, want := range []string{
		"scan_request_status",
		"scan_request_requested_at",
		"reindex_request_status",
		"reindex_request_requested_at",
		"ingester TEXT PRIMARY KEY",
	} {
		if !strings.Contains(controlSchemaSQL, want) {
			t.Fatalf("ControlSchemaSQL missing %q", want)
		}
	}
}

func TestStatusRequestStoreBootstrapDefinitionRegistered(t *testing.T) {
	t.Parallel()

	if !strings.Contains(baselineSQLForTest(), "CREATE TABLE IF NOT EXISTS runtime_ingester_control") {
		t.Fatal("baseline SQL missing runtime_ingester_control table")
	}
}

// wrappingStoreRows is a db.Rows stand-in whose iteration and scan failures
// are staged per call, so the status-request error paths can assert the
// wrapped chain. fake.Rows always reports a nil iteration error, which
// leaves the rows.Err branches unreachable; this fake stages one.
type wrappingStoreRows struct {
	rows    [][]any
	index   int
	scanErr error
	iterErr error
}

func (r *wrappingStoreRows) Next() bool { return r.index < len(r.rows) }

func (r *wrappingStoreRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if r.index >= len(r.rows) {
		return errors.New("wrappingStoreRows: Scan without row")
	}
	row := r.rows[r.index]
	if len(dest) != len(row) {
		return fmt.Errorf("wrappingStoreRows: scan destination count = %d, want %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return fmt.Errorf("wrappingStoreRows: row[%d] type = %T, want string", i, row[i])
			}
			*target = value
		case *time.Time:
			value, ok := row[i].(time.Time)
			if !ok {
				return fmt.Errorf("wrappingStoreRows: row[%d] type = %T, want time.Time", i, row[i])
			}
			*target = value
		default:
			return fmt.Errorf("wrappingStoreRows: unsupported scan target %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *wrappingStoreRows) Err() error { return r.iterErr }

func (r *wrappingStoreRows) Close() error { return nil }

// wrappingStoreQueryer answers one QueryContext call with either a staged
// error or staged rows, so each failing branch of the status-request store
// can assert errors.Is against the staged cause.
type wrappingStoreQueryer struct {
	queryErr error
	rows     db.Rows
}

func (q *wrappingStoreQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fake.Result{}, nil
}

func (q *wrappingStoreQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if q.queryErr != nil {
		return nil, q.queryErr
	}
	return q.rows, nil
}

// TestStatusRequestStoreClaimScanRequestWrapsErrorChain pins %w wrapping on
// every ClaimScanRequest failure: a caller matching on the query,
// iteration, or scan error with errors.Is must see the driver cause. It
// kills the three ClaimScanRequest errwrap mutants (:131/:137/:145).
func TestStatusRequestStoreClaimScanRequestWrapsErrorChain(t *testing.T) {
	t.Parallel()

	boom := errors.New("claim scan boom")
	now := time.Date(2026, 4, 13, 12, 0, 0, 0, time.UTC)
	t.Run("query", func(t *testing.T) {
		t.Parallel()
		store := maintenancestore.NewStatusRequestStore(&wrappingStoreQueryer{queryErr: boom})
		_, err := store.ClaimScanRequest(context.Background(), "ingester-1", now)
		if !errors.Is(err, boom) {
			t.Fatalf("query error = %v, want it to wrap %v", err, boom)
		}
	})
	t.Run("iteration", func(t *testing.T) {
		t.Parallel()
		store := maintenancestore.NewStatusRequestStore(&wrappingStoreQueryer{rows: &wrappingStoreRows{iterErr: boom}})
		_, err := store.ClaimScanRequest(context.Background(), "ingester-1", now)
		if !errors.Is(err, boom) {
			t.Fatalf("iteration error = %v, want it to wrap %v", err, boom)
		}
	})
	t.Run("scan", func(t *testing.T) {
		t.Parallel()
		rows := &wrappingStoreRows{rows: [][]any{{"ingester-1"}}, scanErr: boom}
		store := maintenancestore.NewStatusRequestStore(&wrappingStoreQueryer{rows: rows})
		_, err := store.ClaimScanRequest(context.Background(), "ingester-1", now)
		if !errors.Is(err, boom) {
			t.Fatalf("scan error = %v, want it to wrap %v", err, boom)
		}
	})
}

// TestStatusRequestStoreGetScanStateWrapsErrorChain pins %w wrapping on
// every GetScanState failure. It kills the three GetScanState errwrap
// mutants (:197/:203/:211).
func TestStatusRequestStoreGetScanStateWrapsErrorChain(t *testing.T) {
	t.Parallel()

	boom := errors.New("scan state boom")
	t.Run("query", func(t *testing.T) {
		t.Parallel()
		store := maintenancestore.NewStatusRequestStore(&wrappingStoreQueryer{queryErr: boom})
		_, err := store.GetScanState(context.Background(), "ingester-1")
		if !errors.Is(err, boom) {
			t.Fatalf("query error = %v, want it to wrap %v", err, boom)
		}
	})
	t.Run("iteration", func(t *testing.T) {
		t.Parallel()
		store := maintenancestore.NewStatusRequestStore(&wrappingStoreQueryer{rows: &wrappingStoreRows{iterErr: boom}})
		_, err := store.GetScanState(context.Background(), "ingester-1")
		if !errors.Is(err, boom) {
			t.Fatalf("iteration error = %v, want it to wrap %v", err, boom)
		}
	})
	t.Run("scan", func(t *testing.T) {
		t.Parallel()
		rows := &wrappingStoreRows{rows: [][]any{{"ingester-1"}}, scanErr: boom}
		store := maintenancestore.NewStatusRequestStore(&wrappingStoreQueryer{rows: rows})
		_, err := store.GetScanState(context.Background(), "ingester-1")
		if !errors.Is(err, boom) {
			t.Fatalf("scan error = %v, want it to wrap %v", err, boom)
		}
	})
}

// TestStatusRequestStoreGetReindexStateWrapsErrorChain pins %w wrapping on
// every GetReindexState failure. It kills the three GetReindexState errwrap
// mutants (:224/:230/:238).
func TestStatusRequestStoreGetReindexStateWrapsErrorChain(t *testing.T) {
	t.Parallel()

	boom := errors.New("reindex state boom")
	t.Run("query", func(t *testing.T) {
		t.Parallel()
		store := maintenancestore.NewStatusRequestStore(&wrappingStoreQueryer{queryErr: boom})
		_, err := store.GetReindexState(context.Background(), "ingester-1")
		if !errors.Is(err, boom) {
			t.Fatalf("query error = %v, want it to wrap %v", err, boom)
		}
	})
	t.Run("iteration", func(t *testing.T) {
		t.Parallel()
		store := maintenancestore.NewStatusRequestStore(&wrappingStoreQueryer{rows: &wrappingStoreRows{iterErr: boom}})
		_, err := store.GetReindexState(context.Background(), "ingester-1")
		if !errors.Is(err, boom) {
			t.Fatalf("iteration error = %v, want it to wrap %v", err, boom)
		}
	})
	t.Run("scan", func(t *testing.T) {
		t.Parallel()
		rows := &wrappingStoreRows{rows: [][]any{{"ingester-1"}}, scanErr: boom}
		store := maintenancestore.NewStatusRequestStore(&wrappingStoreQueryer{rows: rows})
		_, err := store.GetReindexState(context.Background(), "ingester-1")
		if !errors.Is(err, boom) {
			t.Fatalf("scan error = %v, want it to wrap %v", err, boom)
		}
	})
}

// baselineSQLForTest returns the joined v1 baseline SQL (001+002+003).
// Wave 2A squash: tests that asserted on a single pre-squash migration
// file now assert on the final baseline shape instead.
func baselineSQLForTest() string {
	var sb strings.Builder
	for _, def := range postgres.BootstrapDefinitions() {
		sb.WriteString(def.SQL)
		sb.WriteByte('\n')
	}
	return sb.String()
}
