// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10825 disposable PostgreSQL 18 proof of migration 546 (relationship_generations_active_generation_idx on (generation_id, scope) WHERE status = 'active'): verifies concurrent apply/re-apply/drop/rebuild idempotency, EXPLAIN (ANALYZE, BUFFERS) before vs after across 4,001 scopes with 200,000 scattered superseded rows on repository dependency count, relationship read model, deployment evidence read model (covering g.scope), and by-repos resolved reads under both auto and force_generic_plan modes, plus activation write-cost WAL and latency measurements; creates and drops its own database from the bootstrap schema; about 4 to 7 s on PostgreSQL 18 locally
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// relationshipGenerationsActive546SQL is the frozen pre-squash 546
// index statement, re-applied verbatim below (Wave 2A folded 546 into
// 001_baseline.sql).
const relationshipGenerationsActive546SQL = `CREATE INDEX CONCURRENTLY IF NOT EXISTS relationship_generations_active_generation_idx
    ON relationship_generations (generation_id, scope)
    WHERE status = 'active';`

const repositoryDependencyRelationshipSQLList = "\t\t'DEPENDS_ON',\n" +
	"\t\t'USES_MODULE',\n" +
	"\t\t'DEPLOYS_FROM',\n" +
	"\t\t'DISCOVERS_CONFIG_IN',\n" +
	"\t\t'PROVISIONS_DEPENDENCY_FOR',\n" +
	"\t\t'READS_CONFIG_FROM',\n" +
	"\t\t'RUNS_ON',\n" +
	"\t\t'CORRELATES_DEPLOYABLE_UNIT'"

const relationshipGenerationsActiveIndexName = "relationship_generations_active_generation_idx"

type relGenPlanEnvelope struct {
	Plan          relGenPlanNode `json:"Plan"`
	ExecutionTime float64        `json:"Execution Time"`
}

type relGenPlanNode struct {
	NodeType         string           `json:"Node Type"`
	RelationName     string           `json:"Relation Name"`
	IndexName        string           `json:"Index Name"`
	HeapFetches      int64            `json:"Heap Fetches"`
	SharedHitBlocks  int64            `json:"Shared Hit Blocks"`
	SharedReadBlocks int64            `json:"Shared Read Blocks"`
	Plans            []relGenPlanNode `json:"Plans"`
}

func (n *relGenPlanNode) walk(fn func(*relGenPlanNode)) {
	fn(n)
	for i := range n.Plans {
		n.Plans[i].walk(fn)
	}
}

func (n *relGenPlanNode) totalBuffers() int64 {
	return n.SharedHitBlocks + n.SharedReadBlocks
}

func openRelationshipGenerationsActiveIdxProofDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if raw == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #10825 relationship_generations active index live proof")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" {
		t.Skip("the #10825 live proof requires a URL-form Postgres DSN")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)

	base, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatalf("open base postgres: %v", err)
	}
	t.Cleanup(func() { _ = base.Close() })

	dbName := fmt.Sprintf("eshu_10825_rel_gen_idx_%d", time.Now().UnixNano())
	if _, err := base.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		t.Skipf("cannot create disposable database: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		_, _ = base.ExecContext(cleanupCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
	})

	parsed.Path = "/" + dbName
	db, err := sql.Open("pgx", parsed.String())
	if err != nil {
		t.Fatalf("open disposable database: %v", err)
	}
	db.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = db.Close() })

	for _, def := range migrations.BootstrapDefinitions() {
		sqlText := def.SQL
		if def.Path == migrations.BaselinePath {
			sqlText = migrations.DeferredBaselineSQL()
		}
		if _, err := db.ExecContext(ctx, sqlText); err != nil {
			t.Fatalf("apply bootstrap schema %s: %v", def.Name, err)
		}
	}
	return db, ctx
}

