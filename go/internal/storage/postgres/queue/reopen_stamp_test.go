// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package queuestore

import (
	"strings"
	"testing"
)

// TestOutstandingStatusesSQLMatchesReopenBranches pins the single-sourced
// outstanding predicate (#13218): OutstandingStatusesSQL must list exactly the
// statuses the reopen CASE branches in ReopenedAtUpsertValue and
// RequeueReasonUpsertValue treat as still outstanding.
func TestOutstandingStatusesSQLMatchesReopenBranches(t *testing.T) {
	t.Parallel()

	const want = "'pending', 'retrying', 'claimed', 'running'"
	if OutstandingStatusesSQL != want {
		t.Fatalf("OutstandingStatusesSQL = %q, want %q", OutstandingStatusesSQL, want)
	}
	probe := "IN (" + OutstandingStatusesSQL + ")"
	if !strings.Contains(ReopenedAtUpsertValue, probe) {
		t.Fatalf("ReopenedAtUpsertValue %q does not contain %q", ReopenedAtUpsertValue, probe)
	}
	for _, qualifier := range []string{"fact_work_items", "work"} {
		value := RequeueReasonUpsertValue("'retry_backoff'", qualifier)
		if !strings.Contains(value, probe) {
			t.Fatalf("RequeueReasonUpsertValue(%q) = %q does not contain %q", qualifier, value, probe)
		}
	}
}
