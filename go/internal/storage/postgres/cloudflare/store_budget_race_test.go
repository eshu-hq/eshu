// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build race

package cloudflare_test

import (
	"testing"
	"time"
)

// uncachedOriginCandidatesBudget allows headroom for Go -race detector
// instrumentation across thousands of scanned rows and JSON payload decodes on
// 2-vCPU CI runners, while PostgreSQL EXPLAIN SQL execution time itself remains
// strictly enforced below 50ms in runCFExplainJSON regardless of -race.
func uncachedOriginCandidatesBudget(base time.Duration) time.Duration {
	const raceFloor = 250 * time.Millisecond
	if base > raceFloor {
		return base
	}
	return raceFloor
}

func TestUncachedOriginCandidatesBudget(t *testing.T) {
	t.Parallel()
	const base = 50 * time.Millisecond
	if got := uncachedOriginCandidatesBudget(base); got != 250*time.Millisecond {
		t.Fatalf("uncachedOriginCandidatesBudget(%s) = %s, want 250ms under -race", base, got)
	}
}
