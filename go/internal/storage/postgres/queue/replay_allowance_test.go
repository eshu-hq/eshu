// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package queuestore

import (
	"strings"
	"testing"
)

// TestReplayRetryAllowanceAssignmentsCoversBothStages pins #11184:
// ReplayRetryAllowanceAssignments must rebase replay_attempt_baseline for both
// projector and reducer stages while resetting admission and paced wait
// counters.
func TestReplayRetryAllowanceAssignmentsCoversBothStages(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"replay_attempt_baseline = CASE",
		"WHEN stage IN ('projector', 'reducer') THEN GREATEST(attempt_count, 1)",
		"admission_wait_attempts = 0",
		"source_paced_waits = 0",
	} {
		if !strings.Contains(ReplayRetryAllowanceAssignments, want) {
			t.Errorf("ReplayRetryAllowanceAssignments lacks %q:\n%s", want, ReplayRetryAllowanceAssignments)
		}
	}
}
