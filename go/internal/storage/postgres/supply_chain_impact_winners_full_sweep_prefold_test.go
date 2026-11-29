// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestWinnersFullSweepLoopRepeatsPrefoldSteps pins the call loop's side of
// ruling C (#11836): a step that committed a budget-truncated staging
// collapse in place of a start is progress, not a stop, so the loop logs it
// and runs the next step until the sweep starts and finishes.
func TestWinnersFullSweepLoopRepeatsPrefoldSteps(t *testing.T) {
	t.Parallel()

	script := []winnersFullSweepOutcome{
		{Step: winnersFullSweepStepPrefold},
		{Step: winnersFullSweepStepPrefold},
		{Step: winnersFullSweepStepStarted, Sweep: winnersFullSweep{FullID: 1, Running: true}},
		{Step: winnersFullSweepStepFinished, Sweep: winnersFullSweep{FullID: 1}},
	}
	calls := 0
	var logs bytes.Buffer
	instruments, _ := newWakeMetrics(t)
	loop := winnersFullSweepLoop{
		step: func(context.Context, int64) (winnersFullSweepOutcome, error) {
			out := script[calls]
			calls++
			return out, nil
		},
		instruments: instruments,
		logger:      slog.New(slog.NewTextHandler(&logs, nil)),
	}
	if _, err := loop.run(context.Background()); err != nil {
		t.Fatalf("sweep call: %v", err)
	}
	if calls != len(script) {
		t.Fatalf("sweep call ran %d steps, want %d: a prefold step must not end the call", calls, len(script))
	}
	if n := strings.Count(logs.String(), "full sweep prefolded staging"); n != 2 {
		t.Fatalf("prefold log lines = %d, want 2:\n%s", n, logs.String())
	}
}

// TestStartWinnersFullSweepPrefoldsATruncatedCollapse pins ruling C on the
// start step: a collapse the budget cut (the bound read walked one row past
// the budget) commits alone as a prefold step. No S_start is read, no sweep
// starts and no scope mark is recorded, so the next step meets a smaller
// staging queue; a collapse that fit the budget starts as before.
func TestStartWinnersFullSweepPrefoldsATruncatedCollapse(t *testing.T) {
	t.Parallel()

	prev := time.Unix(1000, 0).UTC()
	for _, tc := range []struct {
		name   string
		walked int64
		want   winnersFullSweepStep
	}{
		{"truncated", 4, winnersFullSweepStepPrefold},
		{"fits", 3, winnersFullSweepStepStarted},
	} {
		tx := sweepStepScript(winnersFullSweep{FullID: 5}, prev, true)
		started := winnersFullSweep{
			FullID: 6, Running: true, TargetContract: SupplyChainImpactWinnersContractVersion,
			SupportsReady: true, SStart: prev.Add(time.Hour), PrevWatermark: prev, StartedAt: prev, Reason: "contract_version",
		}
		scriptSweepStart(tx, prev.Add(time.Hour), started)
		tx.rows[selectWinnersStagingCollapseBoundSQL] = []any{tc.walked, int64(1), int64(3)}
		tx.rows[readWinnersStagingWorkMemSQL] = []any{"4MB"}
		tx.rows[setWinnersStagingWorkMemSQL] = []any{winnersStagingCollapseWorkMem}
		tx.rows[restoreWinnersStagingWorkMemSQL] = []any{"4MB"}
		tx.rows[collapseWinnersStagingFactSQL] = []any{int64(2), int64(2)}
		tx.rows[collapseWinnersStagingScopeSQL] = []any{int64(1), int64(1)}
		store := SupplyChainImpactWinnersStore{DB: sweepScriptDB{tx: tx}, StagingCollapseMaxRows: 3}
		out, err := store.stepWinnersFullSweep(context.Background(), winnersFullSweepRequest{guard: winnersFullUnlessCurrent}, 7)
		if err != nil {
			t.Fatalf("%s: step error %v", tc.name, err)
		}
		if out.Step != tc.want || !tx.committed {
			t.Fatalf("%s: step %d committed %v, want step %d committed", tc.name, out.Step, tx.committed, tc.want)
		}
		ranStart := slices.Contains(tx.queries, startWinnersFullSweepSQL) || slices.Contains(tx.queries, selectWinnersKeyedTickClockSQL)
		if ranStart != (tc.want == winnersFullSweepStepStarted) {
			t.Fatalf("%s: start statements ran = %v", tc.name, ranStart)
		}
		if tc.want == winnersFullSweepStepPrefold && out.PrefoldRows != 3 {
			t.Fatalf("prefold rows = %d, want the 3 the collapse folded", out.PrefoldRows)
		}
	}
}

// TestResweepWinnersKeyedOverCapPrefoldsATruncatedCollapse pins ruling C on
// the keyed-cap route: an over-cap tick whose own collapse the budget cut
// (two staged rows, a one-row budget) starts no sweep, drains and rebuilds
// nothing, stamps the idle horizon, commits, and reports a bounded keyed
// tick so the maintainer re-ticks at once.
func TestResweepWinnersKeyedOverCapPrefoldsATruncatedCollapse(t *testing.T) {
	t.Parallel()

	tx := &phaseFakeTx{claimed: true, consumed: 3, identifier: defaultWinnersKeyedMaxIdentifiers + 1, stored: 1000000, gateReady: true}
	store, _ := newPhaseStore(t, tx)
	store.StagingCollapseMaxRows = 1
	got, err := store.ResweepWinnersKeyed(context.Background())
	if err != nil {
		t.Fatalf("ResweepWinnersKeyed() error = %v", err)
	}
	for _, forbidden := range []string{
		startWinnersFullSweepSQL, recordWinnersFullSweepScopeMarksSQL,
		deleteWinnersKeyedAllDirtySQL, deleteWinnersKeyedAppliedDirtySQL, applyWinnersKeyedSQL,
	} {
		if slices.Contains(tx.queries, forbidden) {
			t.Fatalf("over-cap prefold tick ran %.70s; want no sweep start, drain or apply", strings.TrimSpace(forbidden))
		}
	}
	if !slices.Contains(tx.queries, stampWinnersWatermarkSQL) {
		t.Fatal("over-cap prefold tick did not stamp the idle horizon")
	}
	if got.Skipped || !got.Bounded || got.Path != "keyed" {
		t.Fatalf("result = %+v, want a bounded keyed tick", got)
	}
}
