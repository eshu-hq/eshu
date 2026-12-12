// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build race

package cloud_test

import (
	"testing"
	"time"
)

// scaledLatencyBudgets returns the scaled latency limits under Go's -race
// detector, which CI uses for this proof. Race instrumentation across 2,000
// JSONB payload unmarshals per uncached call put quiet CI runs at a
// 63.8-129.8ms median (5.8ms PostgreSQL EXPLAIN execution), so the uncached
// median budget is 210ms. Cached hits ran at a 2.5-5.1ms median and a
// 3.7-10.93ms p95, so the cached p95 ceiling is clamp(WAF uncached p50 / 2,
// 10ms, 25ms).
//
// Each uncached series' p95 ceiling is min(its own p50 + 300ms, 500ms). The
// slow samples seen on #12583 sat about 200ms above their series median, so
// the ceiling tolerates that offset with about 100ms to spare. It fails a run
// with two or more samples at or above the ceiling; one sample of any size
// passes, because the slowest sample has no limit of its own. The 250ms p80
// budget (which lets up to 5 of 25 uncached samples run slower) and the p95
// ceiling are provisional until the cause of the slow samples on #12583 is
// attributed. A change may tighten them; it must not loosen them.
// PostgreSQL SQL execution stays strictly below 50ms inside runExplainJSON
// regardless of -race.
func scaledLatencyBudgets() latencyBudgets {
	return latencyBudgets{
		UncachedMedian:        210 * time.Millisecond,
		UncachedP80:           250 * time.Millisecond,
		UncachedP95OverMedian: 300 * time.Millisecond,
		UncachedP95Cap:        500 * time.Millisecond,
		CachedMedian:          8 * time.Millisecond,
		CachedP95Floor:        10 * time.Millisecond,
		CachedP95Cap:          25 * time.Millisecond,
	}
}

func TestScaledLatencyBudgets(t *testing.T) {
	t.Parallel()
	if got := scaledLatencyBudgets(); got != wantRaceLatencyBudgets {
		t.Fatalf("scaledLatencyBudgets() under -race = %+v, want %+v", got, wantRaceLatencyBudgets)
	}
}

// TestScaledLatencyBudgetsJudgeRaceShapes runs the race shape checks on the
// limits CI applies, so a changed constant here fails on behavior.
func TestScaledLatencyBudgetsJudgeRaceShapes(t *testing.T) {
	t.Parallel()
	budgets := scaledLatencyBudgets()
	checkRaceRegressionShapes(t, budgets)
	checkRaceAcceptedShape(t, budgets)
}
