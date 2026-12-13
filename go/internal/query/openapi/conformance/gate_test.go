// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"strings"
	"testing"
)

// TestReadRoutesDeclareListPagination is the universal read-route gate: every
// read operation in openapi.Spec() is list-pagination compliant, on the
// scalar allowlist, or on the shrink-only pending ledger, with no stale or
// drifted ledger rows.
func TestReadRoutesDeclareListPagination(t *testing.T) {
	t.Parallel()

	r := classify(loadDocument(t), loadOwnership(t), loadLedgers(t))
	for _, violation := range r.violations {
		t.Error(violation)
	}
	t.Logf("read routes: %d compliant, %d scalar, %d pending; %d mutation routes skipped",
		len(r.compliant), len(r.scalar), len(r.pending), len(r.mutation))
	if len(r.compliant) == 0 || len(r.mutation) == 0 {
		t.Fatalf("classification found %d compliant and %d mutation routes; the spec or ownership table did not load", len(r.compliant), len(r.mutation))
	}
}

// TestPendingLedgerRowsAreSorted keeps each row's facet list sorted and
// non-empty so an exact-match comparison is meaningful.
func TestPendingLedgerRowsAreSorted(t *testing.T) {
	t.Parallel()

	for key, facets := range loadLedgers(t).pending {
		if len(facets) == 0 {
			t.Errorf("%s: pending row has no facets", key)
		}
		if strings.Join(facets, ",") != strings.Join(sortedCopy(facets), ",") {
			t.Errorf("%s: pending facets %v are not sorted", key, facets)
		}
	}
}
