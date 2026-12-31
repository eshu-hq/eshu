// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11233 live PostgreSQL 18 differential parity and skewed-corpus EXPLAIN (ANALYZE, BUFFERS) proof under force_custom_plan and force_generic_plan for active-prefiltered queue observer and active-work summary queries
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"
)

func deriveLegacyQueueObserverOracle(t *testing.T, shipped string) string {
	t.Helper()
	const shippedPrefix = "\nWITH " + observer.OutstandingActiveFactWorkItemsCTE + "\nSELECT "
	if !strings.HasPrefix(shipped, shippedPrefix) {
		t.Fatalf("shipped observer query does not begin with expected byte-prefix:\n%s", shipped)
	}
	tail := strings.TrimPrefix(shipped, "\nWITH "+observer.OutstandingActiveFactWorkItemsCTE)
	if !strings.HasSuffix(shipped, tail) {
		t.Fatalf("derived tail is not a byte-suffix of shipped query")
	}
	legacyTail := strings.Replace(
		tail,
		"\nJOIN active_fact_work_items_scope_state AS scope\n",
		"\nJOIN ingestion_scopes AS scope\n",
		1,
	)
	return "\nWITH " + activeFactWorkItemsCTE + legacyTail
}

func TestQueueObserverDerivedOraclePrefixGuard(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)
	for _, spec := range queueObserverQuerySpecs(asOf) {
		shipped := spec.query()
		oracle := deriveLegacyQueueObserverOracle(t, shipped)
		if oracle == shipped {
			t.Fatalf("%s derived oracle equals shipped query", spec.name)
		}
		if !strings.HasPrefix(oracle, "\nWITH "+activeFactWorkItemsCTE+"\nSELECT ") {
			t.Fatalf("%s derived oracle lacks legacy CTE prefix:\n%s", spec.name, oracle)
		}
	}
}

type queueObserverQuerySpec struct {
	name  string
	query func() string
	args  []any
}

func queueObserverQuerySpecs(asOf time.Time) []queueObserverQuerySpec {
	return []queueObserverQuerySpec{
		{name: "observer.QueueDepthQuery", query: func() string { return observer.QueueDepthQuery }},
		{name: "observer.QueueOldestAgeQuery", query: func() string { return observer.QueueOldestAgeQuery }, args: []any{asOf}},
		{name: "observer.SourceQueueDepthQuery", query: func() string { return observer.SourceQueueDepthQuery }},
		{name: "observer.SourceQueueOldestAgeQuery", query: func() string { return observer.SourceQueueOldestAgeQuery }, args: []any{asOf}},
		{name: "observer.RequeueReasonDepthQuery", query: func() string { return observer.RequeueReasonDepthQuery }},
		{name: "observer.RequeueReasonOldestAgeQuery", query: func() string { return observer.RequeueReasonOldestAgeQuery }, args: []any{asOf}},
	}
}

func TestQueueObserverActivePrefilterDifferentialParityLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11233 queue observer differential parity proof")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	asOf := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)

	seedQueueObserverParityEdgeCases(ctx, t, conn, asOf)

	for _, spec := range queueObserverQuerySpecs(asOf) {
		shipped := spec.query()
		oracle := deriveLegacyQueueObserverOracle(t, shipped)
		assertSameQueryRows(ctx, t, conn, spec.name, oracle, shipped, spec.args...)
	}
	if diff := diffAgainstOracle(ctx, t, conn, activeWorkSummaryQuery, asOf); !diff.equal() || diff.oracleRows == 0 {
		t.Fatalf("activeWorkSummaryQuery parity mismatch against oracle: %+v", diff)
	}

	// Verify empty active queue (only terminal rows present) returns identical empty results.
	if _, err := conn.ExecContext(ctx, `UPDATE fact_work_items SET status = 'succeeded' WHERE status IN ('pending', 'claimed', 'running', 'retrying')`); err != nil {
		t.Fatalf("clear active rows: %v", err)
	}
	for _, spec := range queueObserverQuerySpecs(asOf) {
		shipped := spec.query()
		oracle := deriveLegacyQueueObserverOracle(t, shipped)
		got := statusSemanticsRows(ctx, t, conn, shipped, spec.args...)
		want := statusSemanticsRows(ctx, t, conn, oracle, spec.args...)
		if len(got) != 0 || len(want) != 0 {
			t.Fatalf("%s on empty active queue: got %v, want %v (both empty)", spec.name, got, want)
		}
	}
	if diff := diffAgainstOracle(ctx, t, conn, activeWorkSummaryQuery, asOf); !diff.equal() || diff.oracleRows == 0 {
		t.Fatalf("activeWorkSummaryQuery empty-active parity mismatch against oracle: %+v", diff)
	}
}

