// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"reflect"
	"testing"
)

// TestMatchRegressionsForTicketReturnsSortedLabels pins the Wave 2 migration
// of matchRegressionsForTicket (and the correlate/diff/verify call sites in
// this package) from the hand-rolled sortedKeys helper to
// slices.Sorted(maps.Keys(...)): matched regression labels must come out
// sorted regardless of signal order, with duplicates collapsed.
func TestMatchRegressionsForTicketReturnsSortedLabels(t *testing.T) {
	t.Parallel()

	corr := TicketCorrelation{LaunchTemplateIDs: []string{"lt-zebra", "lt-apple"}}
	regressions := []AMIRegressionSignal{
		{LaunchTemplateID: "lt-zebra"},
		{LaunchTemplateID: "  lt-apple  "},
		{LaunchTemplateID: "lt-zebra"},
	}

	got := matchRegressionsForTicket(WorkItem{}, corr, regressions)
	if want := []string{"lt-apple", "lt-zebra"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("matchRegressionsForTicket = %q, want %q", got, want)
	}
}

// TestMatchRegressionsForTicketWithNoMatchesReturnsNothing pins the empty-set
// behavior of the migrated call: no matching signals means no labels.
func TestMatchRegressionsForTicketWithNoMatchesReturnsNothing(t *testing.T) {
	t.Parallel()

	corr := TicketCorrelation{LaunchTemplateIDs: []string{"lt-other"}}
	regressions := []AMIRegressionSignal{{LaunchTemplateID: "lt-zebra"}}

	if got := matchRegressionsForTicket(WorkItem{}, corr, regressions); len(got) != 0 {
		t.Fatalf("matchRegressionsForTicket = %q, want nothing", got)
	}
	if got := matchRegressionsForTicket(WorkItem{}, TicketCorrelation{}, nil); len(got) != 0 {
		t.Fatalf("matchRegressionsForTicket(nil) = %q, want nothing", got)
	}
}
