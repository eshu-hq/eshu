// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// Seeded pairs for a CTE that names its columns, WITH name(col, ...) AS (...)
// (#11805). The name is a local binding inside the span that defines it, never
// a table, and a real table of the same name read outside that span, or read by
// the CTE's own non-recursive body, is still a table read.

// entitiesByKeysSQL has the shape of the statement listRepoEntitiesByKeys
// issues (query/content_reader_entities_by_ids.go).
const entitiesByKeysSQL = `
		WITH keys(relative_path, entity_type, entity_name, start_line, key_order) AS (
			VALUES ($2::text, $3::text, $4::text, $5::integer, 0)
		)
		SELECT hit.entity_id
		FROM keys
		JOIN LATERAL (
			SELECT entity_id FROM content_entities
			WHERE repo_id = $1 AND relative_path = keys.relative_path
			LIMIT 2
		) AS hit ON TRUE
		ORDER BY keys.key_order, hit.entity_id`

func storeSet(used audit.Used) []string {
	return slices.Sorted(maps.Keys(used.Stores))
}

func TestColumnListCTEIsALocalBindingNotATable(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		sql  string
		want []string
	}{
		"VALUES CTE with a column list over a content table": {
			sql:  entitiesByKeysSQL,
			want: []string{audit.StoreContentSearch},
		},
		"column list spanning lines with a space before it": {
			sql: `WITH picked (
				id,
				name
			) AS (SELECT id, name FROM workflow_runs)
			SELECT 1 FROM picked`,
			want: []string{audit.ReadTablePrefix + "workflow_runs"},
		},
		"several column-list CTEs, materialization hints, and a plain one": {
			sql: `WITH terms(term) AS MATERIALIZED (VALUES ($1)),
			ranked(term, score) AS NOT MATERIALIZED (SELECT term, 1 FROM terms),
			plain AS (SELECT term FROM ranked)
			SELECT r.id FROM plain JOIN workflow_runs r ON r.name = plain.term`,
			want: []string{audit.ReadTablePrefix + "workflow_runs"},
		},
		"recursive CTE with a column list reading itself": {
			sql: `WITH RECURSIVE walk(id, depth) AS (
				SELECT id, 0 FROM workflow_runs
				UNION ALL
				SELECT w.id, walk.depth + 1 FROM walk JOIN workflow_runs w ON w.parent_id = walk.id
			)
			SELECT id FROM walk`,
			want: []string{audit.ReadTablePrefix + "workflow_runs"},
		},
	}
	for name, tc := range cases {
		used := audit.Classify(audit.Statement{SQL: tc.sql})
		if got := storeSet(used); !slices.Equal(got, tc.want) || len(used.Unresolved) != 0 {
			t.Errorf("%s: stores = %v unresolved = %v, want only %v", name, got, used.Unresolved, tc.want)
		}
		if got := audit.UndeclaredFor("", tc.want, used); len(got) != 0 {
			t.Errorf("GREEN %s: the real reads, declared, still fail: %v", name, got)
		}
	}
}

func TestColumnListCTEDoesNotHideARealTableOfTheSameName(t *testing.T) {
	t.Parallel()
	const table = audit.ReadTablePrefix + "keys"
	cases := map[string]string{
		"a CTE body that reads its own name": `WITH keys(a) AS (SELECT a FROM keys)
			SELECT a FROM keys`,
		"a subquery CTE whose name is read outside the subquery": `SELECT 1
			FROM (WITH keys(a) AS (VALUES (1)) SELECT a FROM keys) AS q
			JOIN keys AS k ON TRUE`,
		"a plain subquery CTE whose name is read outside the subquery": `SELECT 1
			FROM (WITH keys AS (VALUES (1)) SELECT 1 FROM keys) AS q, keys AS k`,
	}
	for name, sql := range cases {
		used := audit.Classify(audit.Statement{SQL: sql})
		if got := audit.Undeclared([]string{audit.StoreContentSearch}, used); len(got) == 0 {
			t.Errorf("RED %s: the real keys table read was hidden by the CTE", name)
		}
		if got := audit.Undeclared([]string{table}, used); len(got) != 0 {
			t.Errorf("GREEN %s: the declared table read still fails: %v", name, got)
		}
	}
	// The CTE's scope ends with its statement: a later statement that reads a
	// table of the same name reads the table.
	used := audit.Classify(audit.Statement{SQL: entitiesByKeysSQL}, audit.Statement{SQL: `SELECT a FROM keys`})
	if _, ok := used.Stores[table]; !ok {
		t.Errorf("RED: a later statement's keys table read was dropped: %v", used.Stores)
	}
}

