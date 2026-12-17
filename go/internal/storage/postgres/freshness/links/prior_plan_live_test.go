// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package linksfreshnessstore_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
)

// explainRebase plans statement (RebaseLinkSQL or a variant) for scopeID's
// g1 at the link's settings, inside a transaction it rolls back; prep runs
// first in the same transaction. With analyze the statement runs.
func (l *ledgerDB) explainRebase(t *testing.T, statement, scopeID string, analyze bool, prep ...string) string {
	t.Helper()
	tx := l.begin(t)
	defer func() { _ = tx.Rollback() }()
	for _, s := range append([]string{`SET LOCAL work_mem = '256MB'`, `SET LOCAL plan_cache_mode = force_custom_plan`}, prep...) {
		l.execTx(t, tx, s)
	}
	options := "FORMAT JSON"
	if analyze {
		options = "ANALYZE, BUFFERS, FORMAT JSON"
	}
	var plan string
	if err := tx.QueryRowContext(l.ctx, `EXPLAIN (`+options+`) `+statement,
		scopeID, scopeID+"-g1", linksfreshnessstore.DigestVersion, time.Now()).Scan(&plan); err != nil {
		t.Fatalf("explain rebase: %v", err)
	}
	return plan
}

// factRecordsPartitionLeaves are the 8 canonical LIST (domain_family) leaves
// created by migration 522. Storage parameters and pg_stat_user_tables
// autovacuum counters live on these leaves rather than the partitioned parent.
var factRecordsPartitionLeaves = []string{
	"fact_records_code", "fact_records_documentation", "fact_records_cloud_infra",
	"fact_records_identity_secrets", "fact_records_kubernetes_runtime",
	"fact_records_supply_chain", "fact_records_operations", "fact_records_reducer_derived",
}

func isScopeGenerationIndexName(name string) bool {
	return name == "fact_records_scope_generation_idx" ||
		name == "fact_records_scope_generation_keyset_idx" ||
		(strings.HasPrefix(name, "fact_records_") && strings.Contains(name, "_scope_id_generation_id_"))
}

// factRecordsFailure reports why a plan does not read the owning fact_records
// relation (monolithic fact_records pre-522, or fact_records_code post-522
// where all content_entity fixture rows reside) exactly once by a
// (scope_id, generation_id) index naming the scope and its g1.
func factRecordsFailure(nodes []planNode, scopeID string) string {
	accesses := accessesOf(nodes, "fact_records")
	if len(accesses) == 0 {
		accesses = accessesOf(nodes, "fact_records_code")
	}
	if len(accesses) != 1 {
		return fmt.Sprintf("%d fact_records scans, want exactly 1", len(accesses))
	}
	a := accesses[0]
	if !isScopeGenerationIndexName(a.indexName) ||
		!strings.Contains(a.indexCond, "scope_id = '"+scopeID+"'") || !strings.Contains(a.indexCond, "generation_id = '"+scopeID+"-g1'") {
		return fmt.Sprintf("fact_records read by %s %q cond %q", a.nodeType, a.indexName, a.indexCond)
	}
	// Any sibling leaf scan in a post-522 Append must also either use a
	// (scope_id, generation_id) index or be a zero-row empty-leaf probe.
	for _, leaf := range factRecordsPartitionLeaves {
		if leaf == "fact_records_code" {
			continue
		}
		for _, sib := range accessesOf(nodes, leaf) {
			if isScopeGenerationIndexName(sib.indexName) {
				continue
			}
			if sib.rows > 0 || sib.buffers > 0 {
				return fmt.Sprintf("sibling %s read by %s %q rows=%.0f buffers=%.0f", leaf, sib.nodeType, sib.indexName, sib.rows, sib.buffers)
			}
		}
	}
	return ""
}

