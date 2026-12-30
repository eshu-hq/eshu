// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/runtime/schedule"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

// Two bindings for one observation that disagree on any pinned field
// are a conflicting duplicate: the plan is dropped before any database
// proof runs, the skip is recorded under the shared schedule reason
// for the target's authorization domain, and the plan carries no
// sources into admission.
func TestProvePlanSourcesDropsConflictingDuplicate(t *testing.T) {
	t.Parallel()

	plan := &admissionPlan{
		target: vulnconfig.ScannerImageTarget{
			ScanTargetID:        "scan-target-1",
			AuthorizationDomain: "registry.example.test",
			Sources: []vulnconfig.ScannerImageSourceBinding{
				{SourceObservationID: 7, Registry: "registry.example.test", Repository: "app/one"},
				{SourceObservationID: 7, Registry: "registry.example.test", Repository: "app/two"},
			},
		},
	}
	drop, skipped, err := provePlanSources(
		context.Background(), nil, []*admissionPlan{plan},
		vulnconfig.RunningImageDiscoveryRequest{}, InstanceAuthority{},
	)
	if err != nil {
		t.Fatalf("provePlanSources() error = %v, want nil (conflict is a skip, not a failure)", err)
	}
	if !drop[plan] {
		t.Fatal("conflicting plan was not dropped")
	}
	if got := skipped[schedule.DerivedTargetSkipReasonConflictingDuplicate]["registry.example.test"]; got != 1 {
		t.Fatalf("conflicting-duplicate skips = %v, want one for the authorization domain", skipped)
	}
	if plan.target.Sources != nil || len(plan.bindingIDs) != 0 {
		t.Fatalf("dropped plan sources/bindings = (%v, %v), want cleared", plan.target.Sources, plan.bindingIDs)
	}
}

// Admission upserts run in scan-target order so concurrent preparers
// lock targets in the same order; sortedPlans must be a total order
// over the plan set regardless of map iteration order.
func TestSortedPlansOrdersByScanTargetID(t *testing.T) {
	t.Parallel()

	plans := map[string]*admissionPlan{
		"scan-target-c": {target: vulnconfig.ScannerImageTarget{ScanTargetID: "scan-target-c"}},
		"scan-target-a": {target: vulnconfig.ScannerImageTarget{ScanTargetID: "scan-target-a"}},
		"scan-target-b": {target: vulnconfig.ScannerImageTarget{ScanTargetID: "scan-target-b"}},
	}
	ordered := sortedPlans(plans)
	if len(ordered) != 3 {
		t.Fatalf("sortedPlans() returned %d plans, want 3", len(ordered))
	}
	for i, want := range []string{"scan-target-a", "scan-target-b", "scan-target-c"} {
		if ordered[i].target.ScanTargetID != want {
			t.Fatalf("sortedPlans()[%d] = %q, want %q", i, ordered[i].target.ScanTargetID, want)
		}
	}
}
