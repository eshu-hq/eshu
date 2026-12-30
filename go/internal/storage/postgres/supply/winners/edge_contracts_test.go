// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestFreeReadersRejectNilDatabase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if _, err := QualifyingAdvisoryGroupWinners(ctx, nil, "CVE-2026-0001"); err == nil {
		t.Fatal("QualifyingAdvisoryGroupWinners(nil) = nil, want error")
	}
	if _, err := AdvisoryGroupWinnersWatermark(ctx, nil); err == nil {
		t.Fatal("AdvisoryGroupWinnersWatermark(nil) = nil, want error")
	}
	if _, err := AdvisoryGroupWinnersFullSweepState(ctx, nil); err == nil {
		t.Fatal("AdvisoryGroupWinnersFullSweepState(nil) = nil, want error")
	}
	if _, err := ListActiveFindingCVEIDs(ctx, nil); err == nil {
		t.Fatal("ListActiveFindingCVEIDs(nil) = nil, want error")
	}
}

func TestSupplyChainImpactTxFanViewDelegation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	bare := supplyChainImpactTx{tx: &edgeScriptTx{}}
	if _, err := bare.ExecContext(ctx, "SELECT 1"); err != nil {
		t.Fatalf("bare ExecContext() err = %v", err)
	}
	if _, err := bare.QueryContext(ctx, "SELECT 1"); err != nil {
		t.Fatalf("bare QueryContext() err = %v", err)
	}
	wrapped := NewSupplyChainImpactTx(fanout.ViewSupplyChainImpactTx(&edgeScriptTx{}, nil, ctx, nil, 0, 0))
	if _, err := wrapped.ExecContext(ctx, "SELECT 1"); err != nil {
		t.Fatalf("wrapped ExecContext() err = %v", err)
	}
	if _, err := wrapped.QueryContext(ctx, "SELECT 1"); err != nil {
		t.Fatalf("wrapped QueryContext() err = %v", err)
	}
}

type edgeScriptTx struct {
	queries    []string
	queryArgs  map[string][]any
	execs      []string
	execErr    map[string]error
	queryErr   map[string]error
	queryRows  map[string]db.Rows
	execRows   map[string]int64
	queryCalls int
}

func (tx *edgeScriptTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	tx.execs = append(tx.execs, query)
	if err := tx.execErr[query]; err != nil {
		return nil, err
	}
	return phaseFakeResult{rows: tx.execRows[query]}, nil
}

func (tx *edgeScriptTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	tx.queryCalls++
	if tx.queryCalls > 2000 {
		return nil, errors.New("edgeScriptTx: query call limit exceeded")
	}
	tx.queries = append(tx.queries, query)
	if tx.queryArgs == nil {
		tx.queryArgs = map[string][]any{}
	}
	tx.queryArgs[query] = append([]any(nil), args...)
	if err := tx.queryErr[query]; err != nil {
		return nil, err
	}
	if r, ok := tx.queryRows[query]; ok {
		return r, nil
	}
	return &phaseFakeRows{}, nil
}

func (*edgeScriptTx) Commit() error   { return nil }
func (*edgeScriptTx) Rollback() error { return nil }

type scanErrRows struct {
	err  error
	done bool
}

func (r *scanErrRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *scanErrRows) Scan(...any) error { return r.err }
func (*scanErrRows) Err() error          { return nil }
func (*scanErrRows) Close() error        { return nil }

func TestCountWinnersFullResidualSumsLogAndStaging(t *testing.T) {
	t.Parallel()
	tx := &edgeScriptTx{
		queryRows: map[string]db.Rows{
			countWinnersKeyedRemainingSQL:   &phaseFakeRows{row: []any{int64(3)}},
			selectWinnersStagingResidualSQL: &phaseFakeRows{row: []any{int64(5), sql.NullInt64{Int64: 1, Valid: true}, sql.NullInt64{Int64: 5, Valid: true}, sql.NullTime{}}},
		},
	}
	total, upper, err := countWinnersFullResidual(context.Background(), tx)
	if err != nil {
		t.Fatalf("countWinnersFullResidual() error = %v", err)
	}
	if total != 8 || upper {
		t.Fatalf("countWinnersFullResidual() = (%d, %v), want (8, false)", total, upper)
	}
}

func TestScanWinnersFullChunkPagePropagatesScanError(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("bad scan")
	_, err := scanWinnersFullChunkPage(&scanErrRows{err: sentinel})
	if !errors.Is(err, sentinel) {
		t.Fatalf("scanWinnersFullChunkPage() err = %v, want wrapped %v", err, sentinel)
	}
}

