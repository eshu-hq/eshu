// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// Seeded pairs for the write rule (the #10880 arbiter ruling on
// operator.repository_catalog.lookup, writes): a recorded DML statement is
// unresolved unless a mutationWrites pin names it, and a pin exempts only the
// write's target.

const claimShape = `INSERT INTO admin_replay_requests (idempotency_key, request_fingerprint, status, created_at)
VALUES ($1, $2, $3, $4) ON CONFLICT (idempotency_key) DO UPDATE SET status = EXCLUDED.status RETURNING idempotency_key`

var claimPin = audit.NewMutationWrite(
	"INSERT INTO admin_replay_requests (idempotency_key, request_fingerprint, status, created_at)",
	"admin_replay_requests", "planted: the keyed claim")

func hasWriteReason(used audit.Used, target string) bool {
	return slices.ContainsFunc(used.Unresolved, func(reason string) bool {
		return strings.Contains(reason, "mutationWrites") && strings.Contains(reason, " "+target+")")
	})
}

func TestUnpinnedWriteIsUnresolvedUnderAnyDeclaration(t *testing.T) {
	t.Parallel()
	used := audit.ClassifyWithMutationWrites(nil, audit.Statement{SQL: claimShape})
	if !hasWriteReason(used, "admin_replay_requests") {
		t.Fatalf("RED: an unpinned INSERT was not unresolved: stores %v unresolved %v", used.Stores, used.Unresolved)
	}
	every := []string{
		"read_table:admin_replay_requests", audit.StoreGraph, audit.StoreContentSearch,
		audit.StoreFactRecordsCollector, audit.StoreFactRecordsReducer, statusFixed,
	}
	if got := audit.UndeclaredFor("", every, used); len(got) == 0 {
		t.Errorf("RED: an unpinned INSERT passed under %v", every)
	}
	pinned := audit.ClassifyWithMutationWrites([]audit.MutationWrite{claimPin}, audit.Statement{SQL: claimShape})
	if len(pinned.Stores) != 0 || len(pinned.Unresolved) != 0 {
		t.Errorf("GREEN: the pinned INSERT gave stores %v unresolved %v, want none", pinned.Stores, pinned.Unresolved)
	}
	if !claimPin.AppliedTo(audit.Statement{SQL: claimShape}) {
		t.Error("the pin does not report that it applied to its statement")
	}
}

func TestPinnedWriteExemptsOnlyItsTarget(t *testing.T) {
	t.Parallel()
	// INSERT ... SELECT from fact_records with a reducer kind still reads the
	// reducer store.
	insertSelect := audit.Statement{SQL: `INSERT INTO repository_reindex_requests (scope_id, requested_at)
SELECT f.scope_id, now() FROM fact_records AS f WHERE f.fact_kind = $1`, Args: []any{"reducer_planted"}}
	pin := audit.NewMutationWrite("INSERT INTO repository_reindex_requests", "repository_reindex_requests", "planted")
	used := audit.ClassifyWithMutationWrites([]audit.MutationWrite{pin}, insertSelect)
	if got := audit.Undeclared(nil, used); len(got) != 1 || got[0].Store != audit.StoreFactRecordsReducer {
		t.Errorf("RED: the pinned INSERT ... SELECT did not fail on exactly %s: %v", audit.StoreFactRecordsReducer, got)
	}
	if got := audit.Undeclared([]string{audit.StoreFactRecordsReducer}, used); len(got) != 0 {
		t.Errorf("GREEN: the pinned INSERT ... SELECT failed under %s: %v", audit.StoreFactRecordsReducer, got)
	}
	// A pinned DELETE FROM target is not a read of the target; an unpinned one
	// is unresolved; a DELETE ... USING source and a subquery of the target are
	// still reads.
	const deleteShape = `DELETE FROM repository_retirements AS r USING collector_instances c
WHERE r.scope_id = c.scope_id AND r.retirement_id IN (SELECT o.retirement_id FROM repository_retirements o WHERE o.state = $1)`
	deletePin := audit.NewMutationWrite("DELETE FROM repository_retirements", "repository_retirements", "planted")
	deleted := audit.ClassifyWithMutationWrites([]audit.MutationWrite{deletePin}, audit.Statement{SQL: deleteShape})
	want := []string{"read_table:collector_instances", "read_table:repository_retirements"}
	if got := storeSet(deleted); !slices.Equal(got, want) || len(deleted.Unresolved) != 0 {
		t.Errorf("pinned DELETE: stores %v unresolved %v, want %v (the USING source and the subquery, not the target)",
			got, deleted.Unresolved, want)
	}
	if bare := audit.ClassifyWithMutationWrites([]audit.MutationWrite{deletePin},
		audit.Statement{SQL: "DELETE FROM repository_retirements WHERE state = $1"}); len(bare.Stores) != 0 || len(bare.Unresolved) != 0 {
		t.Errorf("GREEN: a pinned DELETE FROM target read the target: stores %v unresolved %v", bare.Stores, bare.Unresolved)
	}
	if unpinned := audit.ClassifyWithMutationWrites(nil, audit.Statement{SQL: deleteShape}); !hasWriteReason(unpinned, "repository_retirements") {
		t.Errorf("RED: an unpinned DELETE was not unresolved: %v", unpinned.Unresolved)
	}
	// UPDATE ... FROM reads the FROM source; the target is exempt.
	update := audit.ClassifyWithMutationWrites([]audit.MutationWrite{audit.NewMutationWrite("UPDATE repository_retirements", "repository_retirements", "planted")},
		audit.Statement{SQL: "UPDATE repository_retirements AS r SET state = 'x' FROM collector_instances c WHERE c.scope_id = r.scope_id"})
	if got := storeSet(update); !slices.Equal(got, []string{"read_table:collector_instances"}) || len(update.Unresolved) != 0 {
		t.Errorf("pinned UPDATE ... FROM: stores %v unresolved %v, want only the FROM source", got, update.Unresolved)
	}
}

