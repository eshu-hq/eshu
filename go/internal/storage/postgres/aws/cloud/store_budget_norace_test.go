// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !race

package cloud_test

import (
	"testing"
	"time"
)

// uncached2kEnvelopeDecodeBudget keeps the strict 50ms end-to-end ceiling when
// running without Go's -race detector. SQL execution time itself is still
// bounded strictly below 50ms in runExplainJSON regardless of build tags.
func uncached2kEnvelopeDecodeBudget(base time.Duration) time.Duration {
	return base
}

func TestUncached2kEnvelopeDecodeBudget(t *testing.T) {
	t.Parallel()
	const base = 50 * time.Millisecond
	if got := uncached2kEnvelopeDecodeBudget(base); got != base {
		t.Fatalf("uncached2kEnvelopeDecodeBudget(%s) = %s, want %s", base, got, base)
	}
}