func assertSameQueryRows(ctx context.Context, t *testing.T, conn *sql.Conn, name, oracle, shipped string, args ...any) {
	t.Helper()
	diffSQL := fmt.Sprintf(`
WITH oracle_rows AS MATERIALIZED (%s),
shipped_rows AS MATERIALIZED (%s)
SELECT (SELECT COUNT(*) FROM oracle_rows),
       (SELECT COUNT(*) FROM shipped_rows),
       (SELECT COUNT(*) FROM (SELECT * FROM oracle_rows EXCEPT ALL SELECT * FROM shipped_rows) AS oracle_only),
       (SELECT COUNT(*) FROM (SELECT * FROM shipped_rows EXCEPT ALL SELECT * FROM oracle_rows) AS shipped_only)`,
		oracle, shipped)
	var oracleCount, shippedCount, oracleOnly, shippedOnly int64
	if err := conn.QueryRowContext(ctx, diffSQL, args...).Scan(&oracleCount, &shippedCount, &oracleOnly, &shippedOnly); err != nil {
		t.Fatalf("%s differential query failed: %v", name, err)
	}
	if oracleCount == 0 {
		t.Fatalf("%s oracle returned 0 rows on populated parity fixture", name)
	}
	if oracleCount != shippedCount || oracleOnly != 0 || shippedOnly != 0 {
		gotRows := statusSemanticsRows(ctx, t, conn, shipped, args...)
		wantRows := statusSemanticsRows(ctx, t, conn, oracle, args...)
		t.Fatalf("%s parity mismatch (oracle=%d shipped=%d oracleOnly=%d shippedOnly=%d):\nshipped: %v\noracle:  %v",
			name, oracleCount, shippedCount, oracleOnly, shippedOnly, gotRows, wantRows)
	}
}

