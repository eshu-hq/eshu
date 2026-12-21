// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// Seeded RED/GREEN pairs for the classifier and the subset check. Each RED case
// plants a read the declaration does not name and requires a violation; each
// GREEN case is the same read under a declaration that names it.

const reducerKindSQL = `
SELECT fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id
WHERE fact.fact_kind = 'reducer_supply_chain_impact_finding'`

func TestUndeclaredReducerReadFailsUnderGraphOnlyDeclaration(t *testing.T) {
	t.Parallel()
	used := audit.Classify(audit.Statement{SQL: reducerKindSQL})
	if got := audit.Undeclared([]string{audit.StoreGraph}, used); len(got) == 0 {
		t.Fatal("RED: a fact_records read of a reducer kind passed under a graph-only declaration")
	}
	if got := audit.Undeclared([]string{audit.StoreFactRecordsReducer}, used); len(got) != 0 {
		t.Fatalf("GREEN: declared reducer read still flagged: %v", got)
	}
}

func TestClassifyResolvesBindKindsAndSplitsReducerFromCollector(t *testing.T) {
	t.Parallel()
	sql := `SELECT fact_id FROM fact_records WHERE fact_kind = ANY($1::text[]) AND scope_id = $2`
	for name, args := range map[string][]any{
		"string slice":    {[]string{"vulnerability.cve", "reducer_ci_cd_run_correlation"}, "s"},
		"array wrapper":   {array.Of([]string{"vulnerability.cve", "reducer_ci_cd_run_correlation"}), "s"},
		"two binds apart": {array.Of([]string{"vulnerability.cve", "reducer_ci_cd_run_correlation"}), "s"},
	} {
		used := audit.Classify(audit.Statement{SQL: sql, Args: args})
		if _, ok := used.Stores[audit.StoreFactRecordsReducer]; !ok {
			t.Errorf("%s: reducer kind bound as an argument was not classified: %v", name, used.Stores)
		}
		if _, ok := used.Stores[audit.StoreFactRecordsCollector]; !ok {
			t.Errorf("%s: collector kind bound as an argument was not classified: %v", name, used.Stores)
		}
	}
	single := audit.Classify(audit.Statement{
		SQL:  `SELECT 1 FROM fact_records AS f WHERE f.fact_kind = $1`,
		Args: []any{"reducer_x"},
	})
	if _, ok := single.Stores[audit.StoreFactRecordsReducer]; !ok || len(single.Stores) != 1 {
		t.Errorf("fact_kind = $1 with a reducer kind classified as %v", single.Stores)
	}
}

func TestClassifyReportsAFactRecordsReadWithNoKindAsUnresolved(t *testing.T) {
	t.Parallel()
	used := audit.Classify(audit.Statement{SQL: `SELECT payload FROM fact_records WHERE scope_id = $1`})
	if len(used.Unresolved) != 1 {
		t.Fatalf("unresolved = %v, want the kindless fact_records read", used.Unresolved)
	}
	got := audit.Undeclared([]string{audit.StoreFactRecordsReducer, audit.StoreFactRecordsCollector}, used)
	if len(got) != 1 || got[0].Store != "unresolved" {
		t.Fatalf("a read the classifier cannot see must fail even under a broad declaration, got %v", got)
	}
}

func TestClassifyIgnoresCTEsStructuralJoinsCommentsAndLiterals(t *testing.T) {
	t.Parallel()
	sql := `
-- reads from fact_records in a comment only
WITH selected AS (
  SELECT scope_id FROM ingestion_scopes
), probe AS MATERIALIZED (
  SELECT 1 AS one FROM selected
)
SELECT w.canonical_key,
       'copied from fact_records' AS note,
       EXTRACT(EPOCH FROM now()) AS epoch
FROM supply_chain_impact_canonical_winners AS w
JOIN scope_generations AS generation ON generation.scope_id = w.winner_scope_id
JOIN probe ON TRUE
WHERE w.winner_scope_id IS DISTINCT FROM 'x'`
	used := audit.Classify(audit.Statement{SQL: sql})
	want := []string{audit.ReadTablePrefix + "supply_chain_impact_canonical_winners"}
	var got []string
	for store := range used.Stores {
		got = append(got, store)
	}
	if !slices.Equal(got, want) || len(used.Unresolved) != 0 {
		t.Fatalf("stores = %v unresolved = %v, want only %v", got, used.Unresolved, want)
	}
}

func TestClassifyMapsViewsContentTablesAndFunctions(t *testing.T) {
	t.Parallel()
	used := audit.Classify(
		audit.Statement{SQL: `SELECT digest FROM container_image_identity_current_supports WHERE image_ref = $1`},
		audit.Statement{SQL: `SELECT 1 FROM content_entities AS e JOIN unnest($1::text[]) AS u(v) ON TRUE`},
		audit.Statement{SQL: `SELECT * FROM container_image_identity_current_support_facts_for($1)`},
	)
	for _, want := range []string{
		audit.ReadTablePrefix + "container_image_identity_supports",
		audit.StoreContentSearch,
	} {
		if _, ok := used.Stores[want]; !ok {
			t.Errorf("missing %s in %v", want, used.Stores)
		}
	}
	if len(used.Stores) != 2 {
		t.Errorf("stores = %v, want exactly the view alias and the content token", used.Stores)
	}
}

