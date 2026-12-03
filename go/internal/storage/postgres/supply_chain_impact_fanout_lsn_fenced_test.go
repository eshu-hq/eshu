// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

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

// TestSupplyChainImpactFanOutLSNFencedReadiness40001RetryNoFalseFailedMetric
// proves that a standby SQLSTATE 40001 during the supports readiness probe
// transparently retries on primary and emits zero outcome="failed" increments,
// that genuine not_ready returns without retrying primary, and that
// FindHolderScopesByKeyRange resets read state on retry (#11938).
func TestSupplyChainImpactFanOutLSNFencedReadiness40001RetryNoFalseFailedMetric(t *testing.T) {
	t.Parallel()
	conflict40001 := &pgconn.PgError{Code: "40001", Message: "canceling statement due to conflict with recovery"}

	t.Run("FindHolderScopes standby 40001 on readiness recovers with zero failed metric", func(t *testing.T) {
		t.Parallel()
		inst, reader := supportsReaderMetrics(t)
		standbyQ := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{"10000ms"}}}, // setBoundedReadTimeout
			{err: conflict40001},         // SupplyChainImpactSupportsReady fails with 40001
		}}
		primaryQ := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{"10000ms"}}},           // setBoundedReadTimeout
			supportsReadyResponse(),                // SupplyChainImpactSupportsReady -> true
			{rows: [][]any{{"force_custom_plan"}}}, // setHolderKeyRangePlanModeQuery
			{rows: [][]any{{"scope-b"}}},           // FindSupplyChainImpactHolderOpenKeyRangeQuery
		}}
		lsnReader := &fakeRetryLSNReader{queryers: []db.Queryer{standbyQ, primaryQ}}
		store := SupplyChainImpactFanOutStore{
			DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{sql.NullString{String: "0/1234", Valid: true}}}}}},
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

	t.Run("FindHolderScopes genuine not_ready does not retry primary", func(t *testing.T) {
		t.Parallel()
		inst, reader := supportsReaderMetrics(t)
		standbyQ := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{"10000ms"}}},
			{rows: [][]any{{false}}}, // not ready
		}}
		primaryQ := &fakeExecQueryer{}
		lsnReader := &fakeRetryLSNReader{queryers: []db.Queryer{standbyQ, primaryQ}}
		store := SupplyChainImpactFanOutStore{
			DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{sql.NullString{String: "0/1234", Valid: true}}}}}},
			Instruments: inst,
			LSNReader:   lsnReader,
		}
		_, err := store.FindHolderScopes(context.Background(), "scope-a", []string{"CVE-2026-11938"})
		var notReady *supplychaincore.SupplyChainImpactSupportsNotReadyError
		if !errors.As(err, &notReady) {
			t.Fatalf("err = %v, want *SupplyChainImpactSupportsNotReadyError", err)
		}
		if lsnReader.attempts != 1 {
			t.Fatalf("attempts = %d, want 1 (must not retry primary on genuine not_ready)", lsnReader.attempts)
		}
		const src = telemetry.SupplyChainImpactSupportsReaderFanoutHolders
		if got := supportsReadSeries(t, reader, src, telemetry.SupplyChainImpactSupportsReadNotReady); got != 1 {
			t.Fatalf("not_ready = %d, want 1", got)
		}
		if got := supportsReadSeries(t, reader, src, telemetry.SupplyChainImpactSupportsReadFailed); got != 0 {
			t.Fatalf("failed = %d, want 0", got)
		}
	})

	t.Run("FindHolderScopesByKeyRange standby 40001 on readiness recovers with zero failed metric", func(t *testing.T) {
		t.Parallel()
		inst, reader := supportsReaderMetrics(t)
		standbyQ := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{"10000ms"}}},
			{err: conflict40001},
		}}
		primaryQ := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{"10000ms"}}},
			supportsReadyResponse(),
			{rows: [][]any{{"force_custom_plan"}}},
			{rows: [][]any{{"scope-b"}}},
		}}
		lsnReader := &fakeRetryLSNReader{queryers: []db.Queryer{standbyQ, primaryQ}}
		store := SupplyChainImpactFanOutStore{
			DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{sql.NullString{String: "0/1234", Valid: true}}}}}},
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
		standbyQ := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{"10000ms"}}},
			supportsReadyResponse(),
			{rows: [][]any{{"force_custom_plan"}}},
			{rows: [][]any{{"scope-stale"}}}, // range 1 succeeds
			{err: conflict40001},             // range 2 fails with 40001 -> attempt 1 leaves 2 statements on read
		}}
		primaryQ := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{"10000ms"}}},
			{err: errors.New("primary readiness boom")}, // fails before running any range statement
		}}
		lsnReader := &fakeRetryLSNReader{queryers: []db.Queryer{standbyQ, primaryQ}}
		store := SupplyChainImpactFanOutStore{
			DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{sql.NullString{String: "0/1234", Valid: true}}}}}},
			Instruments: inst,
			LSNReader:   lsnReader,
		}
		ranges := []supplychaincore.HolderKeyRange{{Upper: "8"}, {}}
		read, err := store.FindHolderScopesByKeyRange(context.Background(), "scope-a", []string{"CVE-2026-11938"}, ranges)
		if err == nil || !strings.Contains(err.Error(), "primary readiness boom") {
			t.Fatalf("err = %v, want primary readiness boom", err)
		}
		if len(read.Statements) != 0 || len(read.Scopes) != 0 {
			t.Fatalf("read = %+v, want reset empty HolderKeyRangeRead when retry fails before range statements", read)
		}
		const src = telemetry.SupplyChainImpactSupportsReaderFanoutHoldersKeyRange
		if got := supportsReadSeries(t, reader, src, telemetry.SupplyChainImpactSupportsReadFailed); got != 1 {
			t.Fatalf("failed = %d, want 1 for terminal primary readiness failure", got)
		}
	})
}

