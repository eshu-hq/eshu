// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package indexretention_test

import (
	"fmt"
	"testing"
)

// cascadeOrder names the order in which deleting an ingestion_scopes row
// fires its ON DELETE CASCADE foreign keys. PostgreSQL fires the referential
// triggers of one event in trigger-name order, and each name embeds the
// constraint oid, so the order is the order the foreign keys were created in.
// That differs by install history, so the purge-versus-drain proof runs under
// both:
//
//   - the upgraded-install order is what a database that adopted the squashed
//     baseline through the zero-DDL ledger keeps from its pre-squash
//     migrations: scope_generations first, then the search index tables;
//   - the fresh-install order is what a database bootstrapped from the
//     squashed baseline gets: the search index tables first, scope_generations
//     last.
type cascadeOrder struct {
	// name labels the subtest.
	name string
	// generationsFirst is whether the scope_generations key fires before the
	// search index documents key.
	generationsFirst bool
}

var (
	// cascadeUpgradedOrder is the upgraded-install order.
	cascadeUpgradedOrder = cascadeOrder{name: "upgraded install, scope_generations cascades first", generationsFirst: true}
	// cascadeFreshOrder is the fresh-install order.
	cascadeFreshOrder = cascadeOrder{name: "fresh install, search index tables cascade first", generationsFirst: false}
)

// searchIndexScopeForeignKeyTables are the search index tables whose scope_id
// key cascades from ingestion_scopes, in the order the pre-squash migrations
// created them.
var searchIndexScopeForeignKeyTables = []string{
	"eshu_search_index_documents",
	"eshu_search_index_terms",
	"eshu_search_index_stats",
}

// useCascadeOrder puts the fixture's database in order and fails the test
// when the resulting cascade order is not the one order names, so a later
// drift in the baseline's foreign key order fails here instead of silently
// changing what the proof exercises.
//
// The fresh-install order is the bootstrap's own, so it is only checked. The
// upgraded-install order is built by dropping and re-adding the three search
// index scope keys, with the definition they have in the baseline, in the
// order documents, terms, stats: each re-created key takes a newer oid than
// the scope_generations key, so scope_generations fires first.
func (f *liveFixture) useCascadeOrder(t *testing.T, order cascadeOrder) {
	t.Helper()
	if order.generationsFirst {
		for _, table := range searchIndexScopeForeignKeyTables {
			key := table + "_scope_id_fkey"
			f.exec(t, fmt.Sprintf(`ALTER TABLE %s DROP CONSTRAINT %s`, table, key))
			f.exec(t, fmt.Sprintf(
				`ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (scope_id) REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE`,
				table, key))
		}
	}
	got := f.generationsCascadeBeforeDocuments(t)
	if got != order.generationsFirst {
		t.Fatalf("cascade order precondition for %q: scope_generations fires before the documents key = %v, want %v",
			order.name, got, order.generationsFirst)
	}
}

// generationsCascadeBeforeDocuments reports whether the scope_generations
// foreign key's cascade-delete trigger on ingestion_scopes fires before the
// search index documents key's, reading the trigger names PostgreSQL orders
// by.
func (f *liveFixture) generationsCascadeBeforeDocuments(t *testing.T) bool {
	t.Helper()
	rows, err := f.db.QueryContext(f.ctx, `
SELECT constraint_row.conrelid::regclass::text
FROM pg_trigger AS trigger_row
JOIN pg_constraint AS constraint_row ON constraint_row.oid = trigger_row.tgconstraint
WHERE trigger_row.tgrelid = 'ingestion_scopes'::regclass
  AND constraint_row.confrelid = 'ingestion_scopes'::regclass
  AND trigger_row.tgfoid = '"RI_FKey_cascade_del"'::regproc
  AND constraint_row.conrelid::regclass::text IN ('scope_generations', 'eshu_search_index_documents')
ORDER BY trigger_row.tgname`)
	if err != nil {
		t.Fatalf("read the ingestion_scopes cascade-delete trigger order: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var fired []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			t.Fatalf("scan cascade-delete trigger: %v", err)
		}
		fired = append(fired, table)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate cascade-delete triggers: %v", err)
	}
	if len(fired) != 2 {
		t.Fatalf("cascade-delete triggers on ingestion_scopes for scope_generations and documents = %v, want one each", fired)
	}
	return fired[0] == "scope_generations"
}
