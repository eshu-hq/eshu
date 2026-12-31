// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
)

var planRelationPattern = regexp.MustCompile(`\bon (fact_records(?:_[a-z_]+)?)\b`)

// planLeaves returns the sorted distinct fact_records relations a plan scans.
func planLeaves(plan string) []string {
	seen := map[string]struct{}{}
	for _, m := range planRelationPattern.FindAllStringSubmatch(plan, -1) {
		seen[m[1]] = struct{}{}
	}
	leaves := make([]string, 0, len(seen))
	for leaf := range seen {
		leaves = append(leaves, leaf)
	}
	slices.Sort(leaves)
	return leaves
}

func explain(t testing.TB, ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, statement string, args ...any,
) string {
	t.Helper()
	rows, err := q.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, SUMMARY OFF) "+statement, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	return strings.Join(lines, "\n")
}

// TestActiveReadPrunesPartitionsAndUsesActiveFactKindIndexLive is the #13745
// plan proof. For one kind per domain family it runs EXPLAIN (ANALYZE,
// BUFFERS) on the exact statement the reader sends and requires that the plan
// scans only that family's leaf, through the new partial index, with no
// sequential scan of any fact_records relation, under a custom plan and under
// a forced generic plan, for the first page and for a mid-keyspace page.
func TestActiveReadPrunesPartitionsAndUsesActiveFactKindIndexLive(t *testing.T) {
	db := openLiveDB(t)
	kinds := map[string]string{}
	var seeded []string
	for _, family := range liveFamilies {
		kinds[family] = kindForFamily(t, family)
		seeded = append(seeded, kinds[family])
	}
	seedBulk(t, db, seeded)
	ctx := context.Background()

	firstPage := func(kind string) []any {
		return []any{kind, emptyCursor.scopeID, emptyCursor.generationID, emptyCursor.observedAt, emptyCursor.factID, 5000}
	}
	midPage := func(kind string) []any {
		return []any{kind, "scope-00300", "gen-00300-2", time.Date(2026, 1, 1, 0, 2, 0, 0, time.UTC), "", 5000}
	}

	for family, kind := range kinds {
		statement := activeQuery(kind)
		wantLeaf := "fact_records_" + family
		wantIndex := wantLeaf + "_active_fact_kind_idx"
		for name, args := range map[string][]any{"first_page": firstPage(kind), "mid_page": midPage(kind)} {
			t.Run(family+"/custom_plan/"+name, func(t *testing.T) {
				plan := explain(t, ctx, db, statement, append([]any{overlay.QueryExecMode}, args...)...)
				t.Logf("EXPLAIN (ANALYZE, BUFFERS) %s %s custom plan:\n%s", kind, name, plan)
				assertPruned(t, plan, wantLeaf, wantIndex)
			})
			t.Run(family+"/generic_plan/"+name, func(t *testing.T) {
				conn, err := db.Conn(ctx)
				if err != nil {
					t.Fatalf("conn: %v", err)
				}
				defer func() { _ = conn.Close() }()
				mustConnExec(t, conn, "DEALLOCATE ALL")
				mustConnExec(t, conn, "SET plan_cache_mode = force_generic_plan")
				defer func() {
					mustConnExec(t, conn, "RESET plan_cache_mode")
					mustConnExec(t, conn, "DEALLOCATE ALL")
				}()
				mustConnExec(t, conn, "PREPARE active_read AS "+statement)
				plan := explainExecute(t, ctx, conn, args)
				t.Logf("EXPLAIN (ANALYZE, BUFFERS) %s %s generic plan:\n%s", kind, name, plan)
				assertPruned(t, plan, wantLeaf, wantIndex)
			})
		}
	}

	t.Run("control_unmapped_kind_binds_all_eight_families", func(t *testing.T) {
		plan := explain(t, ctx, db, activeQuery("no.such.kind"), append([]any{overlay.QueryExecMode}, firstPage("no.such.kind")...)...)
		if leaves := planLeaves(plan); len(leaves) < 8 {
			t.Fatalf("control plan scans %d fact_records relations, want all 8 families so the pruning assertions can fail:\n%s", len(leaves), plan)
		}
	})

	for family, kind := range kinds {
		wantLeaf := "fact_records_" + family
		baseScopes := make([]string, 0, 40)
		baseGens := make([]string, 0, 40)
		for i := 1; i <= 40; i++ {
			baseScopes = append(baseScopes, fmt.Sprintf("scope-%05d", i))
			baseGens = append(baseGens, fmt.Sprintf("gen-%05d-1", i))
		}
		baseArgs := []any{kind, emptyCursor.scopeID, emptyCursor.generationID, emptyCursor.observedAt, emptyCursor.factID, 5000, baseScopes, baseGens}
		scopeArgs := []any{kind, "scope-00001", "gen-00001-2", emptyCursor.observedAt, emptyCursor.factID, 5000}
		t.Run(family+"/base_custom", func(t *testing.T) {
			plan := explain(t, ctx, db, baseQuery(kind), append([]any{overlay.QueryExecMode}, baseArgs...)...)
			t.Logf("EXPLAIN (ANALYZE, BUFFERS) base %s custom plan:\n%s", kind, plan)
			if strings.Contains(plan, "Seq Scan on fact_records") {
				t.Fatalf("base plan sequentially scans a fact_records relation:\n%s", plan)
			}
			if leaves := planLeaves(plan); !slices.Equal(leaves, []string{wantLeaf}) {
				t.Fatalf("base plan scans %v, want only %s:\n%s", leaves, wantLeaf, plan)
			}
		})
		t.Run(family+"/scope_custom", func(t *testing.T) {
			plan := explain(t, ctx, db, scopeQuery(kind), append([]any{overlay.QueryExecMode}, scopeArgs...)...)
			t.Logf("EXPLAIN (ANALYZE, BUFFERS) scope %s custom plan:\n%s", kind, plan)
			assertNoSeqScanOrSort(t, plan, wantLeaf)
		})
	}
}

