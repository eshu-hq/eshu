// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "context"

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
