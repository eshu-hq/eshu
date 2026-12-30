// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11941 disposable PostgreSQL 18 proof of migrations 547-550 (partial active-queue indexes fact_work_items_reducer_active_claim_idx and fact_work_items_reducer_live_fence_idx, covering ingestion_scopes_active_gen_scope_cover_idx, and the concurrent drop of fact_work_items_reducer_conflict_claim_idx): verifies clean apply through 550 plus idempotent re-apply, seeds 60,000 fact_work_items (97.5% terminal, 1,500 active, 40 claimed/running) and 5,000 wide ingestion_scopes, and measures EXPLAIN (ANALYZE, BUFFERS) before (547-549 dropped) vs after on the shipped active_reducer_work (filtered and empty lanes), live_fence_keys, and stale-gate active-scope scans, asserting the new indexes and an Index Only Scan with zero heap fetches for ingestion_scopes; creates and drops its own database from the bootstrap schema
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

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	activeClaimIdx11941   = "fact_work_items_reducer_active_claim_idx"
	liveFenceIdx11941     = "fact_work_items_reducer_live_fence_idx"
	scopeCoverIdx11941    = "ingestion_scopes_active_gen_scope_cover_idx"
	conflictClaimIdx11941 = "fact_work_items_reducer_conflict_claim_idx"
)

type planEnvelope11941 struct {
	Plan          planNode11941 `json:"Plan"`
	ExecutionTime float64       `json:"Execution Time"`
}

type planNode11941 struct {
	NodeType         string          `json:"Node Type"`
	RelationName     string          `json:"Relation Name"`
	IndexName        string          `json:"Index Name"`
	HeapFetches      int64           `json:"Heap Fetches"`
	SharedHitBlocks  int64           `json:"Shared Hit Blocks"`
	SharedReadBlocks int64           `json:"Shared Read Blocks"`
	Plans            []planNode11941 `json:"Plans"`
}

// walk visits every plan node depth-first so index assertions see CTE
// subplans, not only the root aggregate.
func (n *planNode11941) walk(fn func(*planNode11941)) {
	fn(n)
	for i := range n.Plans {
		n.Plans[i].walk(fn)
	}
}

// totalBuffers reports root shared buffer traffic, which PostgreSQL
// accumulates over every child node in the JSON plan.
func (n planNode11941) totalBuffers() int64 { return n.SharedHitBlocks + n.SharedReadBlocks }

// open11941ProofDB creates a disposable database, applies the full
// bootstrap (through migration 550), and drops the database on cleanup.
func open11941ProofDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if raw == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11941 active queue indexes live proof")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" {
		t.Skip("the #11941 live proof requires a URL-form Postgres DSN")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)

	base, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatalf("open base postgres: %v", err)
	}
	t.Cleanup(func() { _ = base.Close() })

	dbName := fmt.Sprintf("eshu_11941_idx_%d", time.Now().UnixNano())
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

	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap schema through migration 550: %v", err)
	}
	return db, ctx
}

// assertIndex11941 pins one index's catalog presence, validity, and
// definition fragments (or its absence after migration 550).
func assertIndex11941(t *testing.T, ctx context.Context, db *sql.DB, name string, wantPresent bool, defNeedles ...string) {
	t.Helper()
	var valid, ready, present bool
	var indDef string
	err := db.QueryRowContext(ctx, `
SELECT i.indisvalid, i.indisready, pg_get_indexdef(i.indexrelid)
FROM pg_index AS i
JOIN pg_class AS idx ON idx.oid = i.indexrelid
JOIN pg_namespace AS ns ON ns.oid = idx.relnamespace
WHERE ns.nspname = current_schema() AND idx.relname = $1`, name).Scan(&valid, &ready, &indDef)
	if err == nil {
		present = true
	} else if err != sql.ErrNoRows {
		t.Fatalf("inspect %s catalog state: %v", name, err)
	}
	if present != wantPresent {
		t.Fatalf("%s present = %t, want %t", name, present, wantPresent)
	}
	if !wantPresent {
		return
	}
	if !valid || !ready {
		t.Fatalf("%s invalid catalog state: indisvalid=%t indisready=%t def=%s", name, valid, ready, indDef)
	}
	for _, needle := range defNeedles {
		if !strings.Contains(indDef, needle) {
			t.Fatalf("%s definition %q missing %q", name, indDef, needle)
		}
	}
}

