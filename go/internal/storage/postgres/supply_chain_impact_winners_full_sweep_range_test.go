// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// winnersFullSweepRanges are both rendered range statements by name.
func winnersFullSweepRanges() map[string]string {
	return map[string]string{"first": winnersFullSweepFirstRangeSQL, "next": winnersFullSweepNextRangeSQL}
}

// winnersFullSweepCTE returns the body of one CTE of the range statement, so
// a test pins the clause in the CTE that owns it, not anywhere in the text.
func winnersFullSweepCTE(t *testing.T, stmt, name string) string {
	t.Helper()
	head := name + " AS "
	i := strings.Index(stmt, head)
	if i < 0 {
		t.Fatalf("range statement has no CTE %s", name)
	}
	body := stmt[i+len(head):]
	if j := strings.Index(body, "\n),\n"); j >= 0 {
		return body[:j]
	}
	return body
}

// TestWinnersFullSweepRangeReadIsTheProbe pins ruling decision 3: the batch
// range statement reads the supports index once and stages the probe output
// itself, so the batch runs no second probe over the same identifiers.
func TestWinnersFullSweepRangeReadIsTheProbe(t *testing.T) {
	for name, stmt := range winnersFullSweepRanges() {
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
	for name, stmt := range winnersFullSweepRanges() {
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

// TestWinnersFullSweepRangeDrainsOnlyFactMarksOfTheDirtyLog pins the drain:
// the dirty log only (staging folds through the bounded collapse first, M5),
// kind='fact' only, and the two interval arms gated on is_last so the upper
// bound stays an index condition (review P2-2).
func TestWinnersFullSweepRangeDrainsOnlyFactMarksOfTheDirtyLog(t *testing.T) {
	for name, stmt := range winnersFullSweepRanges() {
		if strings.Contains(stmt, "DELETE FROM "+winnersStagingTable) {
			t.Fatalf("%s range deletes staging; staging folds through the bounded collapse", name)
		}
		// The NVD trip tally (winnersDirtyTallyCTEs) names the scope-row
		// predicate over the deleted rows; outside it no clause may.
		if !strings.Contains(stmt, winnersDirtyTallyCTEs) {
			t.Fatalf("%s range drains without the NVD trip tally", name)
		}
		if strings.Contains(strings.Replace(stmt, winnersDirtyTallyCTEs, "", 1), "kind = 'scope'") {
			t.Fatalf("%s range touches scope marks", name)
		}
		mid := winnersFullSweepCTE(t, stmt, "drained_mid")
		last := winnersFullSweepCTE(t, stmt, "drained_last")
		for arm, body := range map[string]string{"mid": mid, "last": last} {
			if !strings.Contains(body, "DELETE FROM supply_chain_impact_winners_dirty_log AS d\n    WHERE d.kind = 'fact'\n      AND ") {
				t.Fatalf("%s range %s drain is not a fact-only dirty-log delete", name, arm)
			}
			if strings.Contains(body, " OR ") {
				t.Fatalf("%s range %s drain ORs its gate into the bound: the bound becomes a filter", name, arm)
			}
		}
		if !strings.Contains(mid, "(SELECT NOT is_last FROM range_bounds)") ||
			!strings.Contains(mid, "ROW(d.package_id, d.repository_id, d.subject_digest, d.c0, d.advisory_id) <= ROW((SELECT hi_package_id FROM range_bounds)") {
			t.Fatalf("%s range mid drain lacks the NOT is_last gate or the inclusive upper bound", name)
		}
		if !strings.Contains(last, "(SELECT is_last FROM range_bounds)") || strings.Contains(last, "<=") {
			t.Fatalf("%s range last drain must be gated on is_last and open above", name)
		}
	}
	for _, arm := range []string{"drained_mid", "drained_last"} {
		body := winnersFullSweepCTE(t, winnersFullSweepNextRangeSQL, arm)
		if !strings.Contains(body, "ROW(d.package_id, d.repository_id, d.subject_digest, d.c0, d.advisory_id) > ROW($2::text") {
			t.Fatalf("next range %s drain lacks the cursor lower bound", arm)
		}
	}
}

// TestWinnersFullSweepRangeStagesStoredIdentsInTheInterval pins the stored
// arm: stored winners in the batch interval join the identifier set, so a
// stored-only key is deleted, through two gated arms (closed and open last).
func TestWinnersFullSweepRangeStagesStoredIdentsInTheInterval(t *testing.T) {
	stored := "ROW(w.package_id, w.repository_id, w.subject_digest, " + winnersStoredIdentC0("w") + ", w.advisory_id)"
	for name, stmt := range winnersFullSweepRanges() {
		body := winnersFullSweepCTE(t, stmt, "staged_idents")
		if n := strings.Count(body, "FROM supply_chain_impact_canonical_winners AS w"); n != 2 {
			t.Fatalf("%s range has %d stored arms, want 2", name, n)
		}
		if !strings.Contains(body, "(SELECT NOT is_last FROM range_bounds)") ||
			!strings.Contains(body, stored+" <= ROW((SELECT hi_package_id FROM range_bounds)") {
			t.Fatalf("%s range stored arm lacks the closed (lo, hi] arm", name)
		}
		if !strings.Contains(body, "WHERE (SELECT is_last FROM range_bounds)") {
			t.Fatalf("%s range stored arm lacks the open last arm", name)
		}
	}
}

// TestWinnersFullSweepRangeCutRules pins each interval rule to the CTE that
// owns it. Every clause here is one #11119 review mutant that survived the
// earlier tests:
//
//   - the new cursor is the identifier below the tail when one exists, the
//     tail only for an oversize range; picking the tail would split one
//     identifier across two batches (ruling decision 2);
//   - the tail is the highest identifier read (DESC), and the identifier
//     below it is the highest one strictly below (DESC, <);
//   - is_last is strictly fewer entries than the budget: <= would end the
//     sweep on a full batch and leave the drains and the stored arm open;
//   - oversize is a full budget with no identifier below the tail;
//   - the kept copies run up to and including the new cursor: < would drop
//     the boundary identifier's copies while the cursor moves past it.
func TestWinnersFullSweepRangeCutRules(t *testing.T) {
	for name, stmt := range winnersFullSweepRanges() {
		bounds := winnersFullSweepCTE(t, stmt, "range_bounds")
		for i, column := range winnersAuditRangeIdentColumns {
			want := "CASE WHEN b.present THEN b." + column + " ELSE t." + column + " END AS " + winnersAuditRangeBoundColumns[i]
			if !strings.Contains(bounds, want) {
				t.Fatalf("%s range_bounds lacks %q", name, want)
			}
		}
		for _, want := range []string{"c.n < $1 AS is_last", "(c.n >= $1 AND b.present IS NULL) AS oversize"} {
			if !strings.Contains(bounds, want) {
				t.Fatalf("%s range_bounds lacks %q", name, want)
			}
		}
		tail := winnersFullSweepCTE(t, stmt, "range_tail")
		if !strings.Contains(tail, "ORDER BY i_package_id DESC, i_repository_id DESC, i_subject_digest DESC, i_c0 DESC, i_advisory_id DESC\n    LIMIT 1") {
			t.Fatalf("%s range_tail is not the highest identifier read", name)
		}
		below := winnersFullSweepCTE(t, stmt, "range_below_tail")
		raw := "ROW(r.i_package_id, r.i_repository_id, r.i_subject_digest, r.i_c0, r.i_advisory_id)"
		if !strings.Contains(below, raw+" < ROW(t.i_package_id, t.i_repository_id, t.i_subject_digest, t.i_c0, t.i_advisory_id)") ||
			!strings.Contains(below, "ORDER BY r.i_package_id DESC, r.i_repository_id DESC, r.i_subject_digest DESC, r.i_c0 DESC, r.i_advisory_id DESC") {
			t.Fatalf("%s range_below_tail is not the highest identifier strictly below the tail", name)
		}
		copies := winnersFullSweepCTE(t, stmt, "range_copies")
		if !strings.Contains(copies, "((SELECT is_last FROM range_bounds) OR "+raw+" <= ROW((SELECT hi_package_id FROM range_bounds)") {
			t.Fatalf("%s range_copies does not keep copies up to and including the new cursor", name)
		}
		if !strings.Contains(copies, "WHERE (SELECT NOT oversize FROM range_bounds)") ||
			!strings.Contains(copies, "WHERE (SELECT oversize FROM range_bounds)\n      AND s.package_id = (SELECT hi_package_id FROM range_bounds)") {
			t.Fatalf("%s range_copies lacks the oversize split", name)
		}
	}
}

// TestWinnersFullSweepRangeArgs pins the binding: the opening range takes the
// budget only; every later range takes the budget and the five cursor parts.
func TestWinnersFullSweepRangeArgs(t *testing.T) {
	if got := winnersFullSweepRangeSQL(nil); got != winnersFullSweepFirstRangeSQL {
		t.Fatalf("nil cursor must run the opening range")
	}
	if got := winnersFullSweepRangeArgs(7, nil); len(got) != 1 || got[0] != int64(7) {
		t.Fatalf("opening range args = %v, want [7]", got)
	}
	c := &WinnersAuditRangeIdent{"p", "r", "d", "c", "a"}
	if got := winnersFullSweepRangeSQL(c); got != winnersFullSweepNextRangeSQL {
		t.Fatalf("set cursor must run the cursor range")
	}
	got := winnersFullSweepRangeArgs(7, c)
	want := []any{int64(7), "p", "r", "d", "c", "a"}
	if len(got) != len(want) {
		t.Fatalf("cursor range args = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("cursor range arg %d = %v, want %v", i, got[i], want[i])
		}
	}
}
