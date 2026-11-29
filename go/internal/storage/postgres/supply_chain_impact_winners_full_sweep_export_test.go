// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// WinnersFullSweepStepForTest runs one bounded full sweep step transaction
// of the contract-guarded full with a fixed copies budget and reports which
// step committed ("started", "batch", "finished", "lost_race" or "none") or,
// for a step that ran none, its skip reason (for example
// "supports_not_ready"). The live proofs use it to stop a sweep between
// batches and resume it from another store.
func (s SupplyChainImpactWinnersStore) WinnersFullSweepStepForTest(ctx context.Context, budget int64) (string, error) {
	return s.winnersFullSweepStepForTest(ctx, winnersFullSweepRequest{guard: winnersFullUnlessCurrent}, budget)
}

// WinnersSupportsReadySweepStepForTest is WinnersFullSweepStepForTest for
// the supports-ready full (ResweepWinnersUnlessNewer's request).
func (s SupplyChainImpactWinnersStore) WinnersSupportsReadySweepStepForTest(ctx context.Context, budget int64) (string, error) {
	return s.winnersFullSweepStepForTest(ctx, winnersFullSweepRequest{
		guard: winnersFullUnlessNewer, reason: telemetry.SupplyChainImpactWinnersFullReasonSupportsReady,
	}, budget)
}

func (s SupplyChainImpactWinnersStore) winnersFullSweepStepForTest(ctx context.Context, req winnersFullSweepRequest, budget int64) (string, error) {
	out, err := s.stepWinnersFullSweep(ctx, req, budget)
	if err != nil {
		return "", err
	}
	if out.Step == winnersFullSweepStepNone && out.SkipReason != "" {
		return out.SkipReason, nil
	}
	return map[winnersFullSweepStep]string{
		winnersFullSweepStepNone:     "none",
		winnersFullSweepStepStarted:  "started",
		winnersFullSweepStepBatch:    "batch",
		winnersFullSweepStepFinished: "finished",
		winnersFullSweepStepLostRace: "lost_race",
		winnersFullSweepStepPrefold:  "prefold",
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
