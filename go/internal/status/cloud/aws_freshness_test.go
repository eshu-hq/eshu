// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/shared"
)

// TestAWSFreshnessSnapshotCarriesDeferredCount proves the #12470 deferred
// count survives the clone (clamped at zero), the text line, and the wire
// shape.
func TestAWSFreshnessSnapshotCarriesDeferredCount(t *testing.T) {
	t.Parallel()

	snapshot := CloneAWSFreshnessSnapshot(AWSFreshnessSnapshot{
		StatusCounts:    []shared.NamedCount{{Name: "queued", Count: 4}},
		OldestQueuedAge: 2 * time.Minute,
		DeferredCount:   3,
	})
	if snapshot.DeferredCount != 3 {
		t.Fatalf("cloned DeferredCount = %d, want 3", snapshot.DeferredCount)
	}
	if got := CloneAWSFreshnessSnapshot(AWSFreshnessSnapshot{DeferredCount: -1}).DeferredCount; got != 0 {
		t.Fatalf("cloned negative DeferredCount = %d, want 0", got)
	}
	lines := RenderAWSFreshnessLines(snapshot)
	if len(lines) != 1 || !strings.Contains(lines[0], "queued=4") || !strings.Contains(lines[0], "deferred=3") {
		t.Fatalf("RenderAWSFreshnessLines() = %q, want queued=4 and deferred=3", lines)
	}
	wire := AWSFreshnessJSONFrom(snapshot)
	if wire == nil || wire.DeferredCount != 3 || wire.OldestQueuedAgeSeconds != 120 {
		t.Fatalf("AWSFreshnessJSONFrom() = %+v, want deferred_count 3 and age 120s", wire)
	}
}