func TestProvenStartReasonUsesExplicitReasonWhenSet(t *testing.T) {
	t.Parallel()
	req := winnersFullSweepRequest{Guard: winnersFullUnlessCurrent, Reason: telemetry.SupplyChainImpactWinnersFullReasonKeyedCap}
	reason, skip, err := req.provenStartReason(context.Background(), &edgeScriptTx{}, contractsupply.SupplyChainImpactWinnersContract{Present: true}, false)
	if err != nil || skip != "" || reason != telemetry.SupplyChainImpactWinnersFullReasonKeyedCap {
		t.Fatalf("provenStartReason(explicit) = (%q, %q, %v), want (%q, \"\", nil)", reason, skip, err, telemetry.SupplyChainImpactWinnersFullReasonKeyedCap)
	}
	blank := winnersFullSweepRequest{Guard: winnersFullUnlessCurrent}
	reason, skip, err = blank.provenStartReason(context.Background(), &edgeScriptTx{}, contractsupply.SupplyChainImpactWinnersContract{Present: true}, false)
	if err != nil || skip != "" || reason != telemetry.SupplyChainImpactWinnersFullReasonContractVersion {
		t.Fatalf("provenStartReason(blank) = (%q, %q, %v), want (%q, \"\", nil)", reason, skip, err, telemetry.SupplyChainImpactWinnersFullReasonContractVersion)
	}
}

