// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation

import (
	"strings"
	"testing"
)

// TestWakeQueryClearsCrossScopeFlagOnDeadLetterReopen pins the #11159
// replay-consumption audit for the backward-evidence wake: a dead_letter or
// stale row it returns to pending runs the owed rerun, so the wake clears
// cross_scope_replay_required only on that arm while leaving the
// visibility-only retrying arm untouched.
func TestWakeQueryClearsCrossScopeFlagOnDeadLetterReopen(t *testing.T) {
	t.Parallel()

	normalized := strings.Join(strings.Fields(wakeQuery), " ")
	const wantClause = "cross_scope_replay_required = CASE " +
		"WHEN work.status = 'dead_letter' " +
		"OR work.failure_class = 'cross_repo_backward_evidence_stale' " +
		"THEN FALSE " +
		"ELSE work.cross_scope_replay_required END"
	if !strings.Contains(normalized, wantClause) {
		t.Fatalf("wakeQuery missing gated replay-flag CASE clause %q:\n%s", wantClause, wakeQuery)
	}
}
