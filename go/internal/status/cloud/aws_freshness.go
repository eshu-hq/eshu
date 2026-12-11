// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"fmt"
	"slices"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/shared"
)

// AWSFreshnessSnapshot captures aggregate EventBridge/AWS Config freshness
// trigger backlog state for the admin status surface. OldestQueuedAge covers
// only claimable queued triggers; DeferredCount is the subset of the queued
// status count that waits for a future not_before time (#12470) and is
// excluded from that age.
type AWSFreshnessSnapshot struct {
	StatusCounts    []shared.NamedCount
	OldestQueuedAge time.Duration
	DeferredCount   int
}

type AWSFreshnessJSON struct {
	StatusCounts           []shared.NamedCountJSON `json:"status_counts"`
	OldestQueuedAge        string                  `json:"oldest_queued_age"`
	OldestQueuedAgeSeconds float64                 `json:"oldest_queued_age_seconds"`
	DeferredCount          int                     `json:"deferred_count"`
}

func CloneAWSFreshnessSnapshot(snapshot AWSFreshnessSnapshot) AWSFreshnessSnapshot {
	return AWSFreshnessSnapshot{
		StatusCounts:    slices.Clone(snapshot.StatusCounts),
		OldestQueuedAge: shared.NonNegativeDuration(snapshot.OldestQueuedAge),
		DeferredCount:   max(snapshot.DeferredCount, 0),
	}
}

func RenderAWSFreshnessLines(snapshot AWSFreshnessSnapshot) []string {
	if len(snapshot.StatusCounts) == 0 && snapshot.OldestQueuedAge == 0 {
		return nil
	}
	return []string{fmt.Sprintf(
		"AWS freshness: queued=%d claimed=%d handed_off=%d failed=%d oldest_queued=%s deferred=%d",
		awsFreshnessCount(snapshot.StatusCounts, "queued"),
		awsFreshnessCount(snapshot.StatusCounts, "claimed"),
		awsFreshnessCount(snapshot.StatusCounts, "handed_off"),
		awsFreshnessCount(snapshot.StatusCounts, "failed"),
		snapshot.OldestQueuedAge,
		snapshot.DeferredCount,
	)}
}

func AWSFreshnessJSONFrom(snapshot AWSFreshnessSnapshot) *AWSFreshnessJSON {
	if len(snapshot.StatusCounts) == 0 && snapshot.OldestQueuedAge == 0 {
		return nil
	}
	counts := make([]shared.NamedCountJSON, 0, len(snapshot.StatusCounts))
	for _, count := range snapshot.StatusCounts {
		counts = append(counts, shared.NamedCountJSON(count))
	}
	return &AWSFreshnessJSON{
		StatusCounts:           counts,
		OldestQueuedAge:        snapshot.OldestQueuedAge.String(),
		OldestQueuedAgeSeconds: snapshot.OldestQueuedAge.Seconds(),
		DeferredCount:          snapshot.DeferredCount,
	}
}

func awsFreshnessCount(counts []shared.NamedCount, name string) int {
	for _, count := range counts {
		if count.Name == name {
			return count.Count
		}
	}
	return 0
}
