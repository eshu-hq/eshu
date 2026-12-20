// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation

import (
	"strings"
	"testing"
)

// TestWakeQueryResetsReplayBaselineWithAttemptCount is the #11184 census arm
// for the activation wake: reopening a dead-letter or stale row resets
// attempt_count to 0, so it must reset replay_attempt_baseline to 0 in the
// same statement, or the row would inherit a stale baseline.
func TestWakeQueryResetsReplayBaselineWithAttemptCount(t *testing.T) {
	t.Parallel()

	if !strings.Contains(wakeQuery, "attempt_count") {
		t.Fatalf("wakeQuery does not touch attempt_count, census is stale")
	}
	if !strings.Contains(wakeQuery, "replay_attempt_baseline") {
		t.Fatal("wakeQuery resets attempt_count without resetting replay_attempt_baseline")
	}
}