// activeFactsByKindLateralQuery is a test-only page-1 LATERAL probe for the
// 10-generation skew comparison. It is not a production pager.
const activeFactsByKindLateralQuery = `
SELECT` + factColumns + `
FROM ingestion_scopes AS scope
JOIN LATERAL (
    SELECT fact.*
    FROM fact_records AS fact
    WHERE ` + liveKindPredicate + `
      AND fact.scope_id = scope.scope_id
      AND fact.generation_id = scope.active_generation_id
      AND (fact.observed_at, fact.fact_id) > ($4::timestamptz, $5::text)
      AND EXISTS (
          SELECT 1
          FROM scope_generations AS generation
          WHERE generation.generation_id = scope.active_generation_id
            AND generation.scope_id = scope.scope_id
            AND generation.status = 'active')
    ORDER BY fact.observed_at ASC, fact.fact_id ASC
) AS fact ON true
WHERE scope.active_generation_id IS NOT NULL
  AND (scope.scope_id, scope.active_generation_id, fact.observed_at, fact.fact_id)
      > ($2::text, $3::text, $4::timestamptz, $5::text)
ORDER BY scope.scope_id ASC, fact.generation_id ASC, fact.observed_at ASC, fact.fact_id ASC
LIMIT $6
`

// TestActiveReadTenGenerationSkewPlanLive compares the shipped correlated
// SubPlan active read with an ordered active-scope LATERAL probe under 10
// superseded generations plus one active generation per scope.
func TestActiveReadTenGenerationSkewPlanLive(t *testing.T) {
	db := openLiveDB(t)
	kind := kindForFamily(t, "code")
	seedSkew(t, db, kind, 40, 10)
	ctx := context.Background()
	args := []any{kind, emptyCursor.scopeID, emptyCursor.generationID, emptyCursor.observedAt, emptyCursor.factID, 5000}
	subPlan := explain(t, ctx, db, activeQuery(kind), append([]any{overlay.QueryExecMode}, args...)...)
	lateralSQL := narrowed(activeFactsByKindLateralQuery, kind)
	lateral := explain(t, ctx, db, lateralSQL, append([]any{overlay.QueryExecMode}, args...)...)
	if lateral == "" {
		t.Fatalf("empty LATERAL plan for:\n%s", lateralSQL)
	}
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) 10-gen skew SubPlan:\n%s", subPlan)
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) 10-gen skew LATERAL:\n%s", lateral)
	if strings.Contains(subPlan, "Seq Scan on fact_records") {
		t.Fatalf("SubPlan sequentially scans fact_records:\n%s", subPlan)
	}
	if strings.Contains(lateral, "Seq Scan on fact_records") {
		t.Fatalf("LATERAL sequentially scans fact_records:\n%s", lateral)
	}
}

