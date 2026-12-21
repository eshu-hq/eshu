// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import "testing"

// TestIntentCarriesReplayAttemptBaseline pins #11184: Intent carries
// ReplayAttemptBaseline as a non-negative value (default 0) alongside
// AttemptCount so ReducerQueue.Fail subtracts the replay baseline without
// lowering the monotonic claim fence.
func TestIntentCarriesReplayAttemptBaseline(t *testing.T) {
	t.Parallel()

	var zero Intent
	if zero.ReplayAttemptBaseline != 0 {
		t.Fatalf("zero Intent.ReplayAttemptBaseline = %d, want 0", zero.ReplayAttemptBaseline)
	}
	replayed := Intent{AttemptCount: 4, ReplayAttemptBaseline: 3}
	if replayed.AttemptCount != 4 || replayed.ReplayAttemptBaseline != 3 {
		t.Fatalf("replayed Intent = (%d, %d), want (4, 3)", replayed.AttemptCount, replayed.ReplayAttemptBaseline)
	}
}
