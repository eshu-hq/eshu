// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reopen

import (
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// wavePartitionItems builds n listed items, one partition each, in listing
// order wi-0000, wi-0001, ...
func wavePartitionItems(n int) []WorkItemRef {
	items := make([]WorkItemRef, 0, n)
	for i := 0; i < n; i++ {
		items = append(items, WorkItemRef{
			WorkItemID: fmt.Sprintf("wi-%04d", i),
			Partition: backfill.ScopeGenerationPartition{
				ScopeID:      fmt.Sprintf("scope-%04d", i),
				GenerationID: fmt.Sprintf("gen-%04d", i),
			},
		})
	}
	return items
}

// TestPlanMaintenanceReopenWaveBudget pins the wave boundary: below the
// minimum pool everything is admitted; at or above it the budget is
// floor(0.5 x pool) minus reopen-attributable in flight, never negative.
func TestPlanMaintenanceReopenWaveBudget(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		listed     int
		inflight   int
		wantBudget int
		wantAdmit  int
	}{
		{"empty_pool", 0, 0, -1, 0},
		{"below_min_pool_total_miss", MaintenanceReopenBreakerMinCandidates - 1, 0, -1, MaintenanceReopenBreakerMinCandidates - 1},
		{"at_min_pool_total_miss", MaintenanceReopenBreakerMinCandidates, 0, 10, 10},
		{"inflight_lifts_pool_over_min", 15, 5, 5, 5},
		{"inflight_exhausts_budget", 30, 20, 5, 5},
		{"inflight_over_half", 10, 40, 0, 0},
		{"large_pool_96pct_miss", 16844, 0, 8422, 8422},
	}
	now := time.Date(2026, time.November, 28, 0, 0, 0, 0, time.UTC)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			listed := wavePartitionItems(tc.listed)
			plan := PlanMaintenanceReopenWave(listed, listed, nil, tc.inflight, now)
			if plan.Budget != tc.wantBudget || len(plan.Admitted) != tc.wantAdmit {
				t.Fatalf("plan budget=%d admitted=%d, want %d and %d", plan.Budget, len(plan.Admitted), tc.wantBudget, tc.wantAdmit)
			}
			if got := len(plan.Admitted) + plan.Deferred; got != tc.listed {
				t.Fatalf("admitted+deferred = %d, want %d (no wanted item may be dropped)", got, tc.listed)
			}
			if len(plan.InsertOwed) != plan.Deferred {
				t.Fatalf("new owed partitions = %d, want %d", len(plan.InsertOwed), plan.Deferred)
			}
		})
	}
}