func assertRelationshipGenerationsActiveIndexState(t *testing.T, ctx context.Context, db *sql.DB, wantPresent bool) {
	t.Helper()
	var valid, ready, present bool
	var indDef string
	err := db.QueryRowContext(ctx, `
SELECT i.indisvalid, i.indisready, pg_get_indexdef(i.indexrelid)
FROM pg_index AS i
JOIN pg_class AS idx ON idx.oid = i.indexrelid
JOIN pg_namespace AS ns ON ns.oid = idx.relnamespace
WHERE ns.nspname = current_schema() AND idx.relname = $1`,
		relationshipGenerationsActiveIndexName).Scan(&valid, &ready, &indDef)
	if err == nil {
		present = true
	} else if err != sql.ErrNoRows {
		t.Fatalf("inspect %s catalog state: %v", relationshipGenerationsActiveIndexName, err)
	}
	if present != wantPresent {
		t.Fatalf("%s present = %t, want %t", relationshipGenerationsActiveIndexName, present, wantPresent)
	}
	if !wantPresent {
		return
	}
	if !valid || !ready {
		t.Fatalf("%s invalid catalog state: indisvalid=%t indisready=%t def=%s",
			relationshipGenerationsActiveIndexName, valid, ready, indDef)
	}
	for _, needle := range []string{"(generation_id, scope)", "WHERE (status = 'active'::text)"} {
		if !strings.Contains(indDef, needle) {
			t.Fatalf("%s definition %q missing %q", relationshipGenerationsActiveIndexName, indDef, needle)
		}
	}
}

func explainRelGenPreparedPlan(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	planMode, stmtName, querySQL, arg string,
) relGenPlanEnvelope {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", planMode, err)
	}
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PREPARE %s (text) AS %s", stmtName, querySQL)); err != nil {
		t.Fatalf("prepare %s: %v", stmtName, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

	var rawJSON string
	explainSQL := fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE %s ('%s')", stmtName, arg)
	if err := conn.QueryRowContext(ctx, explainSQL).Scan(&rawJSON); err != nil {
		t.Fatalf("warm explain %s (%s): %v", stmtName, planMode, err)
	}
	if err := conn.QueryRowContext(ctx, explainSQL).Scan(&rawJSON); err != nil {
		t.Fatalf("explain %s (%s): %v", stmtName, planMode, err)
	}
	var plans []relGenPlanEnvelope
	if err := json.Unmarshal([]byte(rawJSON), &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode explain json for %s (%s): err=%v len=%d", stmtName, planMode, err, len(plans))
	}
	return plans[0]
}

func measureRelGenActivations(t *testing.T, ctx context.Context, db *sql.DB, tag string, count int) (time.Duration, int64) {
	t.Helper()
	var lsnStart, lsnEnd string
	if err := db.QueryRowContext(ctx, "SELECT pg_current_wal_lsn()::text").Scan(&lsnStart); err != nil {
		t.Fatalf("read start wal lsn: %v", err)
	}
	start := time.Now()
	_, err := db.ExecContext(ctx, fmt.Sprintf(`
DO $$
DECLARE i int;
BEGIN
    FOR i IN 1..%d LOOP
        WITH deactivate AS (
            UPDATE relationship_generations SET status = 'superseded'
            WHERE scope = 'scope-' || i AND generation_id <> '%s-' || i AND status = 'active'
        )
        INSERT INTO relationship_generations (generation_id, scope, status, created_at, activated_at)
        VALUES ('%s-' || i, 'scope-' || i, 'active', now(), now())
        ON CONFLICT (generation_id) DO UPDATE SET status = 'active', activated_at = now();
    END LOOP;
END $$;`, count, tag, tag))
	if err != nil {
		t.Fatalf("run %d activations (%s): %v", count, tag, err)
	}
	elapsed := time.Since(start)
	if err := db.QueryRowContext(ctx, "SELECT pg_current_wal_lsn()::text").Scan(&lsnEnd); err != nil {
		t.Fatalf("read end wal lsn: %v", err)
	}
	var walBytes int64
	if err := db.QueryRowContext(ctx, "SELECT pg_wal_lsn_diff($1::pg_lsn, $2::pg_lsn)::bigint", lsnEnd, lsnStart).Scan(&walBytes); err != nil {
		t.Fatalf("compute wal diff: %v", err)
	}
	return elapsed, walBytes
}

