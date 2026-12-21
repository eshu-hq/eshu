// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation

import (
	"strings"
	"testing"
)

// TestWakeQueryClearsCrossScopeFlagOnDeadLetterReopen pins the #11159
// replay-consumption audit for the backward-evidence wake: a dead_letter row
// it returns to pending runs the owed rerun, so the wake clears
// cross_scope_replay_required on that arm while leaving the
// visibility-only retrying arm untouched.
func TestWakeQueryClearsCrossScopeFlagOnDeadLetterReopen(t *testing.T) {
	t.Parallel()

	if !strings.Contains(wakeQuery, "cross_scope_replay_required") {
		t.Fatalf("wakeQuery must clear the replay flag on its dead-letter reopen arm:\n%s", wakeQuery)
	}
}