func TestClassifyMapsRepositoryContentCoverageSummariesToContentSearch(t *testing.T) {
	t.Parallel()

	used := audit.Classify(audit.Statement{
		SQL: `SELECT file_count, entity_count FROM repository_content_coverage_summaries WHERE repo_id = $1`,
	})
	if _, ok := used.Stores[audit.StoreContentSearch]; !ok || len(used.Stores) != 1 || len(used.Unresolved) != 0 {
		t.Fatalf("stores = %v unresolved = %v, want only %s", used.Stores, used.Unresolved, audit.StoreContentSearch)
	}
}

func TestRecorderCapturesStatementsAndArgumentsInOrder(t *testing.T) {
	t.Parallel()
	recorder := &audit.Recorder{}
	ctx := context.Background()
	if _, err := recorder.QueryContext(ctx, "SELECT 1 FROM fact_records WHERE fact_kind = $1", "reducer_a"); err != nil {
		t.Fatal(err)
	}
	tx, err := recorder.BeginReadOnlySnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = tx.QueryRowContext(ctx, "SELECT 2 FROM ingestion_scopes")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	statements := recorder.Statements()
	if len(statements) != 2 || !strings.Contains(statements[0].SQL, "fact_records") ||
		statements[0].Args[0] != "reducer_a" || !strings.Contains(statements[1].SQL, "ingestion_scopes") {
		t.Fatalf("recorded = %#v", statements)
	}
	recorder.Reset()
	if len(recorder.Statements()) != 0 {
		t.Fatal("Reset left statements behind")
	}
}

// TestProjectedKindComparisonNamesNoReadKind is the seeded pair for R1 of the
// #10880 delta-union ruling: a fact_kind comparison in a projection (a bare
// boolean column, a CASE WHEN, a grouping parenthesis) shapes an output column
// and restricts no row, so its literal is not a kind the read selects. Before
// the rule each case attributed fact_records_reducer from the projected
// literal alone. The controls keep a comparison in a WHERE or ON grouping
// parenthesis, and a scalar subquery's own WHERE, as read kinds.
func TestProjectedKindComparisonNamesNoReadKind(t *testing.T) {
	t.Parallel()
	for name, statement := range map[string]audit.Statement{
		"bare boolean column":   {SQL: `SELECT f.fact_kind = 'reducer_x' AS is_reducer FROM fact_records AS f`},
		"CASE WHEN":             {SQL: `SELECT CASE WHEN f.fact_kind = 'reducer_x' THEN 1 ELSE 0 END FROM fact_records AS f`},
		"grouping parenthesis":  {SQL: `SELECT f.scope_id, (f.fact_kind = 'reducer_x' AND f.is_tombstone) FROM fact_records AS f`},
		"IN list in a CASE":     {SQL: `SELECT CASE WHEN f.fact_kind IN ('reducer_x', 'reducer_y') THEN 1 END FROM fact_records AS f`},
		"bind in a select list": {SQL: `SELECT f.fact_kind = $1 FROM fact_records AS f`, Args: []any{"reducer_x"}},
		// The review's P1-1 statement: only aggregate FILTERs name kinds.
		"aggregate FILTERs only": {SQL: filterLikeShape, Args: []any{"s"}},
	} {
		used := audit.Classify(statement)
		if len(used.Stores) != 0 || !slices.ContainsFunc(used.Unresolved, func(reason string) bool {
			return strings.Contains(reason, "no resolvable fact_kind")
		}) {
			t.Errorf("RED %s: a projected kind literal was read as a read kind: stores %v unresolved %v", name, used.Stores, used.Unresolved)
		}
	}
	for name, sql := range map[string]string{
		"WHERE grouping parenthesis": `SELECT 1 FROM fact_records AS f WHERE (f.fact_kind = 'reducer_x')`,
		"ON grouping parenthesis":    `SELECT 1 FROM ingestion_scopes AS s JOIN fact_records AS f ON (f.fact_kind = 'reducer_x')`,
		"scalar subquery's WHERE":    `SELECT (SELECT count(*) FROM fact_records AS f WHERE f.fact_kind = 'reducer_x') AS n`,
	} {
		used := audit.Classify(audit.Statement{SQL: sql})
		if got := storeSet(used); !slices.Equal(got, []string{audit.StoreFactRecordsReducer}) || len(used.Unresolved) != 0 {
			t.Errorf("GREEN %s: stores = %v unresolved = %v, want only %s", name, got, used.Unresolved, audit.StoreFactRecordsReducer)
		}
	}
}