func seedRelGenActiveIdxFixture(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	// 4,001 scopes x 51 generations (200,050 superseded + 4,001 active) ordered
	// by (scope, generation) so active rows scatter across heap pages, plus
	// 110,000 resolved_relationships rows including a 10,000-row hub repo.
	if _, err := db.ExecContext(ctx, `
INSERT INTO relationship_generations (generation_id, scope, status, created_at, activated_at)
SELECT 'gen-' || r || '-' || g, 'scope-' || r,
       CASE WHEN g = 51 THEN 'active' ELSE 'superseded' END,
       now() - ((51 - g) || ' hours')::interval,
       now() - ((51 - g) || ' hours')::interval
FROM generate_series(1, 4000) AS r, generate_series(1, 51) AS g
ORDER BY r, g;

INSERT INTO relationship_generations (generation_id, scope, status, created_at, activated_at)
SELECT 'gen-hub-' || g, 'scope-hub',
       CASE WHEN g = 51 THEN 'active' ELSE 'superseded' END,
       now() - ((51 - g) || ' hours')::interval,
       now() - ((51 - g) || ' hours')::interval
FROM generate_series(1, 51) AS g;

INSERT INTO resolved_relationships (
    resolved_id, generation_id, source_repo_id, target_repo_id, relationship_type,
    confidence, evidence_count, rationale, resolution_source, details
)
SELECT 'rr-' || r || '-' || g || '-' || t, 'gen-' || r || '-' || g,
       'repo-' || r, 'target-' || ((r * 7 + g * 3 + t) % 5000),
       'DEPENDS_ON', 0.9, 1, 'test', 'test', '{}'::jsonb
FROM generate_series(1, 4000) AS r, generate_series(47, 51) AS g, generate_series(1, 5) AS t;

INSERT INTO resolved_relationships (
    resolved_id, generation_id, source_repo_id, target_repo_id, relationship_type,
    confidence, evidence_count, rationale, resolution_source, details
)
SELECT 'hub-act-' || t, 'gen-hub-51', 'repo-hub', 'hub-target-' || t,
       'DEPENDS_ON', 0.9, 1, 'test', 'test', '{}'::jsonb
FROM generate_series(1, 2000) AS t;

INSERT INTO resolved_relationships (
    resolved_id, generation_id, source_repo_id, target_repo_id, relationship_type,
    confidence, evidence_count, rationale, resolution_source, details
)
SELECT 'hub-sup-' || g || '-' || t, 'gen-hub-' || g, 'repo-hub', 'hub-target-' || t,
       'DEPENDS_ON', 0.9, 1, 'test', 'test', '{}'::jsonb
FROM generate_series(47, 50) AS g, generate_series(1, 2000) AS t;`); err != nil {
		t.Fatalf("seed relationship fixture: %v", err)
	}
}

type relGenReaderCase struct {
	name string
	sql  string
	arg  string
}

func relGenActiveReaderCases() []relGenReaderCase {
	depTypes := repositoryDependencyRelationshipSQLList
	return []relGenReaderCase{
		{
			name: "dep_count_hub",
			arg:  "repo-hub",
			sql: `SELECT count(DISTINCT r.target_repo_id)
FROM resolved_relationships AS r
JOIN relationship_generations AS g ON g.generation_id = r.generation_id
WHERE g.status = 'active' AND r.source_repo_id = $1 AND r.relationship_type IN (` + depTypes + `)`,
		},
		{
			name: "rel_read_model_hub",
			arg:  "repo-hub",
			sql: `WITH scoped_relationships AS (
	SELECT 'outgoing' AS direction, r.* FROM resolved_relationships AS r
	JOIN relationship_generations AS g ON g.generation_id = r.generation_id
	WHERE g.status = 'active' AND r.source_repo_id = $1 AND r.relationship_type IN (` + depTypes + `)
	UNION ALL
	SELECT 'incoming' AS direction, r.* FROM resolved_relationships AS r
	JOIN relationship_generations AS g ON g.generation_id = r.generation_id
	WHERE g.status = 'active' AND r.target_repo_id = $1 AND r.relationship_type IN (` + depTypes + `)
)
SELECT direction, resolved_id, generation_id FROM scoped_relationships`,
		},
		{
			name: "deploy_evidence_hub",
			arg:  "repo-hub",
			sql: `WITH scoped_relationships AS (
	SELECT 'outgoing' AS direction, r.*, g.scope AS generation_source_scope_id
	FROM resolved_relationships AS r
	JOIN relationship_generations AS g ON g.generation_id = r.generation_id
	WHERE g.status = 'active' AND r.source_repo_id = $1
	UNION ALL
	SELECT 'incoming' AS direction, r.*, g.scope AS generation_source_scope_id
	FROM resolved_relationships AS r
	JOIN relationship_generations AS g ON g.generation_id = r.generation_id
	WHERE g.status = 'active' AND r.target_repo_id = $1
)
SELECT direction, resolved_id, generation_id, generation_source_scope_id
FROM scoped_relationships ORDER BY direction, relationship_type, resolved_id LIMIT 201`,
		},
		{
			name: "by_repos_hub",
			arg:  "repo-hub",
			sql: `SELECT r.source_repo_id, r.target_repo_id, r.relationship_type
FROM resolved_relationships AS r
JOIN relationship_generations AS g ON g.generation_id = r.generation_id
WHERE g.status = 'active' AND (r.source_repo_id IN ($1) OR r.target_repo_id IN ($1))`,
		},
	}
}