func TestWriteRuleFindsEveryDMLForm(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ sql, target string }{
		"data-modifying CTE":  {"WITH gone AS (DELETE FROM repository_retirements WHERE state = $1 RETURNING scope_id) SELECT count(*) FROM gone", "repository_retirements"},
		"after a WITH list":   {"WITH keys AS (SELECT 1 AS k) INSERT INTO runtime_ingester_control (ingester) SELECT k FROM keys", "runtime_ingester_control"},
		"UPDATE":              {"UPDATE ONLY admin_replay_requests SET status = $1 WHERE idempotency_key = $2", "admin_replay_requests"},
		"MERGE":               {"MERGE INTO admin_replay_requests t USING (SELECT 1 AS k) s ON t.k = s.k WHEN MATCHED THEN DELETE", "admin_replay_requests"},
		"TRUNCATE":            {"TRUNCATE TABLE admin_replay_requests", "admin_replay_requests"},
		"schema-qualified":    {"INSERT INTO public.admin_replay_requests (idempotency_key) VALUES ($1)", "admin_replay_requests"},
		"MERGE USING a table": {"MERGE INTO admin_replay_requests t USING collector_instances s ON t.k = s.k WHEN MATCHED THEN DO NOTHING", "admin_replay_requests"},
	} {
		used := audit.ClassifyWithMutationWrites(nil, audit.Statement{SQL: tc.sql})
		if !hasWriteReason(used, tc.target) {
			t.Errorf("RED %s: the write was not unresolved: stores %v unresolved %v", name, used.Stores, used.Unresolved)
		}
	}
	merge := audit.ClassifyWithMutationWrites([]audit.MutationWrite{audit.NewMutationWrite("MERGE INTO admin_replay_requests", "admin_replay_requests", "planted")},
		audit.Statement{SQL: "MERGE INTO admin_replay_requests t USING collector_instances s ON t.k = s.k WHEN MATCHED THEN DO NOTHING"})
	if got := storeSet(merge); !slices.Equal(got, []string{"read_table:collector_instances"}) || len(merge.Unresolved) != 0 {
		t.Errorf("pinned MERGE: stores %v unresolved %v, want the USING source as a read", got, merge.Unresolved)
	}
	// Reads that only look like writes: a row lock, an upsert action inside
	// a pinned INSERT, and a write word in a comment or a literal.
	for name, sql := range map[string]string{
		"FOR UPDATE":        "SELECT status FROM admin_replay_requests WHERE idempotency_key = $1 FOR UPDATE",
		"FOR NO KEY UPDATE": "SELECT status FROM admin_replay_requests FOR NO KEY UPDATE SKIP LOCKED",
		"comment":           "SELECT status FROM admin_replay_requests -- DELETE FROM admin_replay_requests",
		"literal":           "SELECT status FROM admin_replay_requests WHERE note = 'INSERT INTO x VALUES (1)'",
	} {
		used := audit.ClassifyWithMutationWrites(nil, audit.Statement{SQL: sql})
		if got := storeSet(used); !slices.Equal(got, []string{"read_table:admin_replay_requests"}) || len(used.Unresolved) != 0 {
			t.Errorf("%s: a read was misread as a write: stores %v unresolved %v", name, got, used.Unresolved)
		}
	}
	if upsert := audit.ClassifyWithMutationWrites([]audit.MutationWrite{claimPin}, audit.Statement{SQL: claimShape}); len(upsert.Unresolved) != 0 {
		t.Errorf("DO UPDATE SET in a pinned INSERT read as a second write: %v", upsert.Unresolved)
	}
	mergeUpdate := audit.ClassifyWithMutationWrites([]audit.MutationWrite{audit.NewMutationWrite("MERGE INTO admin_replay_requests", "admin_replay_requests", "planted")},
		audit.Statement{SQL: "MERGE INTO admin_replay_requests t USING (SELECT 1 AS k) s ON t.k = s.k WHEN MATCHED THEN UPDATE SET status = 'x'"})
	if len(mergeUpdate.Unresolved) != 0 {
		t.Errorf("THEN UPDATE SET in a pinned MERGE read as a second write: %v", mergeUpdate.Unresolved)
	}
	// A pin applies only to its target and only through SQL text.
	wrongTarget := audit.NewMutationWrite(claimPin.Statement(), "runtime_ingester_control", "planted")
	if used := audit.ClassifyWithMutationWrites([]audit.MutationWrite{wrongTarget}, audit.Statement{SQL: claimShape}); !hasWriteReason(used, "admin_replay_requests") {
		t.Errorf("RED: a pin naming another target exempted the write: %v", used.Unresolved)
	}
	commented := "INSERT INTO admin_replay_requests (k) VALUES ($1) -- " + claimPin.Statement()
	if used := audit.ClassifyWithMutationWrites([]audit.MutationWrite{claimPin}, audit.Statement{SQL: commented}); !hasWriteReason(used, "admin_replay_requests") {
		t.Errorf("RED: a pin fragment in a comment exempted the write: %v", used.Unresolved)
	}
	// A census fragment is never checked for writes.
	if census := audit.ClassifyCensusFragment(claimShape); len(census.Unresolved) != 0 {
		t.Errorf("census: a write fragment was unresolved: %v", census.Unresolved)
	}
}

