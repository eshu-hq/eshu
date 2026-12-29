// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// readinessGateMarkers are the fragments that identify the takeability test
// (the claim's readiness gate and the parked-wait probe) in SQL text. None may
// appear in a signal query's WHERE.
var readinessGateMarkers = []string{
	"reducer_claim_readiness_domains",
	"readiness_phase",
	"reducer_waiting_items",
	"parked_wait",
}

// signalSections splits one signal query into its candidate_work CTE WHERE,
// its outer aggregate select list, its outer FROM section (through the join
// that precedes the outer WHERE/GROUP BY), and its outer WHERE clause (empty
// for the grouped query, which has no outer WHERE).
func signalSections(t *testing.T, name, query string) (candidateWhere, selectList, from, where string) {
	t.Helper()
	selectStart := strings.LastIndex(query, "\nSELECT")
	fromAt := strings.Index(query, "\nFROM candidate_work AS work")
	if selectStart < 0 || fromAt < selectStart {
		t.Fatalf("%s: could not locate the outer SELECT and FROM sections", name)
	}
	cteStart := strings.Index(query, "WITH candidate_work AS MATERIALIZED (")
	cteEnd := strings.Index(query, "\n),\ndistinct_work_scopes")
	if cteStart < 0 || cteEnd < cteStart {
		t.Fatalf("%s: could not locate the candidate_work CTE section", name)
	}
	candidateWhere = query[cteStart:cteEnd]

	tail := query[fromAt:]
	tailSplit := strings.Index(tail, "\nWHERE ")
	if tailSplit < 0 {
		tailSplit = strings.Index(tail, "\nGROUP BY")
	}
	if tailSplit < 0 {
		t.Fatalf("%s: could not locate the outer WHERE or GROUP BY section", name)
	}
	from = tail[:tailSplit]
	where = tail[tailSplit:]
	if group := strings.Index(where, "\nGROUP BY"); group >= 0 {
		where = where[:group]
	}
	return candidateWhere, query[selectStart:fromAt], from, where
}

// TestSignalReadinessGateSitsInTheAggregateFilters pins the measured #11187
// performance decisions, which every behavior test passes through unchanged
// while the cost moves, so the text shape is the only hermetic guard:
//
//   - the takeability test lives in the aggregate FILTERs of the grouped query
//     and the bounded probe, never in their WHERE: a subplan in the WHERE flipped
//     the grouped plan to a spilling sort aggregate (235 ms to 610 ms at 10x
//     replay scale). Four aggregates filter on it: the oldest age, the depth,
//     and the two aged-row counts;
//   - the parked-wait table is read once per scanned row by one lateral probe in
//     the shared FROM, and that probe is guarded by work.status = 'retrying'
//     (R4-3): a parked row is always retrying, so the guard keeps a pending row
//     from paying a wait-table lookup, and the probe's FILTER term appears in
//     exactly the four aggregates. Four correlated copies, a hashed set, or an
//     unguarded probe measured +18% to +157% on the bounded probe.
func TestSignalReadinessGateSitsInTheAggregateFilters(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"grouped": pgshared.SourceClaimableSignalQuery,
		"bounded": pgshared.BoundedSourceSignalQuery(),
	} {
		candidateWhere, selectList, from, where := signalSections(t, name, query)
		if got := strings.Count(selectList, pgshared.ClaimableReadySQL); got != 4 {
			t.Fatalf("%s: the takeability test appears in %d aggregate FILTERs, want 4 (oldest age, depth, past-engage, past-release)", name, got)
		}
		for _, marker := range readinessGateMarkers {
			if strings.Contains(candidateWhere, marker) {
				t.Fatalf("%s: %q appears in candidate_work WHERE: keep the takeability test in aggregate FILTERs", name, marker)
			}
			if strings.Contains(where, marker) {
				t.Fatalf("%s: %q appears in the WHERE: a subplan there flips the grouped plan to a spilling sort aggregate (235 ms to 610 ms at 10x)", name, marker)
			}
		}
		if got := strings.Count(selectList, "parked_wait.parked IS NULL"); got != 4 {
			t.Fatalf("%s: parked_wait.parked IS NULL appears in %d aggregate FILTERs, want exactly 4", name, got)
		}
		for _, marker := range readinessGateMarkers[:2] {
			if got := strings.Count(selectList, marker); got < 4 {
				t.Fatalf("%s: %q appears in %d aggregate FILTERs, want it in all 4", name, marker, got)
			}
		}
		if got := strings.Count(query, "reducer_waiting_items"); got != 1 {
			t.Fatalf("%s: reducer_waiting_items appears %d times in the query, want exactly once (one lateral probe)", name, got)
		}
		if got := strings.Count(from, "reducer_waiting_items"); got != 1 {
			t.Fatalf("%s: reducer_waiting_items appears %d times between FROM and WHERE, want the one lateral probe", name, got)
		}
		if !strings.Contains(from, "LEFT JOIN LATERAL") || !strings.Contains(from, "work.status = 'retrying'") {
			t.Fatalf("%s: the wait-table probe must be a lateral guarded by work.status = 'retrying'; FROM section:\n%s", name, from)
		}
	}
}