// TestRelationshipGenerationsActiveIdxLive proves #10825 against live PG 18:
// concurrent apply/re-apply/drop/rebuild idempotency, before vs after EXPLAIN
// (ANALYZE, BUFFERS) across 4 active-generation readers under both auto and
// force_generic_plan modes, functional parity, and activation write-cost WAL
// and latency measurements.
func TestRelationshipGenerationsActiveIdxLive(t *testing.T) {
	db, ctx := openRelationshipGenerationsActiveIdxProofDB(t)

	assertRelationshipGenerationsActiveIndexState(t, ctx, db, true)
	if _, err := db.ExecContext(ctx, relationshipGenerationsActive546SQL); err != nil {
		t.Fatalf("re-apply migration 546: %v", err)
	}
	assertRelationshipGenerationsActiveIndexState(t, ctx, db, true)

	seedRelGenActiveIdxFixture(t, ctx, db)
	readerQueries := relGenActiveReaderCases()

	if _, err := db.ExecContext(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+relationshipGenerationsActiveIndexName); err != nil {
		t.Fatalf("drop %s for baseline: %v", relationshipGenerationsActiveIndexName, err)
	}
	assertRelationshipGenerationsActiveIndexState(t, ctx, db, false)
	for _, stmt := range []string{"VACUUM ANALYZE relationship_generations", "VACUUM ANALYZE resolved_relationships"} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s (before): %v", stmt, err)
		}
	}

	beforeBuffers := map[string]map[string]int64{
		"auto":               make(map[string]int64, len(readerQueries)),
		"force_generic_plan": make(map[string]int64, len(readerQueries)),
	}
	for _, mode := range []string{"auto", "force_generic_plan"} {
		for _, q := range readerQueries {
			env := explainRelGenPreparedPlan(t, ctx, db, mode, "before_"+mode+"_"+q.name, q.sql, q.arg)
			beforeBuffers[mode][q.name] = env.Plan.totalBuffers()
			hasSeqScan := false
			env.Plan.walk(func(n *relGenPlanNode) {
				if n.RelationName == "relationship_generations" && n.NodeType == "Seq Scan" {
					hasSeqScan = true
				}
			})
			t.Logf("BEFORE (%s) %s: exec=%.3fms buffers=%d seq_scan_rel_gen=%t",
				mode, q.name, env.ExecutionTime, beforeBuffers[mode][q.name], hasSeqScan)
			if mode == "auto" && !hasSeqScan {
				t.Fatalf("BEFORE (%s) %s did not Seq Scan relationship_generations (buffers=%d)",
					mode, q.name, beforeBuffers[mode][q.name])
			}
		}
	}

	beforeActDur, beforeActWAL := measureRelGenActivations(t, ctx, db, "act_before", 200)
	t.Logf("BEFORE 200 activations: total=%s (%.3fms/act) wal=%d B (%.1f B/act)",
		beforeActDur, float64(beforeActDur.Microseconds())/1000.0/200.0, beforeActWAL, float64(beforeActWAL)/200.0)

	if _, err := db.ExecContext(ctx, relationshipGenerationsActive546SQL); err != nil {
		t.Fatalf("rebuild migration 546: %v", err)
	}
	assertRelationshipGenerationsActiveIndexState(t, ctx, db, true)
	vacuumRelGenAllVisible(t, ctx, db)

	var hubCount, smallCount int
	if err := db.QueryRowContext(ctx, readerQueries[0].sql, "repo-hub").Scan(&hubCount); err != nil {
		t.Fatalf("hub dependency count: %v", err)
	}
	if err := db.QueryRowContext(ctx, readerQueries[0].sql, "repo-250").Scan(&smallCount); err != nil {
		t.Fatalf("small repo dependency count: %v", err)
	}
	if hubCount != 2000 || smallCount != 5 {
		t.Fatalf("counts = (hub=%d, small=%d), want (2000, 5)", hubCount, smallCount)
	}

	for _, mode := range []string{"auto", "force_generic_plan"} {
		for _, q := range readerQueries {
			env := explainRelGenPreparedPlan(t, ctx, db, mode, "after_"+mode+"_"+q.name, q.sql, q.arg)
			afterBuf := env.Plan.totalBuffers()
			beforeBuf := beforeBuffers[mode][q.name]
			var usedActiveIndexOnly, hasSeqScan bool
			var maxHeapFetches int64
			env.Plan.walk(func(n *relGenPlanNode) {
				if n.RelationName == "relationship_generations" && n.NodeType == "Seq Scan" {
					hasSeqScan = true
				}
				if n.IndexName == relationshipGenerationsActiveIndexName && n.NodeType == "Index Only Scan" {
					usedActiveIndexOnly = true
					if n.HeapFetches > maxHeapFetches {
						maxHeapFetches = n.HeapFetches
					}
				}
			})
			t.Logf("AFTER (%s) %s: exec=%.3fms buffers=%d (before=%d, %.1fx reduction) index_only=%t heap_fetches=%d",
				mode, q.name, env.ExecutionTime, afterBuf, beforeBuf,
				float64(beforeBuf)/float64(max(afterBuf, 1)), usedActiveIndexOnly, maxHeapFetches)
			if hasSeqScan {
				t.Fatalf("AFTER (%s) %s still Seq Scans relationship_generations", mode, q.name)
			}
			if !usedActiveIndexOnly {
				t.Fatalf("AFTER (%s) %s did not Index Only Scan %s", mode, q.name, relationshipGenerationsActiveIndexName)
			}
			if maxHeapFetches != 0 {
				t.Fatalf("AFTER (%s) %s Index Only Scan had Heap Fetches = %d, want 0 after VACUUM ANALYZE",
					mode, q.name, maxHeapFetches)
			}
			if mode == "auto" && afterBuf*4 >= beforeBuf {
				t.Fatalf("AFTER (%s) %s buffers = %d, expected >4x reduction from baseline %d",
					mode, q.name, afterBuf, beforeBuf)
			}
			if mode == "force_generic_plan" && afterBuf >= beforeBuf {
				t.Fatalf("AFTER (%s) %s buffers = %d, expected strictly fewer buffers than baseline %d",
					mode, q.name, afterBuf, beforeBuf)
			}
		}
	}

	afterActDur, afterActWAL := measureRelGenActivations(t, ctx, db, "act_after", 200)
	t.Logf("AFTER 200 activations: total=%s (%.3fms/act) wal=%d B (%.1f B/act)",
		afterActDur, float64(afterActDur.Microseconds())/1000.0/200.0, afterActWAL, float64(afterActWAL)/200.0)

	var activeCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM relationship_generations WHERE status = 'active'").Scan(&activeCount); err != nil {
		t.Fatalf("count active generations: %v", err)
	}
	if activeCount != 4001 {
		t.Fatalf("active relationship_generations count after activations = %d, want 4001", activeCount)
	}
}

