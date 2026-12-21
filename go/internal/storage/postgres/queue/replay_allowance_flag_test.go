// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package queuestore

import (
	"strings"
	"testing"
)

// TestReplayRetryAllowanceClearsCrossScopeFlag pins the #11159
// replay-consumption audit: every carrier of the shared fragment moves a
// terminal row back to pending, and that run IS the owed rerun, so the
// fragment clears cross_scope_replay_required alongside the retry allowance.
func TestReplayRetryAllowanceClearsCrossScopeFlag(t *testing.T) {
	t.Parallel()

	if !strings.Contains(ReplayRetryAllowanceAssignments, "cross_scope_replay_required = FALSE") {
		t.Fatalf("ReplayRetryAllowanceAssignments must clear the replay flag:\n%s", ReplayRetryAllowanceAssignments)
	}
}