func seedQueueObserverParityEdgeCases(ctx context.Context, t *testing.T, conn *sql.Conn, asOf time.Time) {
	t.Helper()
	at := func(d time.Duration) time.Time { return asOf.Add(d) }
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed parity fixture: %v\n%s", err, q)
		}
	}

	for _, sc := range []struct{ id, source, activeGen string }{
		{"s-active", "git", "g-active-2"},
		{"s-tie", "aws", "g-tie-b"},
		{"s-null-superseded", "gcp", ""},
		{"s-null-pending", "azure", ""},
		{"s-missing-gen", "git", "g-does-not-exist"},
		{"s-foreign-gen", "   ", "g-foreign-target"},
		{"s-idle", "git", "g-idle-1"},
	} {
		exec(`INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
			observed_at, ingested_at, status, active_generation_id, payload
		) VALUES ($1, 'repository', $2, $1, 'git', $1, $3, $3, 'active', NULLIF($4, ''), '{}'::jsonb)`,
			sc.id, sc.source, at(-4*time.Hour), sc.activeGen)
	}

	for _, g := range []struct {
		id, scope, status string
		ingested          time.Duration
	}{
		{"g-active-1", "s-active", "superseded", -3 * time.Hour},
		{"g-foreign-target", "s-active", "superseded", -3 * time.Hour},
		{"g-active-2", "s-active", "active", -2 * time.Hour},
		{"g-active-3", "s-active", "pending", -1 * time.Hour},
		{"g-tie-a", "s-tie", "superseded", -2 * time.Hour},
		{"g-tie-b", "s-tie", "active", -2 * time.Hour},
		{"g-tie-c", "s-tie", "pending", -2 * time.Hour},
		{"g-null-sup", "s-null-superseded", "superseded", -2 * time.Hour},
		{"g-null-pend", "s-null-pending", "pending", -2 * time.Hour},
		{"g-missing-own", "s-missing-gen", "superseded", -2 * time.Hour},
		{"g-foreign-own", "s-foreign-gen", "superseded", -2 * time.Hour},
		{"g-idle-1", "s-idle", "active", -2 * time.Hour},
	} {
		exec(`INSERT INTO scope_generations (
			generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
		) VALUES ($1, $2, 'snapshot', $3, $3, $4, '{}'::jsonb)`,
			g.id, g.scope, at(g.ingested), g.status)
	}

	for _, item := range []struct {
		id, scope, gen, stage, status, payloadSource, requeueReason string
		created, reopened                                           time.Duration
	}{
		{"w-act-old-red-pend", "s-active", "g-active-1", "reducer", "pending", "git", "", -150 * time.Minute, 0},
		{"w-act-old-red-retry", "s-active", "g-active-1", "reducer", "retrying", "git", "retry_transient", -140 * time.Minute, 0},
		{"w-act-old-red-claim", "s-active", "g-active-1", "reducer", "claimed", "git", "", -130 * time.Minute, 0},
		{"w-act-old-red-run", "s-active", "g-active-1", "reducer", "running", "", "reclaim_expired", -125 * time.Minute, -15 * time.Minute},
		{"w-act-old-proj-pend", "s-active", "g-active-1", "projector", "pending", "ignored_for_proj", "", -120 * time.Minute, 0},
		{"w-act-cur-red-pend", "s-active", "g-active-2", "reducer", "pending", "github_override", "", -90 * time.Minute, -10 * time.Minute},
		{"w-act-cur-red-succ", "s-active", "g-active-2", "reducer", "succeeded", "git", "", -85 * time.Minute, 0},
		{"w-act-cur-red-dead", "s-active", "g-active-2", "reducer", "dead_letter", "git", "", -80 * time.Minute, 0},
		{"w-act-cur-red-fail", "s-active", "g-active-2", "reducer", "failed", "git", "", -75 * time.Minute, 0},
		{"w-act-new-red-pend", "s-active", "g-active-3", "reducer", "pending", "", "wake_phase", -45 * time.Minute, 0},
		{"w-tie-a-pend", "s-tie", "g-tie-a", "reducer", "pending", "", "", -110 * time.Minute, 0},
		{"w-tie-b-retry", "s-tie", "g-tie-b", "reducer", "retrying", "aws", "waiting_wake", -70 * time.Minute, 0},
		{"w-tie-c-pend", "s-tie", "g-tie-c", "reducer", "pending", "aws", "", -60 * time.Minute, 0},
		{"w-null-sup-red-pend", "s-null-superseded", "g-null-sup", "reducer", "pending", "gcp", "", -100 * time.Minute, 0},
		{"w-null-sup-red-claim", "s-null-superseded", "g-null-sup", "reducer", "claimed", "gcp", "", -95 * time.Minute, 0},
		{"w-null-sup-proj-retry", "s-null-superseded", "g-null-sup", "projector", "retrying", "", "proj_retry", -88 * time.Minute, 0},
		{"w-null-pend-red-pend", "s-null-pending", "g-null-pend", "reducer", "pending", "azure", "", -50 * time.Minute, 0},
		{"w-missing-red-pend", "s-missing-gen", "g-missing-own", "reducer", "pending", "", "", -40 * time.Minute, 0},
		{"w-foreign-red-pend", "s-foreign-gen", "g-foreign-own", "reducer", "pending", "   ", "", -35 * time.Minute, 0},
		{"w-foreign-proj-claim", "s-foreign-gen", "g-foreign-own", "projector", "claimed", "git", "", -30 * time.Minute, 0},
		{"w-cross-scope-mismatch", "s-active", "g-tie-b", "reducer", "pending", "git", "", -200 * time.Minute, 0},
	} {
		payload := "{}"
		if item.payloadSource != "" {
			payload = fmt.Sprintf(`{"source_system":%q}`, item.payloadSource)
		}
		var reopened, reason any
		if item.reopened != 0 {
			reopened = at(item.reopened)
		}
		if item.requeueReason != "" {
			reason = item.requeueReason
		}
		exec(`INSERT INTO fact_work_items (
			work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
			status, attempt_count, payload, last_requeue_reason, created_at, updated_at, reopened_at
		) VALUES ($1, $2, $3, $4, 'workload_identity', 'scope', $1, $5, 1, $6::jsonb, $7, $8, $8, $9)`,
			item.id, item.scope, item.gen, item.stage, item.status, payload, reason, at(item.created), reopened)
	}
}