func TestColumnListCTEShadowingAStoreFailsClosed(t *testing.T) {
	t.Parallel()
	used := audit.Classify(audit.Statement{SQL: `WITH fact_records(payload) AS (VALUES (1))
		SELECT payload FROM fact_records`})
	if !slices.ContainsFunc(used.Unresolved, func(reason string) bool {
		return strings.Contains(reason, "CTE named fact_records shadows")
	}) {
		t.Fatalf("RED: a column-list CTE named fact_records was not reported as shadowing: %v", used.Unresolved)
	}
}

// TestCTEScopeFollowsPostgreSQLVisibility pins three PostgreSQL scope rules: a
// schema-qualified name always reads the real relation; without RECURSIVE a CTE
// is visible only to later siblings and the statement body, not to its own body
// or an earlier sibling; and RECURSIVE belongs to one WITH list, not to every
// WITH list in the statement.
func TestCTEScopeFollowsPostgreSQLVisibility(t *testing.T) {
	t.Parallel()
	keys, b, c := audit.ReadTablePrefix+"keys", audit.ReadTablePrefix+"b", audit.ReadTablePrefix+"c"
	w, k := audit.ReadTablePrefix+"w", audit.ReadTablePrefix+"k"
	cases := map[string]struct {
		sql  string
		want []string
	}{
		"a schema-qualified body read of the CTE's own name": {
			sql:  `WITH keys AS (SELECT a FROM public.keys) SELECT a FROM keys`,
			want: []string{keys},
		},
		"a schema-qualified read of a column-list CTE name": {
			sql:  `WITH k(a) AS (VALUES (1)) SELECT a FROM public.k`,
			want: []string{k},
		},
		"a schema-qualified read of a plain CTE name": {
			sql:  `WITH k AS (VALUES (1)) SELECT 1 FROM public.k`,
			want: []string{k},
		},
		"an earlier sibling reads a later column-list sibling's name": {
			sql:  `WITH a AS (SELECT x FROM b), b(x) AS (VALUES (1)) SELECT x FROM a`,
			want: []string{b},
		},
		"an earlier sibling reads a later plain sibling's name": {
			sql:  `WITH a AS (SELECT x FROM b), b AS (VALUES (1)) SELECT x FROM a`,
			want: []string{b},
		},
		"a nested non-recursive list inside a recursive statement": {
			sql: `WITH RECURSIVE w(id) AS (SELECT 1 UNION ALL SELECT id FROM w)
				SELECT 1 FROM w, (WITH keys(a) AS (SELECT a FROM keys) SELECT a FROM keys) q`,
			want: []string{keys},
		},
		"a nested recursive list does not make the outer list recursive": {
			sql: `WITH a AS (WITH RECURSIVE r AS (SELECT 1 UNION ALL SELECT * FROM r) SELECT * FROM r),
				b AS (SELECT * FROM c), c AS (VALUES (1))
				SELECT * FROM a, b`,
			want: []string{c},
		},
		"a recursive list sees a later sibling and itself": {
			sql: `WITH RECURSIVE a(x) AS (SELECT x FROM b UNION ALL SELECT x FROM a), b(x) AS (VALUES (1))
				SELECT x FROM a`,
			want: nil,
		},
		"a later sibling still binds an earlier one": {
			sql:  `WITH keys(a) AS (VALUES (1)), b AS (SELECT a FROM keys) SELECT a FROM b`,
			want: nil,
		},
	}
	for name, tc := range cases {
		used := audit.Classify(audit.Statement{SQL: tc.sql})
		if got := storeSet(used); !slices.Equal(got, tc.want) || len(used.Unresolved) != 0 {
			t.Errorf("%s: stores = %v unresolved = %v, want only %v", name, got, used.Unresolved, tc.want)
		}
	}
	// The recursive CTE w is a local binding, never the table w.
	used := audit.Classify(audit.Statement{SQL: `WITH RECURSIVE w(id) AS (SELECT 1 UNION ALL SELECT id FROM w) SELECT 1 FROM w`})
	if _, ok := used.Stores[w]; ok {
		t.Errorf("a recursive CTE read was reported as the table w: %v", used.Stores)
	}
}
