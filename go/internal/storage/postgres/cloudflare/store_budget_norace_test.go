// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !race

package cloudflare_test

import (
	"testing"
	"time"
)

// uncachedOriginCandidatesBudget keeps the strict 50ms end-to-end ceiling when
// running without Go's -race detector. SQL execution time itself is still
// bounded strictly below 50ms in runCFExplainJSON regardless of build tags.
func uncachedOriginCandidatesBudget(base time.Duration) time.Duration {
	return base
}

func TestUncachedOriginCandidatesBudget(t *testing.T) {
	t.Parallel()
	const base = 50 * time.Millisecond
	if got := uncachedOriginCandidatesBudget(base); got != base {
		t.Fatalf("uncachedOriginCandidatesBudget(%s) = %s, want %s", base, got, base)
	}
}