func TestQueueObserverActivePrefilterSkewedExplainLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11233 skewed EXPLAIN proof")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	asOf := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)

	const (
		totalScopes     = 5500
		activeScopes    = 40
		terminalRows    = 55000
		activeWorkItems = 200
	)
	seedSkewedQueueObserverBenchmark(ctx, t, conn, asOf, totalScopes, activeScopes, terminalRows, activeWorkItems)

	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		t.Run(mode, func(t *testing.T) {
			if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
				t.Fatalf("set plan_cache_mode=%s: %v", mode, err)
			}
			defer func() { _, _ = conn.ExecContext(ctx, "RESET plan_cache_mode") }()

			if diff := diffAgainstOracle(ctx, t, conn, activeWorkSummaryQuery, asOf); !diff.equal() || diff.oracleRows == 0 {
				t.Fatalf("[%s] activeWorkSummaryQuery skewed parity mismatch: %+v", mode, diff)
			}
			var summaryText string
			if mode == "force_generic_plan" {
				summaryText, _ = explainPreparedGeneric(ctx, t, conn, "aws_11233", activeWorkSummaryQuery, asOf, true)
			} else {
				summaryText = queueObserverExplainText(ctx, t, conn, activeWorkSummaryQuery, asOf)
			}
			t.Logf("[%s] activeWorkSummaryQuery EXPLAIN (ANALYZE, BUFFERS):\n%s", mode, summaryText)

			for idx, spec := range queueObserverQuerySpecs(asOf) {
				shipped := spec.query()
				oracle := deriveLegacyQueueObserverOracle(t, shipped)
				assertSameQueryRows(ctx, t, conn, spec.name+"_"+mode, oracle, shipped, spec.args...)

				var textPlan, jsonPlan string
				if mode == "force_generic_plan" {
					stmtName := fmt.Sprintf("qobs_11233_%d", idx)
					textPlan, jsonPlan = explainPreparedGeneric(ctx, t, conn, stmtName, shipped, asOf, len(spec.args) == 1)
				} else {
					textPlan = queueObserverExplainText(ctx, t, conn, shipped, spec.args...)
					jsonPlan = queueObserverExplainJSON(ctx, t, conn, shipped, spec.args...)
				}
				t.Logf("[%s] %s EXPLAIN (ANALYZE, BUFFERS):\n%s", mode, spec.name, textPlan)

				scopeRows, genRows, seqScans := summarizeRelationTouch(t, jsonPlan)
				if len(seqScans) > 0 {
					t.Errorf("[%s] %s performed full Seq Scan on %v; want index-driven active prefilter", mode, spec.name, seqScans)
				}
				if scopeRows > activeWorkItems {
					t.Errorf("[%s] %s touched %d ingestion_scopes rows; want <= %d", mode, spec.name, scopeRows, activeWorkItems)
				}
				if genRows > 2*activeWorkItems {
					t.Errorf("[%s] %s touched %d scope_generations rows; want <= %d", mode, spec.name, genRows, 2*activeWorkItems)
				}
			}
		})
	}
}

