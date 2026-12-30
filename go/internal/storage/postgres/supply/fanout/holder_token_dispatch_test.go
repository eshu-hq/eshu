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
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestFindHolderScopesUsesOpenTokenQueryUnderByteLimit proves #11974:
// FindHolderScopes routes lookup sets whose ids are all <= 1,024 bytes through
// FindSupplyChainImpactHolderOpenKeyRangeQuery with all 17 foreign-member
// token buckets under force_custom_plan (avoiding the members_idx heap scan),
// and falls back to FindSupplyChainImpactHoldersQuery only when an id exceeds
// HolderMemberTokenMaxBytes — on both the primary and LSNReader paths.
func TestFindHolderScopesUsesOpenTokenQueryUnderByteLimit(t *testing.T) {
	t.Parallel()

	shortIDs := []string{"CVE-2026-1001", "GHSA-aaaa-bbbb-cccc"}
	boundaryIDs := []string{strings.Repeat("a", HolderMemberTokenMaxBytes)}
	longIDs := []string{"CVE-2026-1001", strings.Repeat("a", HolderMemberTokenMaxBytes+1)}

	t.Run("primary short ids use open token query with all 17 buckets", func(t *testing.T) {
		t.Parallel()
		for _, ids := range [][]string{shortIDs, boundaryIDs} {
			fake := &fake.ExecQueryer{QueryResponses: []fake.Rows{
				{},                                     // statement_timeout
				{Data: [][]any{{"force_custom_plan"}}}, // plan_cache_mode
				{Data: [][]any{{"scope-a"}, {"scope-b"}}},
			}}
			store := SupplyChainImpactFanOutStore{
				Beginner: massProbeBeginner{massProbeTx{fake}},
				DB:       fake,
			}
			got, err := store.FindHolderScopes(context.Background(), "own", ids)
			if err != nil {
				t.Fatalf("FindHolderScopes() error = %v", err)
			}
			if !slices.Equal(got, []string{"scope-a", "scope-b"}) {
				t.Fatalf("FindHolderScopes() = %v, want [scope-a scope-b]", got)
			}
			if len(fake.Queries) != 3 {
				t.Fatalf("ran %d queries, want 3 (timeout, plan_mode, open token query)", len(fake.Queries))
			}
			if fake.Queries[1].Query != SetHolderKeyRangePlanModeQuery || len(fake.Queries[1].Args) != 1 || fake.Queries[1].Args[0] != HolderKeyRangePlanCacheMode {
				t.Fatalf("query[1] = %q args=%v, want %q [%s]", fake.Queries[1].Query, fake.Queries[1].Args, SetHolderKeyRangePlanModeQuery, HolderKeyRangePlanCacheMode)
			}
			if fake.Queries[2].Query != FindSupplyChainImpactHolderOpenKeyRangeQuery {
				t.Fatalf("query[3] != FindSupplyChainImpactHolderOpenKeyRangeQuery")
			}
			wantTokens := HolderMemberTokens(ids, 0, 1)
			if len(wantTokens) != 17*len(ids) {
				t.Fatalf("expected 17 buckets per id, got %d tokens", len(wantTokens))
			}
			if len(fake.Queries[2].Args) != 3 {
				t.Fatalf("open token query args len = %d, want 3 (lookupIDs, ownScopeID, tokens)", len(fake.Queries[2].Args))
			}
			gotIDs, _ := fake.Queries[2].Args[0].([]string)
			gotOwn, _ := fake.Queries[2].Args[1].(string)
			gotTokens, _ := fake.Queries[2].Args[2].([]string)
			if !slices.Equal(gotIDs, ids) || gotOwn != "own" || !slices.Equal(gotTokens, wantTokens) {
				t.Fatalf("open token query args = (%v, %q, len=%d), want (%v, %q, len=%d)", gotIDs, gotOwn, len(gotTokens), ids, "own", len(wantTokens))
			}
		}
	})

	t.Run("primary long id falls back to FindSupplyChainImpactHoldersQuery", func(t *testing.T) {
		t.Parallel()
		fake := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{},                           // statement_timeout
			{Data: [][]any{{"scope-a"}}}, // FindSupplyChainImpactHoldersQuery
		}}
		store := SupplyChainImpactFanOutStore{
			Beginner: massProbeBeginner{massProbeTx{fake}},
			DB:       fake,
		}
		got, err := store.FindHolderScopes(context.Background(), "own", longIDs)
		if err != nil {
			t.Fatalf("FindHolderScopes(long) error = %v", err)
		}
		if !slices.Equal(got, []string{"scope-a"}) {
			t.Fatalf("FindHolderScopes(long) = %v, want [scope-a]", got)
		}
		if len(fake.Queries) != 2 {
			t.Fatalf("ran %d queries, want 2 (timeout, fallback holders query)", len(fake.Queries))
		}
		if fake.Queries[1].Query != FindSupplyChainImpactHoldersQuery {
			t.Fatalf("query[2] != FindSupplyChainImpactHoldersQuery for >1024B lookup")
		}
	})

	t.Run("LSNReader short ids use open token query with all 17 buckets", func(t *testing.T) {
		t.Parallel()
		inst, reader := supportsReaderMetrics(t)
		standbyQ := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{"10000ms"}}},           // setBoundedReadTimeout
			{Data: [][]any{{"force_custom_plan"}}}, // SetHolderKeyRangePlanModeQuery
			{Data: [][]any{{"scope-s"}}},           // FindSupplyChainImpactHolderOpenKeyRangeQuery
		}}
		lsnReader := &fakeRetryLSNReader{queryers: []db.Queryer{standbyQ}}
		store := SupplyChainImpactFanOutStore{
			DB:          &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{sql.NullString{String: "0/1234", Valid: true}}}}}},
			Instruments: inst,
			LSNReader:   lsnReader,
		}
		got, err := store.FindHolderScopes(context.Background(), "own", shortIDs)
		if err != nil {
			t.Fatalf("FindHolderScopes(LSNReader) error = %v", err)
		}
		if !slices.Equal(got, []string{"scope-s"}) {
			t.Fatalf("FindHolderScopes(LSNReader) = %v, want [scope-s]", got)
		}
		if len(standbyQ.Queries) != 3 {
			t.Fatalf("standby ran %d queries, want 3", len(standbyQ.Queries))
		}
		if standbyQ.Queries[1].Query != SetHolderKeyRangePlanModeQuery || standbyQ.Queries[1].Args[0] != HolderKeyRangePlanCacheMode {
			t.Fatalf("standby query[1] = %q args=%v, want plan_cache_mode=%s", standbyQ.Queries[1].Query, standbyQ.Queries[1].Args, HolderKeyRangePlanCacheMode)
		}
		if standbyQ.Queries[2].Query != FindSupplyChainImpactHolderOpenKeyRangeQuery {
			t.Fatalf("standby query[3] != FindSupplyChainImpactHolderOpenKeyRangeQuery")
		}
		gotTokens, _ := standbyQ.Queries[2].Args[2].([]string)
		if wantTokens := HolderMemberTokens(shortIDs, 0, 1); !slices.Equal(gotTokens, wantTokens) {
			t.Fatalf("standby tokens len = %d, want %d", len(gotTokens), len(wantTokens))
		}
		if served := supportsReadSeries(t, reader, telemetry.SupplyChainImpactSupportsReaderFanoutHolders, telemetry.SupplyChainImpactSupportsReadServed); served != 1 {
			t.Fatalf("served = %d, want 1", served)
		}
	})

	t.Run("LSNReader long id falls back to FindSupplyChainImpactHoldersQuery", func(t *testing.T) {
		t.Parallel()
		standbyQ := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{"10000ms"}}},
			{Data: [][]any{{"scope-l"}}},
		}}
		lsnReader := &fakeRetryLSNReader{queryers: []db.Queryer{standbyQ}}
		store := SupplyChainImpactFanOutStore{
			DB:        &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{sql.NullString{String: "0/1234", Valid: true}}}}}},
			LSNReader: lsnReader,
		}
		got, err := store.FindHolderScopes(context.Background(), "own", longIDs)
		if err != nil {
			t.Fatalf("FindHolderScopes(LSNReader, long) error = %v", err)
		}
		if !slices.Equal(got, []string{"scope-l"}) {
			t.Fatalf("got = %v, want [scope-l]", got)
		}
		if len(standbyQ.Queries) != 2 || standbyQ.Queries[1].Query != FindSupplyChainImpactHoldersQuery {
			t.Fatalf("long id on LSNReader ran %d queries (last=%q), want 2 with FindSupplyChainImpactHoldersQuery", len(standbyQ.Queries), standbyQ.Queries[len(standbyQ.Queries)-1].Query)
		}
	})

	t.Run("LSNReader standby 40001 on plan_cache_mode retries primary cleanly", func(t *testing.T) {
		t.Parallel()
		conflict40001 := &pgconn.PgError{Code: "40001", Message: "canceling statement due to conflict with recovery"}
		inst, reader := supportsReaderMetrics(t)
		standbyQ := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{"10000ms"}}},
			{FailWith: conflict40001}, // plan_cache_mode fails with 40001
		}}
		primaryQ := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{"10000ms"}}},
			{Data: [][]any{{"force_custom_plan"}}},
			{Data: [][]any{{"scope-p"}}},
		}}
		lsnReader := &fakeRetryLSNReader{queryers: []db.Queryer{standbyQ, primaryQ}}
		store := SupplyChainImpactFanOutStore{
			DB:          &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{sql.NullString{String: "0/1234", Valid: true}}}}}},
			Instruments: inst,
			LSNReader:   lsnReader,
		}
		got, err := store.FindHolderScopes(context.Background(), "own", shortIDs)
		if err != nil {
			t.Fatalf("FindHolderScopes() error = %v, want nil", err)
		}
		if !slices.Equal(got, []string{"scope-p"}) {
			t.Fatalf("got = %v, want [scope-p]", got)
		}
		if lsnReader.attempts != 2 {
			t.Fatalf("attempts = %d, want 2", lsnReader.attempts)
		}
		const src = telemetry.SupplyChainImpactSupportsReaderFanoutHolders
		if failed := supportsReadSeries(t, reader, src, telemetry.SupplyChainImpactSupportsReadFailed); failed != 0 {
			t.Fatalf("failed = %d, want 0", failed)
		}
		if served := supportsReadSeries(t, reader, src, telemetry.SupplyChainImpactSupportsReadServed); served != 1 {
			t.Fatalf("served = %d, want 1", served)
		}
	})

	t.Run("primary plan_cache_mode timeout classifies as ErrFanOutReadTimeout", func(t *testing.T) {
		t.Parallel()
		fake := &fake.ExecQueryer{QueryResponses: []fake.Rows{
			{Data: [][]any{{"10000ms"}}},
			{FailWith: context.DeadlineExceeded},
		}}
		store := SupplyChainImpactFanOutStore{
			Beginner: massProbeBeginner{massProbeTx{fake}},
			DB:       fake,
		}
		_, err := store.FindHolderScopes(context.Background(), "own", shortIDs)
		if !errors.Is(err, supplychaincore.ErrFanOutReadTimeout) {
			t.Fatalf("FindHolderScopes() error = %v, want ErrFanOutReadTimeout", err)
		}
	})
}
