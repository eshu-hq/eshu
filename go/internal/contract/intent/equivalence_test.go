// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intent

import (
	"context"
	"testing"
	"time"
)

// TestMovedPrefetchVocabulary pins the prefetch telemetry vocabulary moved
// from go/internal/reducer/sharedintent to this Layer 0 package.
func TestMovedPrefetchVocabulary(t *testing.T) {
	t.Parallel()

	if PrefetchKindAcceptance != "acceptance" {
		t.Fatalf("PrefetchKindAcceptance = %q, want acceptance", PrefetchKindAcceptance)
	}
	if PrefetchKindReadiness != "readiness" {
		t.Fatalf("PrefetchKindReadiness = %q, want readiness", PrefetchKindReadiness)
	}
	var stats PrefetchStats
	stats.Add(PrefetchKindAcceptance, 2, 1, 2, 0, time.Millisecond)
	if stats.Acceptance.Keys != 2 || stats.Acceptance.Rows != 2 {
		t.Fatalf("Acceptance = %+v, want 2 keys and 2 rows", stats.Acceptance)
	}
	stats.Add("bogus-kind", 10, 10, 10, 10, time.Second)
	if stats.Acceptance.Keys != 2 {
		t.Fatal("unknown prefetch kind must be dropped, not recorded")
	}
	ctx := ContextWithPrefetchStats(context.Background(), &stats)
	RecordPrefetch(ctx, PrefetchKindReadiness, 4, 1, 2, 1, time.Millisecond)
	if stats.Readiness.Keys != 4 || stats.Readiness.CacheHits != 1 {
		t.Fatalf("Readiness = %+v, want 4 keys and 1 cache hit", stats.Readiness)
	}
	RecordPrefetch(context.Background(), PrefetchKindReadiness, 4, 1, 2, 1, time.Millisecond)
	if PrefetchStatsFrom(context.Background()) != nil {
		t.Fatal("PrefetchStatsFrom without stats must return nil")
	}
}

// TestMovedPartitionVocabulary pins the partition hashing moved from
// go/internal/reducer/sharedintent to this Layer 0 package.
func TestMovedPartitionVocabulary(t *testing.T) {
	t.Parallel()

	first := PartitionHashForKey("partition-a")
	if first == 0 && PartitionHashForKey("partition-b") == 0 {
		t.Fatal("PartitionHashForKey must hash keys distinctly")
	}
	if again := PartitionHashForKey("partition-a"); again != first {
		t.Fatal("PartitionHashForKey must be deterministic")
	}
	id, err := PartitionForKey("partition-a", 8)
	if err != nil {
		t.Fatalf("PartitionForKey = %v, want nil", err)
	}
	if id < 0 || id >= 8 {
		t.Fatalf("PartitionForKey = %d, want a partition in [0,8)", id)
	}
	if _, err := PartitionForKey("partition-a", 0); err == nil {
		t.Fatal("PartitionForKey with zero partitions must fail")
	}
	rows := []Row{{PartitionKey: "partition-a"}, {PartitionKey: "other"}}
	kept := RowsForPartition(rows, id, 8)
	if len(kept) != 1 || kept[0].PartitionKey != "partition-a" {
		t.Fatalf("RowsForPartition kept %d rows, want the one row in partition %d", len(kept), id)
	}
}