func seedSkewedQueueObserverBenchmark(
	ctx context.Context, t *testing.T, conn *sql.Conn, asOf time.Time,
	totalScopes, activeScopes, terminalRows, activeRows int,
) {
	t.Helper()
	exec := func(label, q string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
	}
	exec("scopes", `
INSERT INTO ingestion_scopes (
	scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
	observed_at, ingested_at, status, active_generation_id, payload
)
SELECT 'scope-' || g, 'repository',
	CASE WHEN g % 3 = 0 THEN 'aws' WHEN g % 3 = 1 THEN 'git' ELSE 'gcp' END,
	'scope-' || g, 'git', 'scope-' || g,
	$1::timestamptz - INTERVAL '6 hours', $1::timestamptz - INTERVAL '1 hour',
	'active', 'gen-' || g || '-3', jsonb_build_object('repo', 'org/repo-' || g)
FROM generate_series(1, $2) AS g`, asOf, totalScopes)

	exec("generations", `
INSERT INTO scope_generations (
	generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
)
SELECT 'gen-' || s || '-' || k, 'scope-' || s, 'snapshot',
	$1::timestamptz - make_interval(hours => 5 - k),
	$1::timestamptz - make_interval(hours => 5 - k),
	CASE WHEN k = 3 THEN 'active' ELSE 'superseded' END,
	jsonb_build_object('commit', md5(s::text || '-' || k::text))
FROM generate_series(1, $2) AS s CROSS JOIN generate_series(1, 3) AS k`, asOf, totalScopes)

	exec("terminal work", `
INSERT INTO fact_work_items (
	work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
	status, attempt_count, payload, created_at, updated_at
)
SELECT 'term-' || n, 'scope-' || (1 + (n % $2)), 'gen-' || (1 + (n % $2)) || '-3',
	CASE WHEN n % 5 = 0 THEN 'projector' ELSE 'reducer' END,
	'workload_identity', 'scope', 'term-' || n, 'succeeded', 1,
	jsonb_build_object('source_system', CASE WHEN n % 2 = 0 THEN 'git' ELSE 'aws' END, 'pad', repeat(md5(n::text), 8)),
	$1::timestamptz - INTERVAL '2 hours', $1::timestamptz - INTERVAL '1 hour'
FROM generate_series(1, $3) AS n`, asOf, totalScopes, terminalRows)

	exec("active work", `
INSERT INTO fact_work_items (
	work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
	status, attempt_count, last_requeue_reason, payload, created_at, updated_at
)
SELECT 'act-' || n, 'scope-' || (1 + (n % $2)),
	CASE WHEN n <= 20 THEN 'gen-' || (1 + (n % $2)) || '-1'
	     WHEN n <= 30 THEN 'gen-' || (1 + (n % $2)) || '-2'
	     ELSE 'gen-' || (1 + (n % $2)) || '-3' END,
	CASE WHEN n % 4 = 0 THEN 'projector' ELSE 'reducer' END,
	'workload_identity', 'scope', 'act-' || n,
	CASE WHEN n <= 20 THEN 'pending' WHEN n <= 30 THEN 'claimed'
	     ELSE (ARRAY['pending', 'claimed', 'running', 'retrying'])[1 + (n % 4)] END,
	1, CASE WHEN n % 3 = 0 THEN 'waiting_wake' ELSE NULL END,
	jsonb_build_object('source_system', CASE WHEN n % 3 = 0 THEN 'aws' ELSE 'git' END),
	$1::timestamptz - make_interval(mins => 1 + (n % 45)), $1::timestamptz - INTERVAL '30 seconds'
FROM generate_series(1, $3) AS n`, asOf, activeScopes, activeRows)

	for _, tbl := range []string{"ingestion_scopes", "scope_generations", "fact_work_items"} {
		exec("analyze "+tbl, "ANALYZE "+tbl)
	}
}

