// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package queue

import (
	"testing"
	"time"
)

// TestWorkItemReplayAcceptsLegacyFailedStatus pins the Deprecated contract on
// StatusFailed: rows written before the dead-letter rename still replay to
// pending with their attempt accounting reset, instead of stranding legacy
// rows in a status no transition leaves.
func TestWorkItemReplayAcceptsLegacyFailedStatus(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	item := WorkItem{
		WorkItemID:   "work-item-legacy",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Stage:        "project",
		Domain:       "repository",
		Status:       StatusFailed,
		AttemptCount: 3,
	}

	got, err := item.Replay(now)
	if err != nil {
		t.Fatalf("Replay(legacy failed item) error = %v", err)
	}
	if got.Status != StatusPending {
		t.Fatalf("Replay().Status = %q, want %q", got.Status, StatusPending)
	}
	if got.AttemptCount != 0 {
		t.Fatalf("Replay().AttemptCount = %d, want 0", got.AttemptCount)
	}
}

// TestWorkItemFailRejectsPendingItem pins the terminal-transition guard: only
// a claimed, running, or retrying item can fail, so a pending item that never
// started is never dead-lettered by mistake.
func TestWorkItemFailRejectsPendingItem(t *testing.T) {
	t.Parallel()

	item := WorkItem{
		WorkItemID:   "work-item-pending",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Stage:        "project",
		Domain:       "repository",
		Status:       StatusPending,
	}

	if _, err := item.Fail(time.Now()); err == nil {
		t.Fatal("Fail(pending item) = nil, want a transition error")
	}
}