// migrationDefs11941 returns the shipped 547-549 index statements from
// the v1 baseline plus the frozen pre-squash 550 drop statement, in apply
// order. Wave 2A squash: the per-file definitions are retired; the baseline
// carries the three indexes and no drop, because the conflict index never
// exists in the final catalog.
func migrationDefs11941(t *testing.T) []postgres.Definition {
	t.Helper()
	return []postgres.Definition{
		baselineIndexDefinitionForTest(t, activeClaimIdx11941),
		baselineIndexDefinitionForTest(t, liveFenceIdx11941),
		baselineIndexDefinitionForTest(t, scopeCoverIdx11941),
		{
			Name: "drop_fact_work_items_reducer_conflict_claim_idx",
			Path: "test/550_drop_fact_work_items_reducer_conflict_claim_idx.sql",
			SQL:  "DROP INDEX CONCURRENTLY IF EXISTS " + conflictClaimIdx11941 + ";\n",
		},
	}
}

// seed11941Fixture inserts 5,000 wide ingestion_scopes (4,000 with an
// active generation) and 60,000 fact_work_items where every 40th row is
// active (1,500 active: 1,200 pending, 260 retrying, 20 claimed,
// 20 running with expired leases and unique conflict keys) and the
// remaining 97.5% are terminal succeeded/superseded rows.
func seed11941Fixture(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	stmts := []string{
		`
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
)
SELECT format('scope-11941-%05s', s), 'repository', 'git', format('scope-11941-%05s', s), NULL,
       'git', format('scope-11941-%05s', s), now(), now(), 'active',
       CASE WHEN s < 4000 THEN format('gen-11941-%05s', s) ELSE NULL END,
       jsonb_build_object('pad', repeat('x', 1500), 's', s)
FROM generate_series(0, 4999) AS s`, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
)
SELECT format('gen-11941-%05s', s), format('scope-11941-%05s', s),
       'snapshot', 'proof', now(), now(), 'active', now(), NULL, '{}'::jsonb
FROM generate_series(0, 3999) AS s`, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, lease_owner, claim_until, visible_at,
    payload, created_at, updated_at
)
SELECT format('wi-11941-%06s', i), format('scope-11941-%05s', 0), format('gen-11941-%05s', 0),
       'reducer',
       CASE WHEN i % 40 = 0 AND i / 40 > 1460
            THEN format('fence-lane-%02s', (i / 40) % 20)
            ELSE 'workload_materialization'
       END,
       'scope', format('ck-11941-%06s', i),
       CASE
           WHEN i % 40 = 0 AND i / 40 <= 1200 THEN 'pending'
           WHEN i % 40 = 0 AND i / 40 <= 1460 THEN 'retrying'
           WHEN i % 40 = 0 AND i / 40 <= 1480 THEN 'claimed'
           WHEN i % 40 = 0 THEN 'running'
           WHEN i % 7 = 0 THEN 'superseded'
           ELSE 'succeeded'
       END,
       CASE WHEN i % 40 = 0 AND i / 40 > 1460 THEN 1 ELSE 0 END,
       CASE WHEN i % 40 = 0 AND i / 40 > 1460 THEN 'owner-11941' ELSE NULL END,
       CASE WHEN i % 40 = 0 AND i / 40 > 1460 THEN now() - interval '1 hour' ELSE NULL END,
       NULL,
       jsonb_build_object('source_system', 'git', 'entity_key', format('ek-%06s', i), 'pad', repeat('y', 200)),
       now(), now()
FROM generate_series(1, 60000) AS i`,
		"VACUUM ANALYZE fact_work_items",
		"VACUUM ANALYZE ingestion_scopes",
		"VACUUM ANALYZE scope_generations",
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed #11941 fixture (%s): %v", strings.Fields(stmt)[0], err)
		}
	}
}

// explain11941 runs EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) twice and
// returns the warm second plan. When genericPlan is true, it forces
// plan_cache_mode = force_generic_plan inside a rolled-back transaction so
// parameterized $1/$2 queries execute under PostgreSQL's generic plan.
func explain11941(t *testing.T, ctx context.Context, db *sql.DB, label, query string, genericPlan bool, args ...any) planEnvelope11941 {
	t.Helper()
	var rawJSON string
	if genericPlan {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin tx for %s: %v", label, err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = force_generic_plan"); err != nil {
			t.Fatalf("set force_generic_plan for %s: %v", label, err)
		}
		for range 2 {
			if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&rawJSON); err != nil {
				t.Fatalf("explain %s: %v", label, err)
			}
		}
	} else {
		for range 2 {
			if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&rawJSON); err != nil {
				t.Fatalf("explain %s: %v", label, err)
			}
		}
	}
	var plans []planEnvelope11941
	if err := json.Unmarshal([]byte(rawJSON), &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode explain json for %s: err=%v len=%d", label, err, len(plans))
	}
	return plans[0]
}

