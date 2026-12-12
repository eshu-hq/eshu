// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !race

package cloud_test

import (
	"testing"
	"time"
)

// scaledLatencyBudgets returns the scaled latency limits without Go's -race
// detector. Every uncached rank keeps the strict 50ms end-to-end limit (the
// over-median allowance equals the cap, so min(p50 + 50ms, 50ms) is a flat
// 50ms p95 ceiling) and the cached p95 keeps its strict 10ms limit (floor and
// cap are equal, so the ceiling does not scale); the cached median budget is
// tighter than that.
// SQL execution time itself is still bounded strictly below 50ms in
// runExplainJSON regardless of build tags.
func scaledLatencyBudgets() latencyBudgets {
	return latencyBudgets{
		UncachedMedian:        50 * time.Millisecond,
		UncachedP80:           50 * time.Millisecond,
		UncachedP95OverMedian: 50 * time.Millisecond,
		UncachedP95Cap:        50 * time.Millisecond,
		CachedMedian:          8 * time.Millisecond,
		CachedP95Floor:        10 * time.Millisecond,
		CachedP95Cap:          10 * time.Millisecond,
	}
}

func TestScaledLatencyBudgets(t *testing.T) {
	t.Parallel()
	if got := scaledLatencyBudgets(); got != wantNoRaceLatencyBudgets {
		t.Fatalf("scaledLatencyBudgets() without -race = %+v, want %+v", got, wantNoRaceLatencyBudgets)
	}
}

// TestScaledLatencyBudgetsJudgeNoRaceShapes runs the no-race shape checks on
// the limits a no-race build applies, so a changed constant here fails on
// behavior.
func TestScaledLatencyBudgetsJudgeNoRaceShapes(t *testing.T) {
	t.Parallel()
	checkNoRaceStrictShapes(t, scaledLatencyBudgets())
}