func TestWakeWinnersWaitsWrapsLockTimeoutError(t *testing.T) {
	t.Parallel()
	pgErr := &pgconn.PgError{Code: "55P03"}
	tx := &edgeScriptTx{execErr: map[string]error{pgshared.WinnersWakeLockTimeoutSQL: pgErr}}
	err := (SupplyChainImpactWinnersStore{}).wakeWinnersWaits(context.Background(), tx, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	var contention pgshared.WinnersWakeContentionError
	if !errors.As(err, &contention) || !errors.Is(err, pgErr) {
		t.Fatalf("wakeWinnersWaits() err = %v, want WinnersWakeContentionError wrapping %v", err, pgErr)
	}
}

func TestResolveWinnersChunkScannedBudgetTop1ExplicitFallback(t *testing.T) {
	t.Parallel()
	if got := resolveWinnersChunkScannedBudget(winnersChunkBounds{ScannedCopies: 7777}, true); got != 7777 {
		t.Fatalf("resolveWinnersChunkScannedBudget(top1 explicit ScannedCopies) = %d, want 7777", got)
	}
	if got := resolveWinnersChunkScannedBudget(winnersChunkBounds{}, true); got != defaultWinnersChunkMaxScannedCopiesTop1 {
		t.Fatalf("resolveWinnersChunkScannedBudget(top1 default) = %d, want %d", got, defaultWinnersChunkMaxScannedCopiesTop1)
	}
}

func TestBuildWinnersKeyedChunkPassesPlusOneAndRestrictsOnEitherTruncation(t *testing.T) {
	t.Parallel()
	t.Run("identifier truncation only", func(t *testing.T) {
		t.Parallel()
		var gotLimit int64
		idents := [][5]string{{"p1", "r1", "", "c1", ""}, {"p2", "r1", "", "c2", ""}}
		tx := &chunkBatchFakeTx{
			idents:       idents,
			probeScanned: []int64{10},
			onQuery: func(q string, args []any) {
				if q == selectWinnersKeyedChunkIdentsSQL && len(args) == 1 {
					gotLimit, _ = args[0].(int64)
				}
			},
		}
		out, err := buildWinnersKeyedChunk(context.Background(), tx, winnersChunkBounds{DirtyRows: 100, Identifiers: 1, ScannedCopies: 1000})
		if err != nil {
			t.Fatalf("buildWinnersKeyedChunk() err = %v", err)
		}
		if gotLimit != 2 {
			t.Fatalf("chunk ident query limit = %d, want 2 (Identifiers+1)", gotLimit)
		}
		if !out.Truncated || out.budgetTruncated {
			t.Fatalf("outcome = %+v, want Truncated=true budgetTruncated=false", out)
		}
		if !slices.Contains(tx.execs, restrictWinnersKeyedIdentsToChunkSQL) {
			t.Fatal("expected restrictWinnersKeyedIdentsToChunkSQL on identifier truncation")
		}
	})

	t.Run("budget truncation only", func(t *testing.T) {
		t.Parallel()
		idents := [][5]string{{"p1", "r1", "", "c1", ""}, {"p2", "r1", "", "c2", ""}}
		tx := &chunkBatchFakeTx{
			idents:       idents,
			probeScanned: []int64{600, 600},
		}
		out, err := buildWinnersKeyedChunk(context.Background(), tx, winnersChunkBounds{DirtyRows: 100, Identifiers: 10, ScannedCopies: 500})
		if err != nil {
			t.Fatalf("buildWinnersKeyedChunk() err = %v", err)
		}
		if out.Truncated || !out.budgetTruncated {
			t.Fatalf("outcome = %+v, want Truncated=false budgetTruncated=true", out)
		}
		if !slices.Contains(tx.execs, restrictWinnersKeyedIdentsToChunkSQL) {
			t.Fatal("expected restrictWinnersKeyedIdentsToChunkSQL on budget truncation")
		}
	})
}

func TestCollapseWinnersStagingShardFactPropagatesCollapseError(t *testing.T) {
	t.Parallel()
	boom := errors.New("shard collapse failed")
	tx := &edgeScriptTx{
		queryRows: map[string]db.Rows{
			selectWinnersStagingShardFactBoundSQL: &phaseFakeRows{row: []any{int64(2), int64(1), int64(2)}},
			readWinnersStagingWorkMemSQL:          &phaseFakeRows{row: []any{"4MB"}},
			setWinnersStagingWorkMemSQL:           &phaseFakeRows{row: []any{winnersStagingCollapseWorkMem}},
		},
		queryErr: map[string]error{
			collapseWinnersStagingShardFactSQL: boom,
		},
	}
	if _, err := collapseWinnersStagingShardFact(context.Background(), tx, 0, 10); !errors.Is(err, boom) {
		t.Fatalf("collapseWinnersStagingShardFact() err = %v, want wrapped %v", err, boom)
	}
}

type boundedKeyedScriptTx struct {
	*phaseFakeTx
	chunkIdents  [][5]string
	probeScanned []int64
	probeIdx     int
	remaining    int64
	scopePairs   [][2]string
	scopeRows    map[string]int64
}

func (tx *boundedKeyedScriptTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if query == insertWinnersKeyedNarrowBatchSQL || query == insertWinnersKeyedTop1NarrowBatchSQL {
		n := int64(1)
		if tx.probeIdx < len(tx.probeScanned) {
			n = tx.probeScanned[tx.probeIdx]
		}
		tx.probeIdx++
		return phaseFakeResult{rows: n}, nil
	}
	if query == insertWinnersKeyedScopePairIdentsSQL || query == insertWinnersKeyedScopePairIdentsShardSQL {
		if len(args) > 0 {
			if s, ok := args[0].(string); ok {
				return phaseFakeResult{rows: tx.scopeRows[s]}, nil
			}
		}
	}
	if query == deleteWinnersKeyedDeferredScopeRowsSQL {
		if len(args) > 0 {
			if ss, ok := args[0].([]string); ok {
				return phaseFakeResult{rows: int64(len(ss))}, nil
			}
		}
	}
	return tx.phaseFakeTx.ExecContext(ctx, query, args...)
}

func (tx *boundedKeyedScriptTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	switch query {
	case selectWinnersKeyedScopePairsSQL:
		return &scopePairRows{pairs: tx.scopePairs, at: -1}, nil
	case selectWinnersKeyedChunkIdentsSQL:
		return &chunkBatchFakeRows{idents: tx.chunkIdents}, nil
	case insertWinnersKeyedNarrowBatchSQL, insertWinnersKeyedTop1NarrowBatchSQL:
		n := int64(1)
		if tx.probeIdx < len(tx.probeScanned) {
			n = tx.probeScanned[tx.probeIdx]
		}
		tx.probeIdx++
		return &phaseFakeRows{row: []any{n}}, nil
	case deleteWinnersKeyedAppliedDirtyShardSQL:
		return &phaseFakeRows{row: []any{telemetry.SupplyChainImpactWinnersSourceActivation, int64(1)}}, nil
	case countWinnersKeyedRemainingSQL:
		return &phaseFakeRows{row: []any{tx.remaining}}, nil
	case selectWinnersKeyedRemainingMinSQL:
		if tx.remaining > 0 {
			return &phaseFakeRows{row: []any{sql.NullTime{Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Valid: true}}}, nil
		}
		return &phaseFakeRows{row: []any{sql.NullTime{}}}, nil
	case selectWinnersShardResidualSQL:
		var logMin sql.NullTime
		if tx.remaining > 0 {
			logMin = sql.NullTime{Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Valid: true}
		}
		return &phaseFakeRows{row: []any{tx.remaining, logMin, int64(0), sql.NullInt64{}, sql.NullInt64{}, sql.NullTime{}, int64(0), sql.NullTime{}}}, nil
	case selectWinnersShardWatermarkSQL:
		return &phaseFakeRows{row: []any{phaseFakeNow}}, nil
	case applyWinnersKeyedShardSQL, applyWinnersKeyedTop1ShardSQL:
		return &phaseFakeRows{row: []any{int64(1), int64(0), int64(0), int64(0), int64(1), sql.NullTime{Time: phaseFakeNow, Valid: true}}}, nil
	}
	return tx.phaseFakeTx.QueryContext(ctx, query, args...)
}

func TestRunKeyedAndShardedBoundedFlagEachDisjunct(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	twoIdents := [][5]string{{"p1", "r1", "", "c1", ""}, {"p2", "r1", "", "c2", ""}}
	oneIdent := [][5]string{{"p1", "r1", "", "c1", ""}}

	// Unsharded: ONLY chunk.Truncated == true -> Bounded must be true.
	t.Run("unsharded chunk truncated only", func(t *testing.T) {
		t.Parallel()
		tx := &boundedKeyedScriptTx{
			phaseFakeTx:  &phaseFakeTx{claimed: true, consumed: 2, identifier: 2, stored: 100},
			chunkIdents:  twoIdents,
			probeScanned: []int64{10},
		}
		var res contractsupply.SupplyChainImpactWinnersResweep
		bounds := winnersChunkBounds{DirtyRows: 100, Identifiers: 1, ScannedCopies: 1000, ScopeRows: 100}
		if reason, err := (SupplyChainImpactWinnersStore{}).runKeyedOrFull(context.Background(), tx, bounds, now, &res); err != nil || reason != "" {
			t.Fatalf("runKeyedOrFull() = (%q, %v), want (\"\", nil)", reason, err)
		}
		if !res.Bounded {
			t.Fatal("res.Bounded = false when only chunk.Truncated is true")
		}
	})

	// Sharded: test each disjunct independently plus all-false.
	cases := []struct {
		name         string
		idents       [][5]string
		bounds       winnersChunkBounds
		probeScanned []int64
		remaining    int64
		scopePairs   [][2]string
		scopeRows    map[string]int64
		wantBounded  bool
	}{
		{
			name:         "none",
			idents:       oneIdent,
			bounds:       winnersChunkBounds{DirtyRows: 100, Identifiers: 5, ScannedCopies: 1000, ScopeRows: 100},
			probeScanned: []int64{10},
			wantBounded:  false,
		},
		{
			name:         "chunk truncated only",
			idents:       twoIdents,
			bounds:       winnersChunkBounds{DirtyRows: 100, Identifiers: 1, ScannedCopies: 1000, ScopeRows: 100},
			probeScanned: []int64{10},
			wantBounded:  true,
		},
		{
			name:         "budget truncated only",
			idents:       twoIdents,
			bounds:       winnersChunkBounds{DirtyRows: 100, Identifiers: 5, ScannedCopies: 50, ScopeRows: 100},
			probeScanned: []int64{60, 60},
			wantBounded:  true,
		},
		{
			name:         "remaining only",
			idents:       oneIdent,
			bounds:       winnersChunkBounds{DirtyRows: 100, Identifiers: 5, ScannedCopies: 1000, ScopeRows: 100},
			probeScanned: []int64{10},
			remaining:    2,
			wantBounded:  true,
		},
		{
			name:         "deferred scope pairs only",
			idents:       oneIdent,
			bounds:       winnersChunkBounds{DirtyRows: 100, Identifiers: 5, ScannedCopies: 1000, ScopeRows: 5},
			probeScanned: []int64{10},
			scopePairs:   [][2]string{{"s1", "g1"}, {"s2", "g2"}},
			scopeRows:    map[string]int64{"s1": 10, "s2": 2},
			wantBounded:  true,
		},
	}
	for _, tc := range cases {
		t.Run("sharded/"+tc.name, func(t *testing.T) {
			t.Parallel()
			tx := &boundedKeyedScriptTx{
				phaseFakeTx:  &phaseFakeTx{claimed: true, consumed: 2, identifier: 2, stored: 100},
				chunkIdents:  tc.idents,
				probeScanned: tc.probeScanned,
				remaining:    tc.remaining,
				scopePairs:   tc.scopePairs,
				scopeRows:    tc.scopeRows,
			}
			var res contractsupply.SupplyChainImpactWinnersResweep
			if reason, err := (SupplyChainImpactWinnersStore{}).runKeyedShard(context.Background(), tx, tc.bounds, now, 0, SupplyChainImpactWinnersShardCount, &res); err != nil || reason != "" {
				t.Fatalf("runKeyedShard() = (%q, %v), want (\"\", nil)", reason, err)
			}
			if res.Bounded != tc.wantBounded {
				t.Fatalf("res.Bounded = %v, want %v", res.Bounded, tc.wantBounded)
			}
		})
	}
}
