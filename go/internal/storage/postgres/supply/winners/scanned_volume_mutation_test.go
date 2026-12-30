// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// mutationFakeRows scripts one Count row with an error at one chosen stage.
type mutationFakeRows struct {
	hasRow   bool
	served   bool
	scanErr  error
	rowsErr  error
	closeErr error
}

func (r *mutationFakeRows) Next() bool {
	if !r.hasRow || r.served {
		return false
	}
	r.served = true
	return true
}

func (r *mutationFakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	*dest[0].(*int64) = 42
	return nil
}

func (r *mutationFakeRows) Err() error   { return r.rowsErr }
func (r *mutationFakeRows) Close() error { return r.closeErr }

// mutationFakeTx fails one scripted Exec or Query with a sentinel error.
type mutationFakeTx struct {
	queryErr   error
	rows       *mutationFakeRows
	execErrOn  map[string]error
	queryCalls int
}

func (tx *mutationFakeTx) ExecContext(_ context.Context, q string, _ ...any) (sql.Result, error) {
	if err := tx.execErrOn[q]; err != nil {
		return nil, err
	}
	return driver.RowsAffected(0), nil
}

func (tx *mutationFakeTx) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	tx.queryCalls++
	if tx.queryCalls > 2000 {
		return nil, errors.New("mutationFakeTx: query call limit exceeded")
	}
	if tx.queryErr != nil {
		return nil, tx.queryErr
	}
	return tx.rows, nil
}

func (*mutationFakeTx) Commit() error   { return nil }
func (*mutationFakeTx) Rollback() error { return nil }

// TestCountWinnersFirstIdentCopiesWrapsErrors pins #11442: every failure of
// the count-first probe stays errors.Is-visible through its %w wrap, so the
// retry/dead-letter classification downstream still sees the cause.
func TestCountWinnersFirstIdentCopiesWrapsErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("count probe sentinel")
	id := winnersKeyedChunkIdent{Pkg: "pkg:npm/hot", Repo: "repo-1", C0: "CVE-2026-1"}
	tests := []struct {
		name string
		tx   *mutationFakeTx
	}{
		{"query error", &mutationFakeTx{queryErr: sentinel}},
		{"scan error", &mutationFakeTx{rows: &mutationFakeRows{hasRow: true, scanErr: sentinel}}},
		{"rows error", &mutationFakeTx{rows: &mutationFakeRows{rowsErr: sentinel}}},
		{"close error", &mutationFakeTx{rows: &mutationFakeRows{hasRow: true, closeErr: sentinel}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := countWinnersFirstIdentCopies(context.Background(), tc.tx, id); !errors.Is(err, sentinel) {
				t.Fatalf("countWinnersFirstIdentCopies() error = %v, want errors.Is sentinel", err)
			}
		})
	}
	t.Run("success", func(t *testing.T) {
		t.Parallel()
		n, err := countWinnersFirstIdentCopies(context.Background(),
			&mutationFakeTx{rows: &mutationFakeRows{hasRow: true}}, id)
		if err != nil || n != 42 {
			t.Fatalf("countWinnersFirstIdentCopies() = %d, %v; want 42, nil", n, err)
		}
	})
}

// TestApplyWinnersFullSweepTop1BatchWrapsErrors pins that a failing setup
// Exec and a failing TOP-1 active-facts build both stay errors.Is-visible
// through the batch's %w wraps.
func TestApplyWinnersFullSweepTop1BatchWrapsErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("top1 batch sentinel")
	var store SupplyChainImpactWinnersStore
	stamp := time.Unix(1000, 0).UTC()
	tests := []struct {
		name string
		tx   *mutationFakeTx
	}{
		{"setup exec error", &mutationFakeTx{execErrOn: map[string]error{
			dropWinnersFullSweepTop1TempsSQL: sentinel,
		}}},
		{"build active facts error", &mutationFakeTx{execErrOn: map[string]error{
			analyzeWinnersKeyedTop1NarrowSQL: sentinel,
		}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, _, _, err := store.applyWinnersFullSweepTop1Batch(context.Background(), tc.tx, stamp)
			if !errors.Is(err, sentinel) {
				t.Fatalf("applyWinnersFullSweepTop1Batch() error = %v, want errors.Is sentinel", err)
			}
		})
	}
}

