// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"testing"
	"time"
)

// TestListActiveSummariesPreservesExactInt64 proves a >2^53 payload integer
// in an activity summary stays exact instead of the rounded float64 a plain
// json.Unmarshal produces.
func TestListActiveSummariesPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantMetric int64 = 9007199254740993
	observed := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	spy := &spyQueryer{rows: [][]any{{
		"scope-1", "gen-1", "fact-1", observed,
		[]byte(`{"exact_metric":9007199254740993}`), false,
	}}}
	store := NewStore(spy)
	page, err := store.ListActiveSummaries(context.Background(), Filter{})
	if err != nil {
		t.Fatalf("ListActiveSummaries() error = %v", err)
	}
	if len(page.Rows) != 1 {
		t.Fatalf("ListActiveSummaries() rows = %d, want 1", len(page.Rows))
	}
	if got, ok := page.Rows[0].Payload["exact_metric"].(int64); !ok || got != wantMetric {
		t.Fatalf("payload[exact_metric] = %T(%v), want int64(%d)",
			page.Rows[0].Payload["exact_metric"], page.Rows[0].Payload["exact_metric"], wantMetric)
	}
}