// TestCensusFragmentKeepsProjectedKindLiterals pins that R1 applies to recorded
// statements only: a census fragment may be one piece of a statement whose
// clause words it cannot see, so its projected kind literal still attributes
// the kind, as before the rule.
func TestCensusFragmentKeepsProjectedKindLiterals(t *testing.T) {
	t.Parallel()
	used := audit.ClassifyCensusFragment(`SELECT CASE WHEN f.fact_kind = 'reducer_x' THEN 1 END FROM fact_records AS f`)
	if got := storeSet(used); !slices.Equal(got, []string{audit.StoreFactRecordsReducer}) || len(used.Unresolved) != 0 {
		t.Fatalf("census fragment: stores = %v unresolved = %v, want only %s", got, used.Unresolved, audit.StoreFactRecordsReducer)
	}
}

// TestKindInListMustHoldOnlyLiteralsAndBinds is the seeded pair for a
// fact_kind IN list with an element that is neither a string literal nor a
// bind (a subquery, a function call) or no element at all: it selects kinds
// the classifier cannot name, so it fails closed in a recorded statement and in
// a census fragment, which has no kind canary behind it. A list of only
// literals or only binds still attributes its kinds.
func TestKindInListMustHoldOnlyLiteralsAndBinds(t *testing.T) {
	t.Parallel()
	inList := func(reason string) bool { return strings.Contains(reason, "fact_kind IN list") }
	for name, sql := range map[string]string{
		"a literal and a subquery":      `SELECT 1 FROM fact_records WHERE fact_kind IN ('file', (SELECT k FROM t))`,
		"a literal and a function call": `SELECT 1 FROM fact_records WHERE fact_kind IN ('file', lower('REDUCER_X'))`,
		"empty parentheses":             `SELECT 1 FROM fact_records WHERE fact_kind = 'file' AND fact_kind IN ()`,
	} {
		if used := audit.Classify(audit.Statement{SQL: sql}); !slices.ContainsFunc(used.Unresolved, inList) {
			t.Errorf("RED %s: recorded: stores %v unresolved %v", name, used.Stores, used.Unresolved)
		}
		if used := audit.ClassifyCensusFragment(sql); !slices.ContainsFunc(used.Unresolved, inList) {
			t.Errorf("RED %s: census: stores %v unresolved %v", name, used.Stores, used.Unresolved)
		}
	}
	both := []string{audit.StoreFactRecordsCollector, audit.StoreFactRecordsReducer}
	for name, statement := range map[string]audit.Statement{
		"only literals": {SQL: `SELECT 1 FROM fact_records WHERE fact_kind IN ('file', 'reducer_x')`},
		"only binds":    {SQL: `SELECT 1 FROM fact_records WHERE fact_kind IN ($1, $2)`, Args: []any{"file", "reducer_x"}},
	} {
		used := audit.Classify(statement)
		if got := storeSet(used); !slices.Equal(got, both) || len(used.Unresolved) != 0 {
			t.Errorf("GREEN %s: stores = %v unresolved = %v, want only %v", name, got, used.Unresolved, both)
		}
	}
}

// TestClassifySupportsBackfillAliasSurvivesMigration545 pins the #12921
// Wave 4 classifier contract: supply_chain_impact_finding_supports_backfill
// (preserved for #12366) still aliases to the per-support read table, while
// supply_chain_impact_finding_supports_dirty (dropped by migration 545) is
// no longer aliased and falls through to its own read-table token.
func TestClassifySupportsBackfillAliasSurvivesMigration545(t *testing.T) {
	t.Parallel()
	backfill := audit.Classify(audit.Statement{SQL: `SELECT scope_id FROM supply_chain_impact_finding_supports_backfill WHERE scope_id = $1`})
	wantBackfill := audit.ReadTablePrefix + "supply_chain_impact_finding_supports"
	if _, ok := backfill.Stores[wantBackfill]; !ok || len(backfill.Stores) != 1 || len(backfill.Unresolved) != 0 {
		t.Fatalf("supports_backfill stores = %v unresolved = %v, want only %s", backfill.Stores, backfill.Unresolved, wantBackfill)
	}
	dirty := audit.Classify(audit.Statement{SQL: `SELECT scope_id FROM supply_chain_impact_finding_supports_dirty WHERE scope_id = $1`})
	wantDirty := audit.ReadTablePrefix + "supply_chain_impact_finding_supports_dirty"
	if _, ok := dirty.Stores[wantDirty]; !ok || len(dirty.Stores) != 1 || len(dirty.Unresolved) != 0 {
		t.Fatalf("supports_dirty stores = %v unresolved = %v, want only %s (no alias to the supports store)", dirty.Stores, dirty.Unresolved, wantDirty)
	}
	if _, ok := dirty.Stores[wantBackfill]; ok {
		t.Fatalf("supports_dirty must not alias to %s after migration 545: %v", wantBackfill, dirty.Stores)
	}
}
