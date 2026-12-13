// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

func driftInstances(kinds int, asOf time.Time) []collector.InstanceSummary {
	instances := make([]collector.InstanceSummary, 0, kinds)
	// Descending kind order so the cap must sort before it truncates.
	for i := kinds - 1; i >= 0; i-- {
		instances = append(instances, collector.InstanceSummary{
			InstanceID:     fmt.Sprintf("drift-instance-%04d", i),
			CollectorKind:  fmt.Sprintf("zz-drift-kind-%04d", i),
			Mode:           "continuous",
			Enabled:        true,
			ClaimsEnabled:  true,
			LastObservedAt: asOf,
			UpdatedAt:      asOf,
		})
	}
	return instances
}

func countDriftFamilies(families []OperatorCollectorFamily) int {
	drift := 0
	for _, family := range families {
		if len(family.CollectorKind) > 8 && family.CollectorKind[:8] == "zz-drift" {
			drift++
		}
	}
	return drift
}

// TestControlPlaneBoundsCollectorFamilyDriftTail proves runtime collector kinds
// missing from the catalog cannot grow collector_families without limit: the
// first MaxOperatorDriftCollectorFamilies drift kinds (kind order) are kept,
// every catalog family is kept, and the cut is flagged.
func TestControlPlaneBoundsCollectorFamilyDriftTail(t *testing.T) {
	t.Parallel()

	const extra = 11
	asOf := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	catalogFamilies := len(collector.DefaultCatalog())
	cp := ControlPlane(Report{
		AsOf: asOf,
		Coordinator: &CoordinatorSnapshot{
			CollectorInstances: driftInstances(MaxOperatorDriftCollectorFamilies+extra, asOf),
		},
	})

	if got := countDriftFamilies(cp.CollectorFamilies); got != MaxOperatorDriftCollectorFamilies {
		t.Fatalf("drift families = %d, want %d", got, MaxOperatorDriftCollectorFamilies)
	}
	if got, want := len(cp.CollectorFamilies), catalogFamilies+MaxOperatorDriftCollectorFamilies; got != want {
		t.Fatalf("len(CollectorFamilies) = %d, want %d (catalog plus capped drift)", got, want)
	}
	if !cp.CollectorFamiliesTruncated {
		t.Fatal("CollectorFamiliesTruncated = false, want true when drift rows were dropped")
	}
	last := cp.CollectorFamilies[len(cp.CollectorFamilies)-1]
	if want := fmt.Sprintf("zz-drift-kind-%04d", MaxOperatorDriftCollectorFamilies-1); last.CollectorKind != want {
		t.Fatalf("last family = %q, want %q (first drift kinds in kind order are kept)", last.CollectorKind, want)
	}
}

// TestControlPlaneDriftAtTheCapIsNotTruncated pins that exactly the cap keeps
// every drift family and does not flag truncation.
func TestControlPlaneDriftAtTheCapIsNotTruncated(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	cp := ControlPlane(Report{
		AsOf: asOf,
		Coordinator: &CoordinatorSnapshot{
			CollectorInstances: driftInstances(MaxOperatorDriftCollectorFamilies, asOf),
		},
	})
	if got := countDriftFamilies(cp.CollectorFamilies); got != MaxOperatorDriftCollectorFamilies {
		t.Fatalf("drift families = %d, want %d", got, MaxOperatorDriftCollectorFamilies)
	}
	if cp.CollectorFamiliesTruncated {
		t.Fatal("CollectorFamiliesTruncated = true at the cap, want false")
	}
}