// TestRebaseLinkPlanShape is G3 for the rebase statement (#7127 PR-3e,
// arbiter ruling arb-7127-3d "FOR THE COORDINATOR TO FILE" item 1), with the
// P1 class of arb-7127-g8, which it inherits from the shared diff and state
// move. For a 600-key and a 45,000-key scope among 20 filler scopes of 20,000
// state rows, and 20 noise scopes of 10,000 fact_records rows, under the four
// planted statistics states of the state table and both fact_records states
// (the empty template's statistics, then analyzed after the seed):
// fact_records is read once by a (scope_id, generation_id) index for the
// activating generation; the state delete is a Tid Scan; no Nested Loop
// rescans its inner side; the state side is read by the primary key's
// scope_id prefix. One analyzed run fires no trigger. REDs: a scope
// predicate on the delete target breaks (a), and without the fact_records
// (scope, generation) indexes G3 fails.
//
// Autovacuum is off on both tables and the seed order is fixed, so every plan
// is taken at planted statistics (#12592). With only the two scopes in
// fact_records, r45k's activating generation is half the table, and an
// autoanalyze taken after the r600 seed prices r600's generation at half the
// table too; at that estimate a sequential scan costs within 3% of the bitmap
// scan. The noise scopes keep each generation a minority of fact_records, as
// in production, and mirror TestLinkStatementPlanShape's G3 fixture. They are
// seeded first, so an analyze at any point sees r600's generation as a small
// share of the table.
func TestRebaseLinkPlanShape(t *testing.T) {
	l := openLedgerDB(t)
	l.disableAutovacuum(t, "fact_records", "changed_since_key_state")
	t.Cleanup(func() { _, _ = l.raw.ExecContext(l.ctx, `ANALYZE changed_since_key_state`) })
	for i := range 20 {
		noise := fmt.Sprintf("noise-%02d", i)
		l.seedScope(t, noise)
		l.seedGeneration(t, noise, noise+"-g0", false, "active", fixtureEpoch, time.Time{})
		l.seedBulkGeneration(t, noise, noise+"-g0", 10000, 0)
	}
	for i := range 20 {
		l.exec(t, `
INSERT INTO changed_since_key_state (scope_id, fact_category, stable_fact_key, fact_kind, state)
SELECT $1, 'content_entities', 'ent:' || k, 'content_entity', sha256(($1 || k)::bytea)
FROM generate_series(1, 20000) AS k`, fmt.Sprintf("filler-%02d", i))
	}
	w := linksfreshnessstore.NewLinkWriter(l.store)
	scopes := []struct {
		id   string
		keys int
	}{{"r600", 600}, {"r45k", 45000}}
	for _, scope := range scopes {
		l.seedRekeyScope(t, w, scope.id, scope.keys, scope.keys/10)
	}
	const anchor = "WHERE t.ctid = ANY"
	if !strings.Contains(linksfreshnessstore.RebaseLinkSQL, anchor) {
		t.Fatalf("RebaseLinkSQL has no %q; the planted RED cannot be built", anchor)
	}
	scopedDelete := strings.Replace(linksfreshnessstore.RebaseLinkSQL, anchor, "WHERE t.scope_id = $1 AND t.ctid = ANY", 1)

	for _, factStats := range []string{"fact_records at template statistics", "fact_records analyzed"} {
		if factStats == "fact_records analyzed" {
			l.exec(t, `ANALYZE fact_records`)
		}
		for _, scope := range scopes {
			l.rebasePlanShape(t, factStats, scope.id, scope.keys, scopedDelete)
		}
	}
	l.requireNoAutovacuum(t, "fact_records", "changed_since_key_state")
}

