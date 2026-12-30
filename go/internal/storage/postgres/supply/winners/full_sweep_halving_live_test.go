// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// TestSupplyChainImpactWinnersFullSweepHalvesOnStatementTimeoutLive proves
// the round-3 budget rule on a real server: every batch above the floor
// aborts with a server-side statement_timeout (SQLSTATE 57014, planted by a
// pg_sleep under a short transaction-local statement_timeout), rolls back,
// and the same cursor retries at half the budget until it commits at the
// floor. The call returns no error, the table heals to the supports oracle,
// and no committed batch ran above the floor.
func TestSupplyChainImpactWinnersFullSweepHalvesOnStatementTimeoutLive(t *testing.T) {
	h := newKeyedHarness(t, "#11119 bounded full sweep halves on statement_timeout")
	fullSweepSeed(t, h)
	if _, err := h.store.ResweepWinners(h.ctx); err != nil {
		t.Fatalf("seed full: %v", err)
	}
	fullSweepDamage(t, h)

	var (
		mu       sync.Mutex
		aborted  []int64
		admitted []int64
	)
	restore := SetWinnersFullSweepBatchHookForTest(func(ctx context.Context, tx db.Transaction, budget int64) error {
		mu.Lock()
		defer mu.Unlock()
		if budget <= supplywinners.WinnersFullSweepMinCopies {
			admitted = append(admitted, budget)
			return nil
		}
		aborted = append(aborted, budget)
		if _, err := tx.ExecContext(ctx, `SELECT set_config('statement_timeout', '200ms', true)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `SELECT pg_sleep(2)`)
		return err
	})
	t.Cleanup(restore)

	store := h.store
	store.FullSweepCopies = 4 * supplywinners.WinnersFullSweepMinCopies
	got, err := store.ResweepWinnersUnlessCurrent(h.ctx)
	if err != nil || got.Skipped {
		t.Fatalf("sweep = %+v, %v; want a committed full with no error", got, err)
	}
	fullSweepAssertHealed(t, h, "halved on statement_timeout")
	mu.Lock()
	defer mu.Unlock()
	want := []int64{4 * supplywinners.WinnersFullSweepMinCopies, 2 * supplywinners.WinnersFullSweepMinCopies}
	if len(aborted) != len(want) || aborted[0] != want[0] || aborted[1] != want[1] {
		t.Fatalf("aborted budgets = %v, want %v (one halving per abort, same cursor)", aborted, want)
	}
	if len(admitted) == 0 {
		t.Fatalf("no batch ran at the floor")
	}
}
