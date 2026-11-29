// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// WinnersFullSweepStepForTest runs one bounded full sweep step transaction
// with a fixed copies budget and reports which step committed ("started",
// "batch", "finished", "lost_race", "legacy" or "none"). The live proofs use
// it to stop a sweep between batches and resume it from another store.
func (s SupplyChainImpactWinnersStore) WinnersFullSweepStepForTest(ctx context.Context, budget int64) (string, error) {
	out, err := s.stepWinnersFullSweep(ctx, winnersFullUnlessCurrent, budget)
	if err != nil {
		return "", err
	}
	return map[winnersFullSweepStep]string{
		winnersFullSweepStepNone:     "none",
		winnersFullSweepStepStarted:  "started",
		winnersFullSweepStepBatch:    "batch",
		winnersFullSweepStepFinished: "finished",
		winnersFullSweepStepLostRace: "lost_race",
		winnersFullSweepStepLegacy:   "legacy",
	}[out.Step], nil
}

// SetWinnersFullSweepBatchHookForTest runs hook in every bounded full sweep
// batch transaction, before the range statement, and returns a restore func.
// The live halving proof uses it to make batches above a budget abort with a
// real SQLSTATE 57014.
func SetWinnersFullSweepBatchHookForTest(hook func(ctx context.Context, tx db.Transaction, budget int64) error) (restore func()) {
	previous := winnersFullSweepBatchHook
	winnersFullSweepBatchHook = hook
	return func() { winnersFullSweepBatchHook = previous }
}