func seedSkew(t testing.TB, db *sql.DB, kind string, scopes, superseded int) {
	t.Helper()
	mustExec(t, db, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		SELECT 'skew-' || lpad(s::text, 5, '0'), 'repository', 'git', 'skew-' || lpad(s::text, 5, '0'), 'git', 'p', now(), now(), 'active',
		       'skew-gen-' || lpad(s::text, 5, '0') || '-' || ($2 + 1)
		FROM generate_series(1, $1) s`, scopes, superseded)
	mustExec(t, db, `INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		SELECT 'skew-gen-' || lpad(s::text, 5, '0') || '-' || g, 'skew-' || lpad(s::text, 5, '0'), 'snapshot', now(), now(),
		       CASE WHEN g = $2 + 1 THEN 'active' ELSE 'superseded' END, now()
		FROM generate_series(1, $1) s, generate_series(1, $2 + 1) g`, scopes, superseded)
	mustExec(t, db, `INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone)
		SELECT $1 || '/' || lpad(s::text, 5, '0') || '/' || g || '/' || lpad(i::text, 3, '0'),
		       'skew-' || lpad(s::text, 5, '0'), 'skew-gen-' || lpad(s::text, 5, '0') || '-' || g,
		       $1, fact_domain_family($1), $1 || '/' || i, 'git', $1 || '/' || i,
		       timestamptz '2026-01-01 00:00:00+00' + ((i % 5) || ' minutes')::interval, now(),
		       FALSE
		FROM generate_series(1, $2) s, generate_series(1, $3 + 1) g, generate_series(1, 8) i`,
		kind, scopes, superseded)
	mustExec(t, db, `ANALYZE ingestion_scopes`)
	mustExec(t, db, `ANALYZE scope_generations`)
	mustExec(t, db, `ANALYZE fact_records`)
}

func assertPruned(t *testing.T, plan, wantLeaf, wantIndex string) {
	t.Helper()
	if strings.Contains(plan, "Seq Scan on fact_records") {
		t.Fatalf("plan sequentially scans a fact_records relation:\n%s", plan)
	}
	if leaves := planLeaves(plan); !slices.Equal(leaves, []string{wantLeaf}) {
		t.Fatalf("plan scans %v, want only %s (domain_family pruning):\n%s", leaves, wantLeaf, plan)
	}
	if !strings.Contains(plan, wantIndex) {
		t.Fatalf("plan does not use %s:\n%s", wantIndex, plan)
	}
	if strings.Contains(plan, "Sort") {
		t.Fatalf("plan contains a Sort node:\n%s", plan)
	}
}

func assertNoSeqScanOrSort(t *testing.T, plan, wantLeaf string) {
	t.Helper()
	if strings.Contains(plan, "Seq Scan on fact_records") {
		t.Fatalf("plan sequentially scans a fact_records relation:\n%s", plan)
	}
	if leaves := planLeaves(plan); !slices.Equal(leaves, []string{wantLeaf}) {
		t.Fatalf("plan scans %v, want only %s (domain_family pruning):\n%s", leaves, wantLeaf, plan)
	}
	if strings.Contains(plan, "Sort") {
		t.Fatalf("plan contains a Sort node:\n%s", plan)
	}
}

func mustConnExec(t testing.TB, conn *sql.Conn, statement string) {
	t.Helper()
	if _, err := conn.ExecContext(context.Background(), statement); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

// explainExecute runs the prepared statement with args inlined as SQL
// literals: EXPLAIN EXECUTE takes no bind parameters.
func explainExecute(t testing.TB, ctx context.Context, conn *sql.Conn, args []any) string {
	t.Helper()
	literals := make([]string, len(args))
	for i, arg := range args {
		switch v := arg.(type) {
		case string:
			literals[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
		case time.Time:
			literals[i] = "'" + v.UTC().Format("2006-01-02 15:04:05.999999-07") + "'::timestamptz"
		case int:
			literals[i] = fmt.Sprint(v)
		case []string:
			quoted := make([]string, len(v))
			for j, item := range v {
				quoted[j] = "'" + strings.ReplaceAll(item, "'", "''") + "'"
			}
			literals[i] = "ARRAY[" + strings.Join(quoted, ",") + "]::text[]"
		default:
			t.Fatalf("unsupported plan argument %T", arg)
		}
	}
	rows, err := conn.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, SUMMARY OFF) EXECUTE active_read("+strings.Join(literals, ", ")+")")
	if err != nil {
		t.Fatalf("explain execute: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	return strings.Join(lines, "\n")
}