// TestPinCoversOnlyTheWriteAtItsFragment is the seeded pair for the verb
// position rule: a pin exempts the write whose statement starts with its
// fragment, not every write to its target the statement makes. RED: a
// statement that claims the key in a data-modifying CTE and then deletes from
// the same table leaves the DELETE unresolved under the INSERT's pin. GREEN:
// the INSERT alone passes under the pin, and a pin for the DELETE exempts it.
func TestPinCoversOnlyTheWriteAtItsFragment(t *testing.T) {
	t.Parallel()
	const twoWrites = `WITH claimed AS (
  INSERT INTO admin_replay_requests (idempotency_key, request_fingerprint, status, created_at)
  VALUES ($1, $2, $3, $4) RETURNING idempotency_key)
DELETE FROM admin_replay_requests WHERE idempotency_key = $5`
	used := audit.ClassifyWithMutationWrites([]audit.MutationWrite{claimPin}, audit.Statement{SQL: twoWrites})
	if !slices.ContainsFunc(used.Unresolved, func(reason string) bool {
		return strings.Contains(reason, "(DELETE FROM admin_replay_requests)")
	}) {
		t.Errorf("RED: the INSERT's pin exempted the DELETE of the same target: unresolved %v", used.Unresolved)
	}
	if strings.Contains(strings.Join(used.Unresolved, "|"), "(INSERT INTO admin_replay_requests)") {
		t.Errorf("GREEN: the pinned INSERT is unresolved: %v", used.Unresolved)
	}
	deletePin := audit.NewMutationWrite("DELETE FROM admin_replay_requests WHERE", "admin_replay_requests", "planted")
	both := audit.ClassifyWithMutationWrites([]audit.MutationWrite{claimPin, deletePin}, audit.Statement{SQL: twoWrites})
	if len(both.Unresolved) != 0 || len(both.Stores) != 0 {
		t.Errorf("GREEN: both writes pinned gave stores %v unresolved %v, want none", both.Stores, both.Unresolved)
	}
}