// rebasePlanShape checks one scope of TestRebaseLinkPlanShape under the four
// planted state-table statistics, then one analyzed run, then the G3 RED.
func (l *ledgerDB) rebasePlanShape(t *testing.T, factStats, scopeID string, keys int, scopedDelete string) {
	t.Helper()
	for _, state := range statsStates {
		l.plantStats(t, state, scopeID, keys)
		label := factStats + "/" + scopeID + "/" + state
		plan := l.explainRebase(t, linksfreshnessstore.RebaseLinkSQL, scopeID, false)
		failures, rows := planClassFailures(t, plan, state == "over")
		if state == "absent" && rows > 1 {
			t.Fatalf("%s: precondition not met, state side estimated at %.0f rows (want at most 1)", label, rows)
		}
		nodes, _ := planNodes(t, plan)
		if f := factRecordsFailure(nodes, scopeID); f != "" {
			failures = append(failures, "G3 "+f)
		}
		if len(failures) > 0 {
			t.Errorf("%s: RebaseLinkSQL breaks the plan class: %s", label, strings.Join(failures, "; "))
		} else {
			t.Logf("%s: plan class holds (state side estimated at %.0f rows)", label, rows)
		}
		if state != "absent" {
			continue
		}
		if red, _ := planClassFailures(t, l.explainRebase(t, scopedDelete, scopeID, false), false); !hasPrefix(red, "(a)") {
			t.Errorf("%s: the scoped delete passed (a); the gate cannot see it: %v", label, red)
		}
	}
	// One analyzed run at fresh statistics: no trigger fires, and the
	// fact_records access still holds with real row counts.
	label := factStats + "/" + scopeID
	l.plantStats(t, "fresh", scopeID, keys)
	nodes, triggers := planNodes(t, l.explainRebase(t, linksfreshnessstore.RebaseLinkSQL, scopeID, true))
	if f := factRecordsFailure(nodes, scopeID); f != "" || len(triggers) != 0 {
		t.Errorf("%s analyzed: %s; triggers %v", label, f, triggers)
	}
	for _, relation := range []string{"fact_records", "changed_since_key_state"} {
		for _, a := range accessesOf(nodes, relation) {
			t.Logf("%s analyzed: %s by %s %q cond %q, %.0f rows, %.0f buffers",
				label, relation, a.nodeType, a.indexName, a.indexCond, a.rows, a.buffers)
		}
	}
	// RED for G3: without the (scope, generation) indexes the access fails.
	red, _ := planNodes(t, l.explainRebase(t, linksfreshnessstore.RebaseLinkSQL, scopeID, false,
		`DROP INDEX fact_records_scope_generation_idx`, `DROP INDEX IF EXISTS fact_records_scope_generation_keyset_idx`))
	if f := factRecordsFailure(red, scopeID); f == "" {
		t.Errorf("%s: G3 passed with the fact_records indexes dropped; the check cannot fail", label)
	} else {
		t.Logf("%s: G3 RED with the fact_records indexes dropped: %s", label, f)
	}
}

// disableAutovacuum turns autovacuum off on each table, so a plan-shape test
// plans at the statistics it planted and not at the moment an autoanalyze ran
// (#12592). Post-522 fact_records is a partitioned parent (42809 on SET), so
// autovacuum is disabled on all 8 leaves instead.
func (l *ledgerDB) disableAutovacuum(t *testing.T, tables ...string) {
	t.Helper()
	for _, table := range tables {
		if table == "fact_records" {
			for _, leaf := range factRecordsPartitionLeaves {
				l.exec(t, `ALTER TABLE `+leaf+` SET (autovacuum_enabled = false)`)
			}
			continue
		}
		l.exec(t, `ALTER TABLE `+table+` SET (autovacuum_enabled = false)`)
	}
}

// requireNoAutovacuum fails when autovacuum vacuumed or analyzed any of the
// relations during the test. A plan-shape test plants its statistics; an
// autovacuum pass between the seed and a plan replaces them with whatever
// rows had committed at that moment (#12592). The guard reads the
// pg_stat_user_tables counters, so it fires only if an autovacuum pass ran
// on a listed table, which in practice means the ALTER was removed; it
// cannot catch a pass on another table or any other way statistics change.
func (l *ledgerDB) requireNoAutovacuum(t *testing.T, relations ...string) {
	t.Helper()
	for _, relation := range relations {
		targets := []string{relation}
		if relation == "fact_records" {
			targets = factRecordsPartitionLeaves
		}
		for _, target := range targets {
			var vacuums, analyzes int64
			if err := l.raw.QueryRowContext(l.ctx, `
SELECT autovacuum_count, autoanalyze_count FROM pg_stat_user_tables
WHERE schemaname = 'public' AND relname = $1`, target).Scan(&vacuums, &analyzes); err != nil {
				t.Fatalf("autovacuum counters of %s: %v", target, err)
			}
			if vacuums != 0 || analyzes != 0 {
				t.Errorf("%s: autovacuum ran %d vacuums and %d analyzes during the test; the planned statistics were not the planted ones",
					target, vacuums, analyzes)
			}
		}
	}
}
