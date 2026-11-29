// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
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
