// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// WinnersFullSweepStepForTest runs one bounded full sweep step transaction
// of the contract-guarded full with a fixed copies budget and reports which
// step committed ("started", "batch", "finished", "lost_race" or "none") or,
// for a step that ran none, its skip reason (for example
// "supports_not_ready"). The live proofs use it to stop a sweep between
// batches and resume it from another store.
func WinnersFullSweepStepForTest(ctx context.Context, s winners.SupplyChainImpactWinnersStore, budget int64) (string, error) {
	return winnersFullSweepStepForTest(ctx, s, winners.FullSweepRequest{Guard: winners.FullUnlessCurrent}, budget)
}

// WinnersSupportsReadySweepStepForTest is WinnersFullSweepStepForTest for
// the supports-ready full (ResweepWinnersUnlessNewer's request).
func WinnersSupportsReadySweepStepForTest(ctx context.Context, s winners.SupplyChainImpactWinnersStore, budget int64) (string, error) {
	return winnersFullSweepStepForTest(ctx, s, winners.FullSweepRequest{
		Guard: winners.FullUnlessNewer, Reason: telemetry.SupplyChainImpactWinnersFullReasonSupportsReady,
	}, budget)
}

func winnersFullSweepStepForTest(ctx context.Context, s winners.SupplyChainImpactWinnersStore, req winners.FullSweepRequest, budget int64) (string, error) {
	out, err := winners.StepFullSweep(s, ctx, req, budget)
	if err != nil {
		return "", err
	}
	if out.Step == winners.FullSweepStepNone && out.SkipReason != "" {
		return out.SkipReason, nil
	}
	return map[winners.FullSweepStep]string{
		winners.FullSweepStepNone:     "none",
		winners.FullSweepStepStarted:  "started",
		winners.FullSweepStepBatch:    "batch",
		winners.FullSweepStepFinished: "finished",
		winners.FullSweepStepLostRace: "lost_race",
		winners.FullSweepStepPrefold:  "prefold",
	}[out.Step], nil
}

// SetWinnersFullSweepBatchHookForTest runs hook in every bounded full sweep
// batch transaction, before the range statement, and returns a restore func.
// The live halving proof uses it to make batches above a budget abort with a
// real SQLSTATE 57014.
func SetWinnersFullSweepBatchHookForTest(hook func(ctx context.Context, tx db.Transaction, budget int64) error) (restore func()) {
	previous := *winners.FullSweepBatchHook
	*winners.FullSweepBatchHook = hook
	return func() { *winners.FullSweepBatchHook = previous }
}
