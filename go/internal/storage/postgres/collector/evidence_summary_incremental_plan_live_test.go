// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12925 disposable PostgreSQL 18 EXPLAIN (ANALYZE, BUFFERS) proof over 200 active scopes x 500 facts (100,000 fact_records) with 2 dirty scopes: the full resweep runs the per-scope fact_records aggregate 200 times and the incremental refresh 2 times; each statement runs in a rolled-back transaction so both start from the same converged state; plans and buffer counts are logged; isolated schema per test
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// planSummary is the decision-bearing part of one EXPLAIN (ANALYZE, BUFFERS,
// FORMAT JSON) result.
type planSummary struct {
	executionMS    float64
	sharedHit      int64
	sharedRead     int64
	factLoops      int64
	factIndexes    map[string]bool
	workIndexes    map[string]bool
	factRowsOutput int64
}

func isFactRecordsPartitionAppend(node map[string]any) bool {
	nodeType, _ := node["Node Type"].(string)
	if nodeType != "Append" {
		return false
	}
	children, _ := node["Plans"].([]any)
	if len(children) == 0 {
		return false
	}
	for _, child := range children {
		m, ok := child.(map[string]any)
		if !ok {
			return false
		}
		rel, _ := m["Relation Name"].(string)
		if !strings.HasPrefix(rel, "fact_records_") {
			return false
		}
	}
	return true
}

func summarizePlanNode(node map[string]any, out *planSummary) {
	relation, _ := node["Relation Name"].(string)
	index, _ := node["Index Name"].(string)
	loops, _ := node["Actual Loops"].(float64)
	rows, _ := node["Actual Rows"].(float64)
	if isFactRecordsPartitionAppend(node) {
		out.factLoops += int64(loops)
		out.factRowsOutput += int64(rows * loops)
	}
	switch {
	case relation == "fact_records":
		out.factLoops += int64(loops)
		out.factRowsOutput += int64(rows * loops)
		if index != "" {
			out.factIndexes[index] = true
		}
	case strings.HasPrefix(relation, "fact_records_"):
		if index != "" {
			out.factIndexes[index] = true
		}
	case relation == "fact_work_items" || relation == "workflow_work_items":
		if index != "" {
			out.workIndexes[index] = true
		}
	}
	children, _ := node["Plans"].([]any)
	for _, child := range children {
		if m, ok := child.(map[string]any); ok {
			summarizePlanNode(m, out)
		}
	}
}

// explainInRollback runs EXPLAIN (ANALYZE, BUFFERS) on statement inside a
// transaction it rolls back, returning the JSON summary and the text plan.
func explainInRollback(ctx context.Context, t *testing.T, conn *sql.Conn, statement string, args ...any) (planSummary, string) {
	t.Helper()
	run := func(format string) string {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin explain tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT "+format+") "+statement, args...)
		if err != nil {
			t.Fatalf("explain %s: %v", format, err)
		}
		defer func() { _ = rows.Close() }()
		var out string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan explain: %v", err)
			}
			out += line + "\n"
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate explain: %v", err)
		}
		return out
	}
	run("TEXT") // warm the cache so both measured runs read the same pages
	raw := run("JSON")
	var doc []map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil || len(doc) != 1 {
		t.Fatalf("parse explain json: %v (%d docs)", err, len(doc))
	}
	plan, _ := doc[0]["Plan"].(map[string]any)
	sum := planSummary{factIndexes: map[string]bool{}, workIndexes: map[string]bool{}}
	sum.executionMS, _ = doc[0]["Execution Time"].(float64)
	hit, _ := plan["Shared Hit Blocks"].(float64)
	read, _ := plan["Shared Read Blocks"].(float64)
	sum.sharedHit, sum.sharedRead = int64(hit), int64(read)
	summarizePlanNode(plan, &sum)
	return sum, run("TEXT")
}

// TestCollectorEvidenceIncrementalRefreshPlanLive is the #12925 cost proof:
// on a converged 200-scope fleet with 2 dirty scopes, the incremental refresh
// runs the fact_records aggregate only for the dirty scopes.
func TestCollectorEvidenceIncrementalRefreshPlanLive(t *testing.T) {
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, incrementalLiveDSN(t))
	f := incrementalFixture{ctx: ctx, t: t, conn: conn}
	const scopes, factsPerScope = 200, 500
	base := incAt(-3 * time.Hour)
	f.exec(`INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at)
VALUES ('run-12925', 'schedule', 'running', $1, $1)`, base)
	f.exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key,
  collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'px-' || i, 'repository', 'git', 'px-' || i, 'git', 'px-' || i, $1, $1, 'active', NULL, '{}'::jsonb
