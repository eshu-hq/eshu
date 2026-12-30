// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fakeRetryLSNReader struct {
	attempts int
	queryers []db.Queryer
}

func (r *fakeRetryLSNReader) ReadAtOrAfterLSN(ctx context.Context, _ string, fn func(context.Context, db.Queryer) error) error {
	for i, q := range r.queryers {
		r.attempts++
		err := fn(ctx, q)
		if err == nil {
			return nil
		}
		if i == len(r.queryers)-1 {
			return err
		}
	}
	return nil
}

// TestSupplyChainImpactFanOutLSNFenced40001RetryNoFalseFailedMetric proves
// that a standby SQLSTATE 40001 during an LSN-fenced holder read transparently
// retries on primary and emits zero outcome="failed" increments, and that
// FindHolderScopesByKeyRange resets read state on retry (#11938). The 40001
// lands on the plan-mode statement: since #12921 there is no readiness probe
// ahead of it.
func TestSupplyChainImpactFanOutLSNFenced40001RetryNoFalseFailedMetric(t *testing.T) {
	t.Parallel()
	conflict40001 := &pgconn.PgError{Code: "40001", Message: "canceling statement due to conflict with recovery"}

	t.Run("FindHolderScopes standby 40001 recovers with zero failed metric", func(t *testing.T) {
		t.Parallel()
		inst, reader := supportsReaderMetrics(t)
		standbyQ := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{"10000ms"}}}, // setBoundedReadTimeout
			{FailWith: conflict40001},    // plan_cache_mode fails with 40001
		}}
		primaryQ := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{"10000ms"}}},           // setBoundedReadTimeout
			{Data: [][]any{{"force_custom_plan"}}}, // SetHolderKeyRangePlanModeQuery
			{Data: [][]any{{"scope-b"}}},           // FindSupplyChainImpactHolderOpenKeyRangeQuery
		}}
		lsnReader := &fakeRetryLSNReader{queryers: []db.Queryer{standbyQ, primaryQ}}
		store := SupplyChainImpactFanOutStore{
			DB:          &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{sql.NullString{String: "0/1234", Valid: true}}}}}},
			Instruments: inst,
			LSNReader:   lsnReader,
		}
		scopes, err := store.FindHolderScopes(context.Background(), "scope-a", []string{"CVE-2026-11938"})
		if err != nil {
			t.Fatalf("FindHolderScopes() error = %v, want nil", err)
		}
		if !slices.Equal(scopes, []string{"scope-b"}) {
			t.Fatalf("scopes = %v, want [scope-b]", scopes)
		}
		if lsnReader.attempts != 2 {
			t.Fatalf("attempts = %d, want 2", lsnReader.attempts)
		}
		const src = telemetry.SupplyChainImpactSupportsReaderFanoutHolders
		if got := supportsReadSeries(t, reader, src, telemetry.SupplyChainImpactSupportsReadFailed); got != 0 {
			t.Fatalf("failed = %d, want 0 after recovered standby 40001", got)
		}
		if got := supportsReadSeries(t, reader, src, telemetry.SupplyChainImpactSupportsReadNotReady); got != 0 {
			t.Fatalf("not_ready = %d, want 0", got)
		}
		if got := supportsReadSeries(t, reader, src, telemetry.SupplyChainImpactSupportsReadServed); got != 1 {
			t.Fatalf("served = %d, want 1", got)
		}
	})

	t.Run("FindHolderScopesByKeyRange standby 40001 recovers with zero failed metric", func(t *testing.T) {
		t.Parallel()
		inst, reader := supportsReaderMetrics(t)
		standbyQ := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{"10000ms"}}},
			{FailWith: conflict40001},
		}}
		primaryQ := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{"10000ms"}}},
			{Data: [][]any{{"force_custom_plan"}}},
			{Data: [][]any{{"scope-b"}}},
		}}
		lsnReader := &fakeRetryLSNReader{queryers: []db.Queryer{standbyQ, primaryQ}}
		store := SupplyChainImpactFanOutStore{
			DB:          &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{sql.NullString{String: "0/1234", Valid: true}}}}}},
			Instruments: inst,
			LSNReader:   lsnReader,
		}
		read, err := store.FindHolderScopesByKeyRange(context.Background(), "scope-a", []string{"CVE-2026-11938"}, []supplychaincore.HolderKeyRange{{}})
		if err != nil {
			t.Fatalf("FindHolderScopesByKeyRange() error = %v, want nil", err)
		}
		if !slices.Equal(read.Scopes, []string{"scope-b"}) || len(read.Statements) != 1 {
			t.Fatalf("read = %+v, want scopes=[scope-b] and 1 statement", read)
		}
		const src = telemetry.SupplyChainImpactSupportsReaderFanoutHoldersKeyRange
		if got := supportsReadSeries(t, reader, src, telemetry.SupplyChainImpactSupportsReadFailed); got != 0 {
			t.Fatalf("failed = %d, want 0 after recovered standby 40001", got)
		}
		if got := supportsReadSeries(t, reader, src, telemetry.SupplyChainImpactSupportsReadServed); got != 1 {
			t.Fatalf("served = %d, want 1", got)
		}
	})

	t.Run("FindHolderScopesByKeyRange resets read statements on retry", func(t *testing.T) {
		t.Parallel()
		inst, reader := supportsReaderMetrics(t)
		standbyQ := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{"10000ms"}}},
			{Data: [][]any{{"force_custom_plan"}}},
			{Data: [][]any{{"scope-stale"}}}, // range 1 succeeds
			{FailWith: conflict40001},        // range 2 fails with 40001 -> attempt 1 leaves 2 statements on read
		}}
		primaryQ := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{"10000ms"}}},
			{FailWith: errors.New("primary boom")}, // fails before running any range statement
		}}
		lsnReader := &fakeRetryLSNReader{queryers: []db.Queryer{standbyQ, primaryQ}}
		store := SupplyChainImpactFanOutStore{
			DB:          &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{sql.NullString{String: "0/1234", Valid: true}}}}}},
			Instruments: inst,
			LSNReader:   lsnReader,
		}
		ranges := []supplychaincore.HolderKeyRange{{Upper: "8"}, {}}
		read, err := store.FindHolderScopesByKeyRange(context.Background(), "scope-a", []string{"CVE-2026-11938"}, ranges)
		if err == nil || !strings.Contains(err.Error(), "primary boom") {
			t.Fatalf("err = %v, want primary boom", err)
		}
		if len(read.Statements) != 0 || len(read.Scopes) != 0 {
			t.Fatalf("read = %+v, want reset empty HolderKeyRangeRead when retry fails before range statements", read)
		}
		const src = telemetry.SupplyChainImpactSupportsReaderFanoutHoldersKeyRange
		if got := supportsReadSeries(t, reader, src, telemetry.SupplyChainImpactSupportsReadFailed); got != 0 {
			t.Fatalf("failed = %d, want 0: a holder statement error records nothing on the supports reads counter", got)
		}
	})
}

