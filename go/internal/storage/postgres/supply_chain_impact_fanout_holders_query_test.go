// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestFindSupplyChainImpactHoldersQueryUsesMaterializedPairUnion pins the
// #10564/#10643 holder-read shape: WITH RECURSIVE loose index scans for
// cve_pairs and advisory_pairs over the covering (cve_id/advisory_id,
// scope_id, generation_id) partial indexes, feeding one MATERIALIZED
// candidates CTE that UNIONs the three lookup arms projecting only
// (scope_id, generation_id) pairs, then a single active-generation join.
// Materialization keeps the advisory-group-members arm on its GIN bitmap and
// deduplicates pairs before the active-generation join. The statement reads
// the per-support table (#11197): no arm reads a finding fact, and the two
// btree arms carry the literal non-empty predicate that proves their partial
// indexes under a generic plan.
func TestFindSupplyChainImpactHoldersQueryUsesMaterializedPairUnion(t *testing.T) {
	t.Parallel()

	q := FindSupplyChainImpactHoldersQuery
	for _, want := range []string{
		"WITH RECURSIVE",
		"lookup_ids(id) AS MATERIALIZED",
		"cve_pairs(cve_id, scope_id, generation_id) AS",
		"advisory_pairs(advisory_id, scope_id, generation_id) AS",
		"candidates AS MATERIALIZED",
		"ORDER BY s.cve_id, s.scope_id, s.generation_id\n        LIMIT 1",
		"ORDER BY s.advisory_id, s.scope_id, s.generation_id\n        LIMIT 1",
		"(s.scope_id, s.generation_id) > (prev.scope_id, prev.generation_id)",
		"SELECT scope_id, generation_id FROM cve_pairs",
		"SELECT scope_id, generation_id FROM advisory_pairs",
		"support.payload #> '{provenance,advisory_group_members}' ?| $1::text[]",
		"scope.active_generation_id",
		"SELECT DISTINCT",
	} {
		if !strings.Contains(q, want) {
			t.Fatalf("holders query lost %q:\n%s", want, q)
		}
	}
	if got := strings.Count(q, "JOIN ingestion_scopes"); got != 1 {
		t.Fatalf("holders query joins ingestion_scopes %d times, want exactly 1 on the pair set", got)
	}
	if got := strings.Count(q, "UNION ALL"); got != 2 {
		t.Fatalf("holders query has %d UNION ALLs, want 2 (one per recursive loose index scan CTE)", got)
	}
	if got := strings.Count(q, "\n    UNION\n"); got != 2 {
		t.Fatalf("holders query has %d deduplicating UNIONs in candidates, want 2 separating the three arms", got)
	}
	for _, banned := range []string{"fact_records", facts.ReducerSupplyChainImpactFindingFactKind, "is_tombstone"} {
		if strings.Contains(q, banned) {
			t.Fatalf("holders query still reads the finding facts (%q)", banned)
		}
	}
	if strings.Contains(q, "OR support.") {
		t.Fatalf("holders query still ORs the three arms in one WHERE clause instead of unioning pair sets")
	}
}