// scanInfo11941 summarizes how one relation was scanned in a plan.
type scanInfo11941 struct {
	indexNames  []string
	indexOnly   bool
	heapFetches int64
	seqScan     bool
}

// scanInfo11941For collects every scan node touching relation.
func scanInfo11941For(env planEnvelope11941, relation string) scanInfo11941 {
	var info scanInfo11941
	env.Plan.walk(func(n *planNode11941) {
		if n.RelationName != relation {
			return
		}
		if n.NodeType == "Seq Scan" {
			info.seqScan = true
		}
		if n.IndexName != "" {
			info.indexNames = append(info.indexNames, n.IndexName)
		}
		if n.NodeType == "Index Only Scan" {
			info.indexOnly = true
			info.heapFetches += n.HeapFetches
		}
	})
	return info
}

// queryCases11941 derives the measured scans from the shipped CTE builders
// (never hand-copied SQL): active_reducer_work on filtered, empty, all-domain
// ($2 IS NULL), and force_generic_plan modes, live_fence_keys, the standalone
// active-scope subquery, and the full shipped stale_gate_rows anti-join.
type queryCase11941 struct {
	name        string
	query       string
	args        []any
	genericPlan bool
	relation    string
	wantIdx     string
	wantRows    int64
}

func queryCases11941(t *testing.T, now time.Time) []queryCase11941 {
	t.Helper()
	stamp := "'" + now.UTC().Format("2006-01-02 15:04:05.999999-07") + "'::timestamptz"
	active := reducerqueue.ReducerClaimActiveReducerWorkCTE()
	if !strings.Contains(active, "FROM fact_work_items") || !strings.Contains(active, "$2::text[]") {
		t.Fatalf("shipped active_reducer_work CTE shape drifted:\n%s", active)
	}
	activeFor := func(lane string) string {
		q := strings.ReplaceAll(active, "$1", stamp)
		q = strings.ReplaceAll(q, "$2::text[]", "ARRAY['"+lane+"']::text[]")
		return "WITH " + q + " SELECT count(*) FROM active_reducer_work"
	}
	activeParam := "WITH " + active + " SELECT count(*) FROM active_reducer_work"
	fence := reducerqueue.ReducerClaimLiveFenceKeysCTE()
	if !strings.Contains(fence, "status IN ('claimed', 'running')") {
		t.Fatalf("shipped live_fence_keys CTE shape drifted:\n%s", fence)
	}
	stale := reducerqueue.ReducerClaimStaleGateCTEs()
	for _, needle := range []string{
		"SELECT active_generation_id, scope_id",
		"FROM ingestion_scopes",
		"WHERE active_generation_id IS NOT NULL",
	} {
		if !strings.Contains(stale, needle) {
			t.Fatalf("shipped stale gate missing active-scope fragment %q", needle)
		}
	}
	fullStaleAntiJoin := "WITH " + reducerClaimReadinessCTEs() + ",\n" + active + ",\n" + stale + "\nSELECT count(*) FROM stale_gate_rows"
	return []queryCase11941{
		// Pending/retrying slots (1,460) sit in the filtered lane;
		// the 40 claimed/running holders spread over 20 other lanes,
		// as live leases do across domains.
		{name: "active_filtered_lane", query: activeFor("workload_materialization"), relation: "fact_work_items", wantIdx: activeClaimIdx11941, wantRows: 1460},
		{name: "active_empty_lane", query: activeFor("no_such_lane_11941"), relation: "fact_work_items", wantIdx: activeClaimIdx11941, wantRows: 0},
		{name: "active_all_domains_null", query: activeParam, args: []any{now.UTC(), nil}, relation: "fact_work_items", wantIdx: activeClaimIdx11941, wantRows: 1500},
		{name: "active_generic_plan_filtered", query: activeParam, args: []any{now.UTC(), []string{"workload_materialization"}}, genericPlan: true, relation: "fact_work_items", wantIdx: activeClaimIdx11941, wantRows: 1460},
		{name: "active_generic_plan_null", query: activeParam, args: []any{now.UTC(), nil}, genericPlan: true, relation: "fact_work_items", wantIdx: activeClaimIdx11941, wantRows: 1500},
		{name: "live_fence_keys", query: "WITH " + fence + " SELECT count(*) FROM live_fence_keys", relation: "fact_work_items", wantIdx: liveFenceIdx11941, wantRows: 40},
		// The scope_id predicate keeps both projected columns live, as
		// the shipped anti-join does; a bare count(*) would let the
		// planner drop scope_id and cover the read with the old
		// single-column unique index, hiding the heap cost 549 removes.
		{name: "stale_gate_active_scopes", query: "SELECT count(*) FROM (SELECT active_generation_id, scope_id FROM ingestion_scopes WHERE active_generation_id IS NOT NULL OFFSET 0) AS active_scope WHERE active_scope.scope_id <> '' AND active_scope.active_generation_id <> ''", relation: "ingestion_scopes", wantIdx: scopeCoverIdx11941, wantRows: 4000},
		{name: "stale_gate_rows_full_antijoin", query: fullStaleAntiJoin, args: []any{now.UTC(), []string{"workload_materialization"}}, relation: "ingestion_scopes", wantIdx: scopeCoverIdx11941, wantRows: 0},
	}
}

