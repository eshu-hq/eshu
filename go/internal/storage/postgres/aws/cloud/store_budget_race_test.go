// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build race

package cloud_test

import (
	"testing"
	"time"
)

// uncached2kEnvelopeDecodeBudget allows headroom for Go -race detector
// instrumentation across 2,000 JSONB payload unmarshals per call on 2-vCPU CI
// runners (observed 103-129ms end-to-end vs 5.8ms PostgreSQL EXPLAIN execution).
// PostgreSQL SQL execution itself remains strictly enforced below 50ms inside
// runExplainJSON regardless of -race.
func uncached2kEnvelopeDecodeBudget(base time.Duration) time.Duration {
	const raceFloor = 250 * time.Millisecond
	if base > raceFloor {
		return base
	}
	return raceFloor
}

func TestUncached2kEnvelopeDecodeBudget(t *testing.T) {
	t.Parallel()
	const base = 50 * time.Millisecond
	if got := uncached2kEnvelopeDecodeBudget(base); got != 250*time.Millisecond {
		t.Fatalf("uncached2kEnvelopeDecodeBudget(%s) = %s, want 250ms under -race", base, got)
	}
}