// vacuumRelGenAllVisible waits for any other backend or autovacuum worker
// holding backend_xmin in the disposable proof database to finish before
// running VACUUM ANALYZE relationship_generations, retrying if a worker
// started mid-vacuum and prevented marking every heap page all-visible (#13734).
func vacuumRelGenAllVisible(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	waitClear := func() {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if ctx.Err() != nil {
				t.Fatalf("wait for clear backend_xmin: %v", ctx.Err())
			}
			var active int
			if err := db.QueryRowContext(ctx, `
				SELECT count(*)
				FROM pg_stat_activity
				WHERE pid <> pg_backend_pid()
				  AND datname = current_database()
				  AND (backend_xmin IS NOT NULL OR backend_type = 'autovacuum worker')
			`).Scan(&active); err != nil {
				t.Fatalf("query pg_stat_activity backend_xmin: %v", err)
			}
			if active == 0 {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Logf("vacuumRelGenAllVisible: timed out after 10s waiting for clear backend_xmin in current_database()")
	}
	var lastPages, lastAllVisible int
	for attempt := 0; attempt < 3; attempt++ {
		waitClear()
		if _, err := db.ExecContext(ctx, "VACUUM ANALYZE relationship_generations"); err != nil {
			t.Fatalf("vacuum analyze relationship_generations (after): %v", err)
		}
		var pages, allVisible int
		if err := db.QueryRowContext(ctx, `
			SELECT relpages, relallvisible
			FROM pg_class
			WHERE oid = 'relationship_generations'::regclass
		`).Scan(&pages, &allVisible); err != nil {
			t.Fatalf("read relationship_generations visibility map: %v", err)
		}
		lastPages, lastAllVisible = pages, allVisible
		if pages > 0 && allVisible >= pages {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Logf("vacuumRelGenAllVisible: after 3 attempts relallvisible=%d < relpages=%d", lastAllVisible, lastPages)
}
