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
	for _, family := range []string{"code", "cloud_infra", "kubernetes_runtime", "supply_chain"} {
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