func TestResolveScopeGenerationMinLSNUsesCommittedLSN(t *testing.T) {
	t.Parallel()

	t.Run("looks up generation committed_lsn by PK instead of current WAL", func(t *testing.T) {
		t.Parallel()
		dbFake := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{sql.NullString{String: "0/1A00", Valid: true}}}},
		}}
		lsn, err := resolveScopeGenerationMinLSN(context.Background(), dbFake, "scope-a", "gen-a1")
		if err != nil {
			t.Fatalf("resolveScopeGenerationMinLSN: %v", err)
		}
		if lsn != "0/1A00" {
			t.Fatalf("lsn = %q, want 0/1A00", lsn)
		}
		if len(dbFake.queries) != 1 {
			t.Fatalf("query count = %d, want 1", len(dbFake.queries))
		}
		q := dbFake.queries[0]
		if !strings.Contains(q.query, "FROM scope_generations") || !strings.Contains(q.query, "COALESCE(committed_lsn, pg_current_wal_lsn())") {
			t.Fatalf("unexpected query: %s", q.query)
		}
		if len(q.args) != 2 || q.args[0] != "gen-a1" || q.args[1] != "scope-a" {
			t.Fatalf("args = %v, want [gen-a1 scope-a]", q.args)
		}
	})

	t.Run("accepts empty scope_id for PK lookup", func(t *testing.T) {
		t.Parallel()
		dbFake := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{sql.NullString{String: "0/2B00", Valid: true}}}},
		}}
		lsn, err := resolveScopeGenerationMinLSN(context.Background(), dbFake, "", "gen-a1")
		if err != nil {
			t.Fatalf("resolveScopeGenerationMinLSN: %v", err)
		}
		if lsn != "0/2B00" {
			t.Fatalf("lsn = %q, want 0/2B00", lsn)
		}
		if len(dbFake.queries) != 1 || len(dbFake.queries[0].args) != 2 || dbFake.queries[0].args[0] != "gen-a1" || dbFake.queries[0].args[1] != "" {
			t.Fatalf("queries = %+v, want 1 PK lookup with [gen-a1 \"\"]", dbFake.queries)
		}
	})

	t.Run("falls back to pg_current_wal_lsn when generation row missing", func(t *testing.T) {
		t.Parallel()
		dbFake := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: nil}, // zero rows
			{rows: [][]any{{sql.NullString{String: "0/9F00", Valid: true}}}},
		}}
		lsn, err := resolveScopeGenerationMinLSN(context.Background(), dbFake, "scope-a", "gen-missing")
		if err != nil {
			t.Fatalf("resolveScopeGenerationMinLSN: %v", err)
		}
		if lsn != "0/9F00" {
			t.Fatalf("lsn = %q, want 0/9F00", lsn)
		}
		if len(dbFake.queries) != 2 {
			t.Fatalf("query count = %d, want 2 (PK lookup then WAL fallback)", len(dbFake.queries))
		}
		if !strings.Contains(dbFake.queries[0].query, "FROM scope_generations") {
			t.Fatalf("query[0] = %s, want scope_generations lookup", dbFake.queries[0].query)
		}
		if dbFake.queries[1].query != primaryCurrentWALLSNQuery {
			t.Fatalf("query[1] = %q, want %q", dbFake.queries[1].query, primaryCurrentWALLSNQuery)
		}
	})

	t.Run("falls back to pg_current_wal_lsn when generation_id is empty", func(t *testing.T) {
		t.Parallel()
		dbFake := &fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: [][]any{{sql.NullString{String: "0/8E00", Valid: true}}}},
		}}
		lsn, err := resolveScopeGenerationMinLSN(context.Background(), dbFake, "scope-a", "")
		if err != nil {
			t.Fatalf("resolveScopeGenerationMinLSN: %v", err)
		}
		if lsn != "0/8E00" {
			t.Fatalf("lsn = %q, want 0/8E00", lsn)
		}
		if len(dbFake.queries) != 1 || dbFake.queries[0].query != primaryCurrentWALLSNQuery {
			t.Fatalf("queries = %+v, want single pg_current_wal_lsn query", dbFake.queries)
		}
	})
}