func queueObserverExplainText(ctx context.Context, t *testing.T, conn *sql.Conn, query string, args ...any) string {
	t.Helper()
	return queueObserverExplainWithPrefix(ctx, t, conn, "EXPLAIN (ANALYZE, BUFFERS) ", query, args...)
}

func queueObserverExplainVerboseText(ctx context.Context, t *testing.T, conn *sql.Conn, query string, args ...any) string {
	t.Helper()
	return queueObserverExplainWithPrefix(ctx, t, conn, "EXPLAIN (ANALYZE, BUFFERS, VERBOSE) ", query, args...)
}

func queueObserverExplainWithPrefix(ctx context.Context, t *testing.T, conn *sql.Conn, prefix, query string, args ...any) string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, prefix+query, args...)
	if err != nil {
		t.Fatalf("explain text: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain text: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("explain text rows: %v", err)
	}
	return strings.Join(lines, "\n")
}

func queueObserverExplainJSON(ctx context.Context, t *testing.T, conn *sql.Conn, query string, args ...any) string {
	t.Helper()
	var raw string
	if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("explain json: %v", err)
	}
	return raw
}

func explainPreparedGeneric(
	ctx context.Context, t *testing.T, conn *sql.Conn,
	name, query string, asOf time.Time, hasAsOfParam bool,
) (string, string) {
	t.Helper()
	prepSQL, execSQL := "PREPARE "+name+" AS "+query, "EXECUTE "+name
	if hasAsOfParam {
		prepSQL = "PREPARE " + name + "(timestamptz) AS " + query
		execSQL = fmt.Sprintf("EXECUTE %s('%s'::timestamptz)", name, asOf.UTC().Format(time.RFC3339))
	}
	if _, err := conn.ExecContext(ctx, prepSQL); err != nil {
		t.Fatalf("prepare %s: %v", name, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+name) }()
	for i := 0; i < 6; i++ {
		rows, err := conn.QueryContext(ctx, execSQL)
		if err != nil {
			t.Fatalf("execute %s warmup %d: %v", name, i+1, err)
		}
		for rows.Next() {
		}
		_ = rows.Close()
	}
	verbosePlan := queueObserverExplainVerboseText(ctx, t, conn, execSQL)
	if hasAsOfParam && !strings.Contains(verbosePlan, "$1") {
		t.Fatalf("generic plan for %s did not retain $1 parameter:\n%s", name, verbosePlan)
	}
	return queueObserverExplainText(ctx, t, conn, execSQL), queueObserverExplainJSON(ctx, t, conn, execSQL)
}

func summarizeRelationTouch(t *testing.T, rawJSON string) (scopeRows, genRows int64, seqScans []string) {
	t.Helper()
	var wrappers []struct {
		Plan map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &wrappers); err != nil || len(wrappers) == 0 {
		t.Fatalf("unmarshal explain json: %v", err)
	}
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		rel, _ := node["Relation Name"].(string)
		actualRows, _ := node["Actual Rows"].(float64)
		actualLoops, _ := node["Actual Loops"].(float64)
		touched := int64(actualRows * actualLoops)
		switch rel {
		case "ingestion_scopes":
			scopeRows += touched
		case "scope_generations":
			genRows += touched
		}
		if (rel == "ingestion_scopes" || rel == "scope_generations" || rel == "fact_work_items") && strings.Contains(nodeType, "Seq Scan") {
			seqScans = append(seqScans, rel)
		}
		if plans, ok := node["Plans"].([]any); ok {
			for _, child := range plans {
				if m, ok := child.(map[string]any); ok {
					walk(m)
				}
			}
		}
	}
	walk(wrappers[0].Plan)
	return scopeRows, genRows, seqScans
}