// TestReducerQueueActiveIndexes11941Live proves #11941 on live PG18.
func TestReducerQueueActiveIndexes11941Live(t *testing.T) {
	db, ctx := open11941ProofDB(t)
	defs := migrationDefs11941(t)

	assertIndex11941(t, ctx, db, activeClaimIdx11941, true, "(domain, status, visible_at)", "status = ANY (ARRAY['pending'::text, 'retrying'::text, 'claimed'::text, 'running'::text])")
	assertIndex11941(t, ctx, db, liveFenceIdx11941, true, "(status)", "status = ANY (ARRAY['claimed'::text, 'running'::text])")
	assertIndex11941(t, ctx, db, scopeCoverIdx11941, true, "(active_generation_id) INCLUDE (scope_id)", "active_generation_id IS NOT NULL")
	assertIndex11941(t, ctx, db, conflictClaimIdx11941, false)

	var idxCount int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'fact_work_items'`).Scan(&idxCount); err != nil {
		t.Fatalf("count fact_work_items indexes: %v", err)
	}
	t.Logf("fact_work_items index count after 550 = %d (want <= 15)", idxCount)
	if idxCount > 15 {
		t.Fatalf("fact_work_items index count = %d, want <= 15 (14 + 2 - 1)", idxCount)
	}

	// Idempotent re-apply of all four migrations.
	if err := postgres.ApplyDefinitions(ctx, postgres.SQLDB{DB: db}, defs); err != nil {
		t.Fatalf("re-apply migrations 547-550: %v", err)
	}
	assertIndex11941(t, ctx, db, activeClaimIdx11941, true)
	assertIndex11941(t, ctx, db, liveFenceIdx11941, true)
	assertIndex11941(t, ctx, db, scopeCoverIdx11941, true)
	assertIndex11941(t, ctx, db, conflictClaimIdx11941, false)

	seed11941Fixture(t, ctx, db)
	cases := queryCases11941(t, time.Now().Add(2*time.Hour))

	// BEFORE: drop 547-549 so the shipped scans fall back to the
	// non-partial indexes / sequential scan.
	for _, name := range []string{activeClaimIdx11941, liveFenceIdx11941, scopeCoverIdx11941} {
		if _, err := db.ExecContext(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+name); err != nil {
			t.Fatalf("drop %s for BEFORE baseline: %v", name, err)
		}
	}
	// Churn claimed/terminal rows to bloat the surviving indexes the
	// way 38.9M live updates bloated them in production: dead entries
	// spread live claimed rows across many leaf pages of
	// fact_work_items_reducer_live_lease_uniq and the non-partial
	// stage/status indexes. The rebuilt 547-549 indexes are compact.
	for range 6 {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, lease_owner, claim_until, visible_at,
    payload, created_at, updated_at
)
SELECT format('churn-11941-%06s', i), format('scope-11941-%05s', 0), format('gen-11941-%05s', 0),
       'reducer', 'workload_materialization', 'scope', format('churn-ck-%06s', i),
       CASE WHEN i % 2 = 0 THEN 'claimed' ELSE 'succeeded' END,
       1, 'churn-owner', now() - interval '1 hour', NULL,
       jsonb_build_object('source_system', 'git', 'entity_key', format('churn-%06s', i)),
       now(), now()
FROM generate_series(1, 5000) AS i`); err != nil {
			t.Fatalf("churn insert #11941 fixture: %v", err)
		}
		if _, err := db.ExecContext(ctx,
			`DELETE FROM fact_work_items WHERE work_item_id LIKE 'churn-11941-%'`); err != nil {
			t.Fatalf("churn delete #11941 fixture: %v", err)
		}
	}
	for _, stmt := range []string{"VACUUM ANALYZE fact_work_items", "VACUUM ANALYZE ingestion_scopes"} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s (before): %v", stmt, err)
		}
	}
	// Bootstrap seeds its own active scopes, so the stale-gate case
	// expects the seeded 4,000 plus whatever the install already held.
	for i := range cases {
		if cases[i].name == "stale_gate_active_scopes" {
			var activeScopes int64
			if err := db.QueryRowContext(ctx,
				`SELECT count(*) FROM ingestion_scopes WHERE active_generation_id IS NOT NULL`).Scan(&activeScopes); err != nil {
				t.Fatalf("count active ingestion_scopes: %v", err)
			}
			if activeScopes < 4000 {
				t.Fatalf("active ingestion_scopes = %d, want at least the seeded 4000", activeScopes)
			}
			cases[i].wantRows = activeScopes
		}
	}
	before := make(map[string]planEnvelope11941, len(cases))
	for _, tc := range cases {
		var rows int64
		if err := db.QueryRowContext(ctx, tc.query, tc.args...).Scan(&rows); err != nil {
			t.Fatalf("BEFORE run %s: %v", tc.name, err)
		}
		if rows != tc.wantRows {
			t.Fatalf("BEFORE %s rows = %d, want %d", tc.name, rows, tc.wantRows)
		}
		env := explain11941(t, ctx, db, "before/"+tc.name, tc.query, tc.genericPlan, tc.args...)
		before[tc.name] = env
		info := scanInfo11941For(env, tc.relation)
		t.Logf("BEFORE %s: exec=%.3fms buffers=%d indexes=%v seq=%t",
			tc.name, env.ExecutionTime, env.Plan.totalBuffers(), info.indexNames, info.seqScan)
	}

	// AFTER: rebuild 547-549 through the shipped definitions.
	if err := postgres.ApplyDefinitions(ctx, postgres.SQLDB{DB: db}, defs[:3]); err != nil {
		t.Fatalf("rebuild migrations 547-549: %v", err)
	}
	for _, stmt := range []string{"VACUUM ANALYZE fact_work_items", "VACUUM ANALYZE ingestion_scopes"} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s (after): %v", stmt, err)
		}
	}
	for _, tc := range cases {
		var rows int64
		if err := db.QueryRowContext(ctx, tc.query, tc.args...).Scan(&rows); err != nil {
			t.Fatalf("AFTER run %s: %v", tc.name, err)
		}
		if rows != tc.wantRows {
			t.Fatalf("AFTER %s rows = %d, want %d", tc.name, rows, tc.wantRows)
		}
		env := explain11941(t, ctx, db, "after/"+tc.name, tc.query, tc.genericPlan, tc.args...)
		info := scanInfo11941For(env, tc.relation)
		beforeBuf := before[tc.name].Plan.totalBuffers()
		t.Logf("AFTER %s: exec=%.3fms buffers=%d (before=%.3fms/%d buffers) indexes=%v index_only=%t heap_fetches=%d seq=%t",
			tc.name, env.ExecutionTime, env.Plan.totalBuffers(),
			before[tc.name].ExecutionTime, beforeBuf,
			info.indexNames, info.indexOnly, info.heapFetches, info.seqScan)

		usedWant := false
		for _, name := range info.indexNames {
			if name == tc.wantIdx {
				usedWant = true
			}
		}
		if !usedWant {
			t.Fatalf("AFTER %s did not use %s (indexes=%v seq=%t)", tc.name, tc.wantIdx, info.indexNames, info.seqScan)
		}
		if tc.relation == "ingestion_scopes" {
			if !info.indexOnly {
				t.Fatalf("AFTER %s was not an Index Only Scan (indexes=%v)", tc.name, info.indexNames)
			}
			if info.heapFetches != 0 {
				t.Fatalf("AFTER %s Heap Fetches = %d, want 0 after VACUUM", tc.name, info.heapFetches)
			}
		}
		// Fresh indexes carry none of the live table's B-tree bloat, so
		// fact_work_items buffer traffic is dominated by identical heap
		// fetches for the active rows themselves (equal on this fixture): the fixture contract is the new index
		// choice with no buffer regression. The ingestion_scopes read
		// must strictly improve, because 549 removes its heap traffic
		// outright rather than only shrinking index leaves.
		if tc.relation == "ingestion_scopes" && env.Plan.totalBuffers() >= beforeBuf {
			t.Fatalf("AFTER %s buffers = %d, want strictly fewer than BEFORE %d",
				tc.name, env.Plan.totalBuffers(), beforeBuf)
		}
		if env.Plan.totalBuffers() > beforeBuf {
			t.Fatalf("AFTER %s buffers = %d, want no regression vs BEFORE %d",
				tc.name, env.Plan.totalBuffers(), beforeBuf)
		}
	}
	assertIndex11941(t, ctx, db, conflictClaimIdx11941, false)
}
