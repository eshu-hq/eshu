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
// Each uncached series' p95 ceiling is min(its own p50 + 50ms, 260ms). It
// fails a run with two or more samples at or above the ceiling; one sample of
// any size passes, because the slowest sample has no limit of its own. The
// 250ms p80 budget can break on its own only when a series median is above
// 200ms; below that, a run that breaks p80 also breaks p95.
//
// The slow samples on #12583, about 200ms over their series median, were a TCP
// zero-window stall in the test transport: under -race the client reads slowly
// enough to fill its initial 128 KiB receive buffer (tcp_rmem default), and the
// server recovers by window probe no sooner than TCP_RTO_MIN (200ms). These
// limits therefore depend on the proof opening its database with
// postgresproof.WithClientReceiveBuffer(2 << 20); without it they can fail on
// that stall. RE:12583-arb4 set them and supersedes RE:12583-arb3 condition 4.
// PostgreSQL SQL execution stays strictly below 50ms inside runExplainJSON
// regardless of -race.
func scaledLatencyBudgets() latencyBudgets {
	return latencyBudgets{
		UncachedMedian:        210 * time.Millisecond,
		UncachedP80:           250 * time.Millisecond,
		UncachedP95OverMedian: 50 * time.Millisecond,
		UncachedP95Cap:        260 * time.Millisecond,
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
	checkRaceFormerAcceptedShape(t, budgets)
}