FROM generate_series(1, $2::int) AS i`, base, scopes)
	f.exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at,
  ingested_at, status, payload)
SELECT 'pg-' || i, 'px-' || i, 'snapshot', $1, $1, 'active', '{}'::jsonb
FROM generate_series(1, $2::int) AS i`, base, scopes)
	f.exec(`UPDATE ingestion_scopes SET active_generation_id = 'pg-' || substr(scope_id, 4) WHERE scope_id LIKE 'px-%'`)
	f.exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family,
  stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone)
SELECT 'pf-' || i || '-' || j, 'px-' || i, 'pg-' || i, 'file', fact_domain_family('file'),
  'pf-' || i || '-' || j, 'git', 'pf-' || i || '-' || j, $1, $1, false
FROM generate_series(1, $2::int) AS i, generate_series(1, $3::int) AS j`, base, scopes, factsPerScope)
	f.exec(`INSERT INTO workflow_work_items (work_item_id, run_id, collector_kind,
  collector_instance_id, source_system, scope_id, acceptance_unit_id, source_run_id,
  generation_id, status, created_at, updated_at)
SELECT 'pw-' || i, 'run-12925', 'git', 'inst-' || i, 'git', 'px-' || i, 'au', 'run-12925', 'pg-' || i, 'completed', $1, $1
FROM generate_series(1, $2::int) AS i`, base, scopes)
	f.exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain,
  status, created_at, updated_at)
SELECT 'pfw-' || i, 'px-' || i, 'pg-' || i, 'reducer', 'workload_identity', 'succeeded', $1, $1
FROM generate_series(1, $2::int) AS i`, base, scopes)

	if _, err := conn.ExecContext(ctx, rebuildCollectorEvidenceSummarySQL, incAt(0)); err != nil {
		t.Fatalf("initial full resweep: %v", err)
	}
	// Two dirty scopes: new reducer facts behind fact work item activity.
	for _, i := range []string{"7", "131"} {
		f.fact("pf-red-"+i, "px-"+i, "pg-"+i, "reducer_workload_identity", 30*time.Second)
		f.exec(`UPDATE fact_work_items SET updated_at = $2 WHERE work_item_id = $1`, "pfw-"+i, incAt(30*time.Second))
	}
	for _, table := range []string{"ingestion_scopes", "scope_generations", "fact_records", "workflow_work_items", "fact_work_items", "collector_evidence_summary"} {
		f.exec("ANALYZE " + table)
	}

	full, fullText := explainInRollback(ctx, t, conn, rebuildCollectorEvidenceSummarySQL, incAt(time.Minute))
	inc, incText := explainInRollback(ctx, t, conn, refreshChangedCollectorEvidenceSummarySQL, incAt(time.Minute), incAt(-2*time.Minute))
	t.Logf("full resweep: %.3f ms, shared hit=%d read=%d, fact_records loops=%d rows=%d indexes=%v\n%s",
		full.executionMS, full.sharedHit, full.sharedRead, full.factLoops, full.factRowsOutput, full.factIndexes, fullText)
	t.Logf("incremental refresh: %.3f ms, shared hit=%d read=%d, fact_records loops=%d rows=%d indexes=%v work indexes=%v\n%s",
		inc.executionMS, inc.sharedHit, inc.sharedRead, inc.factLoops, inc.factRowsOutput, inc.factIndexes, inc.workIndexes, incText)

	if full.factLoops != scopes {
		t.Fatalf("full resweep fact_records loops = %d, want %d (one per active scope)", full.factLoops, scopes)
	}
	if inc.factLoops != 2 {
		t.Fatalf("incremental refresh fact_records loops = %d, want 2 (dirty scopes only)", inc.factLoops)
	}
	if inc.factRowsOutput >= full.factRowsOutput/10 {
		t.Fatalf("incremental refresh read %d fact rows, want far fewer than the full resweep's %d", inc.factRowsOutput, full.factRowsOutput)
	}
}