func TestResolveScopeGenerationMinLSNUsesCommittedLSN(t *testing.T) {
	t.Parallel()

	t.Run("looks up generation committed_lsn by PK instead of current WAL", func(t *testing.T) {
		t.Parallel()
		dbFake := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{sql.NullString{String: "0/1A00", Valid: true}}}},
		}}
		lsn, err := pgshared.ResolveScopeGenerationCommittedLSN(context.Background(), dbFake, "scope-a", "gen-a1")
		if err != nil {
			t.Fatalf("resolveScopeGenerationMinLSN: %v", err)
		}
		if lsn != "0/1A00" {
			t.Fatalf("lsn = %q, want 0/1A00", lsn)
		}
		if len(dbFake.Queries) != 1 {
			t.Fatalf("query count = %d, want 1", len(dbFake.Queries))
		}
		q := dbFake.Queries[0]
		if !strings.Contains(q.Query, "FROM scope_generations") || !strings.Contains(q.Query, "COALESCE(committed_lsn, pg_current_wal_lsn())") {
			t.Fatalf("unexpected query: %s", q.Query)
		}
		if len(q.Args) != 2 || q.Args[0] != "gen-a1" || q.Args[1] != "scope-a" {
			t.Fatalf("args = %v, want [gen-a1 scope-a]", q.Args)
		}
	})

	t.Run("accepts empty scope_id for PK lookup", func(t *testing.T) {
		t.Parallel()
		dbFake := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{sql.NullString{String: "0/2B00", Valid: true}}}},
		}}
		lsn, err := pgshared.ResolveScopeGenerationCommittedLSN(context.Background(), dbFake, "", "gen-a1")
		if err != nil {
			t.Fatalf("resolveScopeGenerationMinLSN: %v", err)
		}
		if lsn != "0/2B00" {
			t.Fatalf("lsn = %q, want 0/2B00", lsn)
		}
		if len(dbFake.Queries) != 1 || len(dbFake.Queries[0].Args) != 2 || dbFake.Queries[0].Args[0] != "gen-a1" || dbFake.Queries[0].Args[1] != "" {
			t.Fatalf("queries = %+v, want 1 PK lookup with [gen-a1 \"\"]", dbFake.Queries)
		}
	})

	t.Run("falls back to pg_current_wal_lsn when generation row missing", func(t *testing.T) {
		t.Parallel()
		dbFake := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: nil}, // zero rows
			{Data: [][]any{{sql.NullString{String: "0/9F00", Valid: true}}}},
		}}
		lsn, err := pgshared.ResolveScopeGenerationCommittedLSN(context.Background(), dbFake, "scope-a", "gen-missing")
		if err != nil {
			t.Fatalf("resolveScopeGenerationMinLSN: %v", err)
		}
		if lsn != "0/9F00" {
			t.Fatalf("lsn = %q, want 0/9F00", lsn)
		}
		if len(dbFake.Queries) != 2 {
			t.Fatalf("query count = %d, want 2 (PK lookup then WAL fallback)", len(dbFake.Queries))
		}
		if !strings.Contains(dbFake.Queries[0].Query, "FROM scope_generations") {
			t.Fatalf("query[0] = %s, want scope_generations lookup", dbFake.Queries[0].Query)
		}
		if dbFake.Queries[1].Query != pgshared.PrimaryCurrentWALLSNQuery {
			t.Fatalf("query[1] = %q, want %q", dbFake.Queries[1].Query, pgshared.PrimaryCurrentWALLSNQuery)
		}
	})

	t.Run("falls back to pg_current_wal_lsn when generation_id is empty", func(t *testing.T) {
		t.Parallel()
		dbFake := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{sql.NullString{String: "0/8E00", Valid: true}}}},
		}}
		lsn, err := pgshared.ResolveScopeGenerationCommittedLSN(context.Background(), dbFake, "scope-a", "")
		if err != nil {
			t.Fatalf("resolveScopeGenerationMinLSN: %v", err)
		}
		if lsn != "0/8E00" {
			t.Fatalf("lsn = %q, want 0/8E00", lsn)
		}
		if len(dbFake.Queries) != 1 || dbFake.Queries[0].Query != pgshared.PrimaryCurrentWALLSNQuery {
			t.Fatalf("queries = %+v, want single pg_current_wal_lsn query", dbFake.Queries)
		}
	})
}