func fullSweepPrefoldCount(t *testing.T, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_winners_full_sweep_prefold_steps_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				total += dp.Value
			}
		}
	}
	return total
}

func newShardMutationStore(t *testing.T, stx *shardPhaseFakeTx, collapseMax int) (SupplyChainImpactWinnersStore, *sdkmetric.ManualReader) {
	t.Helper()
	inst, reader := conflictTestInstruments(t)
	store := NewSupplyChainImpactWinnersStore(shardPhaseFakeDB{tx: stx}).
		WithShardCount(SupplyChainImpactWinnersShardCount).WithInstruments(inst)
	store.StagingCollapseMaxRows = collapseMax
	return store, reader
}

// TestResweepWinnersKeyedShardNoReasonTruncatedCollapseDoesNotPrefold pins
// the left half of the prefold guard (reason != "" && truncated): a normal
// keyed shard tick (no sweep reason) whose staging collapse was cut by its
// budget still applies keyed and commits — it must not prefold, stamp the
// idle horizon, or record a FullSweepPrefold.
func TestResweepWinnersKeyedShardNoReasonTruncatedCollapseDoesNotPrefold(t *testing.T) {
	t.Parallel()

	base := phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100}
	stx := &shardPhaseFakeTx{phaseFakeTx: &base}
	// staged=2 in the shard fake, so a 1-row budget truncates the collapse.
	store, reader := newShardMutationStore(t, stx, 1)
	got, err := store.ResweepWinnersKeyedShard(context.Background(), 3, SupplyChainImpactWinnersShardCount)
	if err != nil {
		t.Fatalf("ResweepWinnersKeyedShard() error = %v", err)
	}
	if !slices.Contains(stx.queries, applyWinnersKeyedShardSQL) {
		t.Fatalf("no-reason tick never applied keyed: %+v", got)
	}
	if slices.Contains(stx.queries, stampWinnersShardWatermarkSQL) {
		t.Fatal("no-reason tick stamped the shard idle horizon (prefold arm ran)")
	}
	if got.Bounded {
		t.Fatalf("no-reason tick Bounded = true, want false (prefold arm ran): %+v", got)
	}
	if n := fullSweepPrefoldCount(t, reader); n != 0 {
		t.Fatalf("full_sweep_prefold_steps_total = %d, want 0 with no sweep reason", n)
	}
}

// TestResweepWinnersKeyedShardReasonUntruncatedCollapseStartsExclusiveSweep
// pins the right half: an over-cap shard tick (reason set) whose collapse
// folded everything must roll back and start the sweep under the exclusive
// lock, never prefold in place.
func TestResweepWinnersKeyedShardReasonUntruncatedCollapseStartsExclusiveSweep(t *testing.T) {
	t.Parallel()

	base := phaseFakeTx{
		claimed: true, consumed: 3, identifier: defaultWinnersKeyedMaxIdentifiers + 1,
		stored: 1000000,
	}
	stx := &shardPhaseFakeTx{phaseFakeTx: &base}
	// Default collapse budget: staged=2 folds whole, so truncated is false.
	store, reader := newShardMutationStore(t, stx, 0)
	if _, err := store.ResweepWinnersKeyedShard(context.Background(), 3, SupplyChainImpactWinnersShardCount); err != nil {
		t.Fatalf("ResweepWinnersKeyedShard() error = %v", err)
	}
	if !slices.Contains(stx.queries, startWinnersFullSweepSQL) {
		t.Fatal("over-cap untruncated tick never started the exclusive sweep (prefold arm ran)")
	}
	if slices.Contains(stx.queries, stampWinnersShardWatermarkSQL) {
		t.Fatal("over-cap untruncated tick stamped the shard idle horizon (prefold arm ran)")
	}
	if stx.rollbacks < 2 {
		t.Fatalf("Rollback calls = %d, want >= 2 (explicit rollback before exclusive start)", stx.rollbacks)
	}
	if n := fullSweepPrefoldCount(t, reader); n != 0 {
		t.Fatalf("full_sweep_prefold_steps_total = %d, want 0 on the exclusive start path", n)
	}
}
