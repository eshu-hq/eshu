// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// TestWinnersFullSweepRangeReadIsTheProbe pins ruling decision 3: the batch
// range statement reads the supports index once and stages the probe output
// itself, so the batch runs no second probe over the same identifiers.
func TestWinnersFullSweepRangeReadIsTheProbe(t *testing.T) {
	for name, stmt := range map[string]string{"first": winnersFullSweepFirstRangeSQL, "next": winnersFullSweepNextRangeSQL} {
		for _, want := range []string{
			"INSERT INTO " + winnersKeyedNarrowTable + " (fact_id, scope_id, generation_id)",
			"INSERT INTO " + winnersKeyedIdentsTable + " (package_id, repository_id, subject_digest, c0, advisory_id)",
			"LIMIT $1",
		} {
			if !strings.Contains(stmt, want) {
				t.Fatalf("%s range lacks %q", name, want)
			}
		}
		// One budgeted index read plus the oversize arm; never the shipped
		// whole-chunk probe text.
		if n := strings.Count(stmt, "FROM supply_chain_impact_finding_supports AS s"); n != 2 {
			t.Fatalf("%s range reads supports %d times, want 2 (budgeted read + oversize arm)", name, n)
		}
		if strings.Contains(stmt, "CROSS JOIN LATERAL") {
			t.Fatalf("%s range embeds a per-identifier probe", name)
		}
	}
}

// TestWinnersFullSweepRangeOrderMatchesTripleGuardIndex pins the ORDER BY and
// the row comparison to the migration 363 key expressions, so the budgeted
// read is an index range in index order.
func TestWinnersFullSweepRangeOrderMatchesTripleGuardIndex(t *testing.T) {
	order := "ORDER BY s.package_id, s.repository_id, s.subject_digest, COALESCE(NULLIF(s.cve_id, ''), NULLIF(s.advisory_id, ''), ''), s.advisory_id\n    LIMIT $1"
	for name, stmt := range map[string]string{"first": winnersFullSweepFirstRangeSQL, "next": winnersFullSweepNextRangeSQL} {
		if !strings.Contains(stmt, order) {
			t.Fatalf("%s range ORDER BY is not the triple-guard index order", name)
		}
	}
	lower := "WHERE ROW(s.package_id, s.repository_id, s.subject_digest, COALESCE(NULLIF(s.cve_id, ''), NULLIF(s.advisory_id, ''), ''), s.advisory_id) > ROW($2::text, $3::text, $4::text, $5::text, $6::text)"
	if !strings.Contains(winnersFullSweepNextRangeSQL, lower) {
		t.Fatalf("next range lacks the cursor row comparison")
	}
	if strings.Contains(winnersFullSweepFirstRangeSQL, "$2") {
		t.Fatalf("first range must take only the budget")
	}
}

// TestWinnersFullSweepRangeDrainsOnlyFactMarksInTheInterval pins the #11119
// drain criteria: both drains delete kind='fact' marks only, bounded to the
// batch interval (open on the last range), and never a scope mark.
func TestWinnersFullSweepRangeDrainsOnlyFactMarksInTheInterval(t *testing.T) {
	for name, stmt := range map[string]string{"first": winnersFullSweepFirstRangeSQL, "next": winnersFullSweepNextRangeSQL} {
		for _, table := range []string{"supply_chain_impact_winners_dirty_log", winnersStagingTable} {
			head := "DELETE FROM " + table + " AS d\n    WHERE d.kind = 'fact'\n      AND "
			if strings.Count(stmt, head) != 1 {
				t.Fatalf("%s range lacks the bounded fact drain of %s", name, table)
			}
		}
		if strings.Contains(stmt, "kind = 'scope'") {
			t.Fatalf("%s range touches scope marks", name)
		}
		if n := strings.Count(stmt, "(SELECT is_last FROM range_bounds) OR ROW(d.package_id"); n != 2 {
			t.Fatalf("%s range: %d drains carry the open-last-range upper bound, want 2", name, n)
		}
	}
	if n := strings.Count(winnersFullSweepNextRangeSQL, "ROW(d.package_id, d.repository_id, d.subject_digest, d.c0, d.advisory_id) > ROW($2::text"); n != 2 {
		t.Fatalf("next range: %d drains carry the cursor lower bound, want 2", n)
	}
}

// TestWinnersFullSweepRangeStagesStoredIdentsInTheInterval pins the stored
// arm: stored winners in the batch interval join the identifier set, so a
// stored-only key is deleted, and the last range's stored arm is open.
func TestWinnersFullSweepRangeStagesStoredIdentsInTheInterval(t *testing.T) {
	stored := "ROW(w.package_id, w.repository_id, w.subject_digest, " + winnersStoredIdentC0("w") + ", w.advisory_id)"
	for name, stmt := range map[string]string{"first": winnersFullSweepFirstRangeSQL, "next": winnersFullSweepNextRangeSQL} {
		if !strings.Contains(stmt, "FROM supply_chain_impact_canonical_winners AS w") {
			t.Fatalf("%s range has no stored arm", name)
		}
		if !strings.Contains(stmt, "(SELECT is_last FROM range_bounds) OR "+stored+" <=") {
			t.Fatalf("%s range stored arm lacks the open-last-range bound", name)
		}
	}
}
