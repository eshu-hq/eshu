// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11991 differential EXCEPT ALL (0/0) and generic+custom EXPLAIN plan proof for dropping source_scoped_projector_work CTE and pushing source_system filters into sweep CTEs and candidate_pool, untagged and gated by ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN; Postgres only; about 8s locally; enrolled in live-postgres-readiness
//eshu:readiness:env ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

type sourceFilterPlanNode struct {
	NodeType                  string                 `json:"Node Type"`
	SubplanName               string                 `json:"Subplan Name"`
	RelationName              string                 `json:"Relation Name"`
	Alias                     string                 `json:"Alias"`
	ActualRows                float64                `json:"Actual Rows"`
	ActualLoops               float64                `json:"Actual Loops"`
	RowsRemovedByFilter       float64                `json:"Rows Removed by Filter"`
	RowsRemovedByIndexRecheck float64                `json:"Rows Removed by Index Recheck"`
	SharedHitBlocks           int64                  `json:"Shared Hit Blocks"`
	SharedReadBlocks          int64                  `json:"Shared Read Blocks"`
	Plans                     []sourceFilterPlanNode `json:"Plans"`
}

func walkSourceFilterPlan(node sourceFilterPlanNode, fn func(sourceFilterPlanNode)) {
	fn(node)
	for _, child := range node.Plans {
		walkSourceFilterPlan(child, fn)
	}
}

type candidatePoolRow struct {
	workItemID          string
	scopeID             string
	snapshotFence       int64
	updatedAt           time.Time
	reclaimRank         int
	sourceInflightCount int64
	sourceFairRank      int
}

func seedSourceFilterDifferentialFixture(t *testing.T, database *sql.DB, at time.Time) {
	t.Helper()
	type scopeSeed struct {
		id     string
		source string
	}
	scopes := []scopeSeed{
		{"git-ready", "git"},
		{"git-retrying", "git"},
		{"git-future", "git"},
		{"git-stale-dup", "git"},
		{"git-supersedable-b1", "git"},
		{"git-supersedable-dl", "git"},
		{"git-supersedable-b2", "git"},
		{"git-live-only", "git"},
		{"git-succeeded", "git"},
		{"aws-ready", "aws"},
		{"aws-stale-dup", "aws"},
		{"aws-supersedable-b1", "aws"},
		{"aws-supersedable-b2", "aws"},
		{"tf-ready", "terraform"},
	}
	for _, sc := range scopes {
		seedSortedLockScope(t, database, sc.id, sc.source)
	}

	insertRow := func(scopeID, genID, genStatus, workStatus string, isDelta bool, ingestedAt, visibleAt, updatedAt time.Time, claimUntil *time.Time) {
		if _, err := database.Exec(`
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, is_delta
) VALUES ($1, $2, 'push', $3, $3, $4, $5)`,
			genID, scopeID, ingestedAt, genStatus, isDelta); err != nil {
			t.Fatalf("insert generation %s: %v", genID, err)
		}
		var owner any
		if claimUntil != nil {
			owner = "other-worker"
		}
		if _, err := database.Exec(`
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload, created_at, updated_at, last_attempt_at
) VALUES ($1, $2, $3, 'projector', 'source_local', $4, 1, $5, $6, $7, '{}'::jsonb, $8, $8, $8)`,
			projectorWorkItemID(scopeID, genID), scopeID, genID, workStatus, owner, claimUntil, visibleAt, updatedAt); err != nil {
			t.Fatalf("insert work %s: %v", genID, err)
		}
	}

	past := func(d time.Duration) *time.Time { v := at.Add(-d); return &v }
	future := func(d time.Duration) *time.Time { v := at.Add(d); return &v }

	// Historical succeeded + standalone dead_letter noise.
	insertRow("git-succeeded", "gen-git-succ-1", "active", "succeeded", false, at.Add(-10*time.Hour), at.Add(-10*time.Hour), at.Add(-10*time.Hour), nil)
	insertRow("git-succeeded", "gen-git-dl-solo", "failed", "dead_letter", false, at.Add(-9*time.Hour), at.Add(-9*time.Hour), at.Add(-9*time.Hour), nil)

	// Eligible pending / retrying / expired-alone / future-visible rows across sources.
	insertRow("git-ready", "gen-git-ready", "pending", "pending", false, at.Add(-3*time.Hour), at.Add(-3*time.Hour), at.Add(-3*time.Hour), nil)
	insertRow("git-retrying", "gen-git-retry", "pending", "retrying", false, at.Add(-2*time.Hour), at.Add(-2*time.Hour), at.Add(-2*time.Hour), nil)
	insertRow("git-future", "gen-git-future", "pending", "pending", false, at.Add(-2*time.Hour), at.Add(time.Hour), at.Add(-2*time.Hour), nil)
	insertRow("aws-ready", "gen-aws-ready", "pending", "pending", false, at.Add(-2*time.Hour), at.Add(-2*time.Hour), at.Add(-2*time.Hour), nil)
	insertRow("tf-ready", "gen-tf-ready", "pending", "claimed", false, at.Add(-2*time.Hour), at.Add(-2*time.Hour), at.Add(-2*time.Hour), past(10*time.Minute))

	// Live lease only (counts toward projector_source_inflight_count).
	insertRow("git-live-only", "gen-git-live", "pending", "running", false, at.Add(-4*time.Hour), at.Add(-4*time.Hour), at.Add(-4*time.Hour), future(time.Hour))

	// Stale duplicates alongside live leases (in git and aws).
	insertRow("git-stale-dup", "gen-git-dup-live", "pending", "running", false, at.Add(-time.Hour), at.Add(-time.Hour), at.Add(-time.Hour), future(time.Hour))
	insertRow("git-stale-dup", "gen-git-dup-exp-c", "pending", "claimed", false, at.Add(-2*time.Hour), at.Add(-2*time.Hour), at.Add(-2*time.Hour), past(5*time.Minute))
	insertRow("git-stale-dup", "gen-git-dup-exp-r", "pending", "running", false, at.Add(-3*time.Hour), at.Add(-3*time.Hour), at.Add(-3*time.Hour), past(15*time.Minute))
	insertRow("aws-stale-dup", "gen-aws-dup-live", "pending", "claimed", false, at.Add(-time.Hour), at.Add(-time.Hour), at.Add(-time.Hour), future(time.Hour))
	insertRow("aws-stale-dup", "gen-aws-dup-exp", "pending", "running", false, at.Add(-2*time.Hour), at.Add(-2*time.Hour), at.Add(-2*time.Hour), past(5*time.Minute))

	// Supersedable branch 1 (pending, retrying, failed, dead_letter behind newer full).
	insertRow("git-supersedable-b1", "gen-git-b1-old", "pending", "pending", false, at.Add(-5*time.Hour), at.Add(-5*time.Hour), at.Add(-5*time.Hour), nil)
	insertRow("git-supersedable-b1", "gen-git-b1-new", "pending", "pending", false, at.Add(-time.Hour), at.Add(-time.Hour), at.Add(-time.Hour), nil)
	insertRow("git-supersedable-dl", "gen-git-dl-old", "failed", "dead_letter", true, at.Add(-5*time.Hour), at.Add(-5*time.Hour), at.Add(-5*time.Hour), nil)
	insertRow("git-supersedable-dl", "gen-git-dl-new", "pending", "pending", true, at.Add(-time.Hour), at.Add(-time.Hour), at.Add(-time.Hour), nil)
	insertRow("aws-supersedable-b1", "gen-aws-b1-old", "pending", "retrying", true, at.Add(-4*time.Hour), at.Add(-4*time.Hour), at.Add(-4*time.Hour), nil)
	insertRow("aws-supersedable-b1", "gen-aws-b1-new", "pending", "pending", true, at.Add(-time.Hour), at.Add(-time.Hour), at.Add(-time.Hour), nil)

	// Supersedable branch 2 (superseded generation with pending + expired claimed).
	insertRow("git-supersedable-b2", "gen-git-b2-p", "superseded", "pending", false, at.Add(-4*time.Hour), at.Add(-4*time.Hour), at.Add(-4*time.Hour), nil)
	insertRow("git-supersedable-b2", "gen-git-b2-exp", "superseded", "claimed", false, at.Add(-3*time.Hour), at.Add(-3*time.Hour), at.Add(-3*time.Hour), past(5*time.Minute))
	insertRow("aws-supersedable-b2", "gen-aws-b2-p", "superseded", "retrying", false, at.Add(-4*time.Hour), at.Add(-4*time.Hour), at.Add(-4*time.Hour), nil)
}

func assertSourceFilterExceptAllZero(t *testing.T, ctx context.Context, database *sql.DB, label, shippedSQL, legacySQL string, args ...any) int {
	t.Helper()
	tx, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("%s begin: %v", label, err)
	}
	defer func() { _ = tx.Rollback() }()

	var shippedCount, legacyCount, diffAB, diffBA int
	if err := tx.QueryRowContext(ctx, fmt.Sprintf("SELECT count(*) FROM (%s) s", shippedSQL), args...).Scan(&shippedCount); err != nil {
		t.Fatalf("%s shipped count: %v", label, err)
	}
	if err := tx.QueryRowContext(ctx, fmt.Sprintf("SELECT count(*) FROM (%s) l", legacySQL), args...).Scan(&legacyCount); err != nil {
		t.Fatalf("%s legacy count: %v", label, err)
	}
	if err := tx.QueryRowContext(ctx, fmt.Sprintf("SELECT count(*) FROM ((%s) EXCEPT ALL (%s)) d", shippedSQL, legacySQL), args...).Scan(&diffAB); err != nil {
		t.Fatalf("%s shipped EXCEPT ALL legacy: %v", label, err)
	}
	if err := tx.QueryRowContext(ctx, fmt.Sprintf("SELECT count(*) FROM ((%s) EXCEPT ALL (%s)) d", legacySQL, shippedSQL), args...).Scan(&diffBA); err != nil {
		t.Fatalf("%s legacy EXCEPT ALL shipped: %v", label, err)
	}
	t.Logf("%s: shipped=%d legacy=%d EXCEPT_ALL=%d/%d", label, shippedCount, legacyCount, diffAB, diffBA)
	if diffAB != 0 || diffBA != 0 {
		t.Fatalf("%s EXCEPT ALL mismatch: shipped=%d legacy=%d diff=%d/%d", label, shippedCount, legacyCount, diffAB, diffBA)
	}
	return shippedCount
}

func runCandidatePoolInRollback(t *testing.T, ctx context.Context, database *sql.DB, query string, at time.Time, sourceSystem string) []candidatePoolRow {
	t.Helper()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin candidate_pool tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, query, at, "diff-owner", at.Add(time.Minute), sourceSystem)
	if err != nil {
		t.Fatalf("query candidate_pool: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []candidatePoolRow
	for rows.Next() {
		var r candidatePoolRow
		if err := rows.Scan(&r.workItemID, &r.scopeID, &r.snapshotFence, &r.updatedAt, &r.reclaimRank, &r.sourceInflightCount, &r.sourceFairRank); err != nil {
			t.Fatalf("scan candidate_pool: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("candidate_pool rows err: %v", err)
	}
	return out
}

func assertCandidatePoolExceptAllZero(t *testing.T, ctx context.Context, database *sql.DB, label string, shipped, legacy []candidatePoolRow) {
	t.Helper()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("%s begin temp diff tx: %v", label, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, table := range []string{"diff_pool_shipped", "diff_pool_legacy"} {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
CREATE TEMP TABLE %s (
    work_item_id TEXT,
    scope_id TEXT,
    snapshot_fence BIGINT,
    updated_at TIMESTAMPTZ,
    reclaim_rank INT,
    projector_source_inflight_count BIGINT,
    projector_source_fair_rank INT
) ON COMMIT DROP`, table)); err != nil {
			t.Fatalf("%s create temp table %s: %v", label, table, err)
		}
	}
	insertRows := func(table string, rows []candidatePoolRow) {
		for _, r := range rows {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("INSERT INTO %s VALUES ($1,$2,$3,$4,$5,$6,$7)", table),
				r.workItemID, r.scopeID, r.snapshotFence, r.updatedAt, r.reclaimRank, r.sourceInflightCount, r.sourceFairRank); err != nil {
				t.Fatalf("%s insert %s: %v", label, table, err)
			}
		}
	}
	insertRows("diff_pool_shipped", shipped)
	insertRows("diff_pool_legacy", legacy)

	var diffAB, diffBA int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT * FROM diff_pool_shipped EXCEPT ALL SELECT * FROM diff_pool_legacy) d`).Scan(&diffAB); err != nil {
		t.Fatalf("%s shipped EXCEPT ALL legacy: %v", label, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT * FROM diff_pool_legacy EXCEPT ALL SELECT * FROM diff_pool_shipped) d`).Scan(&diffBA); err != nil {
		t.Fatalf("%s legacy EXCEPT ALL shipped: %v", label, err)
	}
	t.Logf("%s: shipped=%d legacy=%d EXCEPT_ALL=%d/%d", label, len(shipped), len(legacy), diffAB, diffBA)
	if diffAB != 0 || diffBA != 0 {
		t.Fatalf("%s EXCEPT ALL mismatch: shipped=%d legacy=%d diff=%d/%d", label, len(shipped), len(legacy), diffAB, diffBA)
	}
}

// TestProjectorClaimSourceFilterDifferentialLive proves row-set equivalence
// (EXCEPT ALL = 0/0) for locked_stale_projector_duplicates,
// supersedable_projector_generations, and candidate_pool between the shipped
// #11991 claim query and the derived legacy source_scoped_projector_work query
// for both unscoped ($4 = ”) and source-scoped ($4 = 'git', 'aws') claims.
func TestProjectorClaimSourceFilterDifferentialLive(t *testing.T) {
	dsn := claimMaintenanceProofDSN(t)
	database := openClaimDeadlockProofDB(t, dsn, 4)
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Second)
	seedSourceFilterDifferentialFixture(t, database, at)

	legacy, counts := dropSourceCTEBeforeText(claimProjectorWorkQuery)
	for name, c := range counts {
		if c != 1 {
			t.Fatalf("dropSourceCTEBeforeText site %s count = %d, want 1", name, c)
		}
	}
	_, shippedDup, ok1 := extractLockedStaleDuplicatesReadOnlySQL(claimProjectorWorkQuery)
	_, legacyDup, ok2 := extractLockedStaleDuplicatesReadOnlySQL(legacy)
	_, shippedSup, ok3 := extractSupersedableGenerationsReadOnlySQL(claimProjectorWorkQuery)
	_, legacySup, ok4 := extractSupersedableGenerationsReadOnlySQL(legacy)
	_, shippedPool, ok5 := extractCandidatePoolQuery(claimProjectorWorkQuery)
	_, legacyPool, ok6 := extractCandidatePoolQuery(legacy)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
		t.Fatalf("failed to derive differential SQL fragments: dup=%v/%v sup=%v/%v pool=%v/%v", ok1, ok2, ok3, ok4, ok5, ok6)
	}

	for _, tc := range []struct {
		source   string
		wantDup  int
		wantSup  int
		wantPool int
	}{
		{source: "", wantDup: 3, wantSup: 6, wantPool: 7},
		{source: "git", wantDup: 2, wantSup: 4, wantPool: 4},
		{source: "aws", wantDup: 1, wantSup: 2, wantPool: 2},
	} {
		t.Run("source_"+tc.source, func(t *testing.T) {
			gotDup := assertSourceFilterExceptAllZero(t, ctx, database, "locked_stale_projector_duplicates("+tc.source+")",
				shippedDup, legacyDup, at, "diff-owner", at.Add(time.Minute), tc.source)
			if gotDup != tc.wantDup {
				t.Fatalf("locked_stale_projector_duplicates(%q) rows = %d, want %d", tc.source, gotDup, tc.wantDup)
			}
			gotSup := assertSourceFilterExceptAllZero(t, ctx, database, "supersedable_projector_generations("+tc.source+")",
				shippedSup, legacySup, at, "diff-owner", at.Add(time.Minute), tc.source)
			if gotSup != tc.wantSup {
				t.Fatalf("supersedable_projector_generations(%q) rows = %d, want %d", tc.source, gotSup, tc.wantSup)
			}
			shippedRows := runCandidatePoolInRollback(t, ctx, database, shippedPool, at, tc.source)
			legacyRows := runCandidatePoolInRollback(t, ctx, database, legacyPool, at, tc.source)
			assertCandidatePoolExceptAllZero(t, ctx, database, "candidate_pool("+tc.source+")", shippedRows, legacyRows)
			if len(shippedRows) != tc.wantPool {
				t.Fatalf("candidate_pool(%q) rows = %d, want %d", tc.source, len(shippedRows), tc.wantPool)
			}
		})
	}
}

func explainPreparedClaimPlan(t *testing.T, ctx context.Context, database *sql.DB, planMode, prepName, query string, at time.Time, sourceSystem string) (sourceFilterPlanNode, string) {
	t.Helper()
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn (%s/%s): %v", planMode, prepName, err)
	}
	defer func() { _ = conn.Close() }()

	runOne := func(suffix, format string, scan func(*sql.Rows) error) {
		stmtName := prepName + suffix
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin explain tx (%s/%s): %v", planMode, stmtName, err)
		}
		defer func() {
			_ = tx.Rollback()
			_, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName)
		}()
		if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planMode); err != nil {
			t.Fatalf("set plan_cache_mode=%s: %v", planMode, err)
		}
		if _, err := tx.ExecContext(ctx, "PREPARE "+stmtName+" (timestamptz, text, timestamptz, text) AS "+query); err != nil {
			t.Fatalf("prepare %s: %v", stmtName, err)
		}
		execSQL := fmt.Sprintf("EXECUTE %s('%s'::timestamptz, 'plan-worker', '%s'::timestamptz, '%s')",
			stmtName, at.UTC().Format(time.RFC3339Nano), at.Add(time.Minute).UTC().Format(time.RFC3339Nano), sourceSystem)
		rows, err := tx.QueryContext(ctx, "EXPLAIN ("+format+") "+execSQL)
		if err != nil {
			t.Fatalf("explain %s %s/%s: %v", format, planMode, stmtName, err)
		}
		defer func() { _ = rows.Close() }()
		if err := scan(rows); err != nil {
			t.Fatalf("scan explain %s %s/%s: %v", format, planMode, stmtName, err)
		}
	}

	var parsed []struct {
		Plan sourceFilterPlanNode `json:"Plan"`
	}
	runOne("_json", "ANALYZE, BUFFERS, FORMAT JSON", func(rows *sql.Rows) error {
		if !rows.Next() {
			return fmt.Errorf("no json plan row")
		}
		var rawJSON []byte
		if err := rows.Scan(&rawJSON); err != nil {
			return err
		}
		if err := json.Unmarshal(rawJSON, &parsed); err != nil || len(parsed) != 1 {
			return fmt.Errorf("unmarshal json plan: %v", err)
		}
		return rows.Err()
	})

	var lines []string
	runOne("_txt", "ANALYZE, BUFFERS", func(rows *sql.Rows) error {
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				return err
			}
			lines = append(lines, line)
		}
		return rows.Err()
	})
	return parsed[0].Plan, strings.Join(lines, "\n")
}

// TestProjectorClaimSourceFilterPlanLive proves under both force_custom_plan
// and force_generic_plan (unscoped $4 and $4 = 'git') on 500 scopes + 5,000
// succeeded rows that claimProjectorWorkQuery executes zero Seq Scans on
// fact_work_items, counts filtered and rechecked rows within bounds, and keeps
// candidate_pool on per-scope ingestion_scopes primary-key probes.
func TestProjectorClaimSourceFilterPlanLive(t *testing.T) {
	dsn := claimMaintenanceProofDSN(t)
	database := openClaimDeadlockProofDB(t, dsn, 4)
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Second)

	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status)
		 SELECT 'pscale-'||i, 'repository', CASE WHEN i % 2 = 0 THEN 'git' ELSE 'aws' END, 'pscale-'||i,
		        CASE WHEN i % 2 = 0 THEN 'git' ELSE 'aws' END, 'pscale-'||i, now(), now(), 'active'
		 FROM generate_series(1, 500) i`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		 SELECT 'pscale-'||s||'-succ-'||g, 'pscale-'||s, 'push', now() - interval '10 days' + (g || ' minutes')::interval,
		        now() - interval '10 days' + (g || ' minutes')::interval, 'superseded'
		 FROM generate_series(1, 500) s, generate_series(1, 10) g`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, visible_at, payload, created_at, updated_at)
		 SELECT 'projector_pscale-'||s||'_succ_'||g, 'pscale-'||s, 'pscale-'||s||'-succ-'||g, 'projector', 'source_local', 'succeeded',
		        1, now() - interval '10 days', '{}'::jsonb, now() - interval '10 days', now() - interval '10 days'
		 FROM generate_series(1, 500) s, generate_series(1, 10) g`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		 SELECT 'pscale-'||s||'-pend', 'pscale-'||s, 'push', now() - interval '1 hour', now() - interval '1 hour', 'pending'
		 FROM generate_series(1, 10) s`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, visible_at, payload, created_at, updated_at)
		 SELECT 'projector_pscale-'||s||'_pend', 'pscale-'||s, 'pscale-'||s||'-pend', 'projector', 'source_local', 'pending',
		        0, now() - interval '1 hour', '{}'::jsonb, now() - interval '1 hour', now() - interval '1 hour'
		 FROM generate_series(1, 10) s`,
		`VACUUM ANALYZE fact_work_items`,
		`ANALYZE scope_generations`,
		`ANALYZE ingestion_scopes`,
		`ANALYZE projector_scope_claim_fences`,
	} {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed plan scale fixture: %v", err)
		}
	}

	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		for _, source := range []string{"", "git"} {
			name := fmt.Sprintf("%s_src_%s", mode, source)
			t.Run(name, func(t *testing.T) {
				plan, text := explainPreparedClaimPlan(t, ctx, database, mode, "claim_plan_"+mode, claimProjectorWorkQuery, at, source)
				t.Logf("%s plan:\n%s", name, text)
				if plan.ActualRows != 1 {
					t.Fatalf("%s claimed %.0f rows, want 1", name, plan.ActualRows)
				}
				var maxWorkRows, maxScopeRows, maxScopeNestedLoopRows, candidatePoolScopeRows float64
				var workSeqScans, scopeSeqScans, candidatePoolScopeSeqScans, scopeMultiLoopSeqScans int
				var sawLegacyCTE bool
				walkSourceFilterPlan(plan, func(n sourceFilterPlanNode) {
					if n.SubplanName == "CTE source_scoped_projector_work" {
						sawLegacyCTE = true
					}
					scanned := (n.ActualRows + n.RowsRemovedByFilter + n.RowsRemovedByIndexRecheck) * n.ActualLoops
					if n.RelationName == "fact_work_items" {
						if n.NodeType == "Seq Scan" && n.ActualLoops > 0 {
							workSeqScans++
						}
						if scanned > maxWorkRows {
							maxWorkRows = scanned
						}
					}
					if n.RelationName == "ingestion_scopes" {
						if n.NodeType == "Seq Scan" && n.ActualLoops > 0 {
							scopeSeqScans++
							if n.ActualLoops > 1 {
								scopeMultiLoopSeqScans++
							}
						}
						if scanned > maxScopeRows {
							maxScopeRows = scanned
						}
						if n.ActualLoops > 1 && scanned > maxScopeNestedLoopRows {
							maxScopeNestedLoopRows = scanned
						}
					}
					if n.SubplanName == "CTE candidate_pool" {
						walkSourceFilterPlan(n, func(sub sourceFilterPlanNode) {
							if sub.RelationName != "ingestion_scopes" {
								return
							}
							if sub.NodeType == "Seq Scan" && sub.ActualLoops > 0 {
								candidatePoolScopeSeqScans++
							}
							subScanned := (sub.ActualRows + sub.RowsRemovedByFilter + sub.RowsRemovedByIndexRecheck) * sub.ActualLoops
							if subScanned > candidatePoolScopeRows {
								candidatePoolScopeRows = subScanned
							}
						})
					}
				})
				t.Logf("%s metrics: sawLegacyCTE=%v workSeqScans=%d scopeSeqScans=%d candidatePoolScopeSeqScans=%d maxWorkRows=%.0f maxScopeRows=%.0f candidatePoolScopeRows=%.0f maxScopeNestedLoopRows=%.0f rootBuffersHit=%d rootBuffersRead=%d",
					name, sawLegacyCTE, workSeqScans, scopeSeqScans, candidatePoolScopeSeqScans, maxWorkRows, maxScopeRows, candidatePoolScopeRows, maxScopeNestedLoopRows, plan.SharedHitBlocks, plan.SharedReadBlocks)
				if sawLegacyCTE {
					t.Errorf("%s materialized legacy CTE source_scoped_projector_work", name)
				}
				if workSeqScans != 0 {
					t.Errorf("%s executed %d Seq Scan nodes on fact_work_items, want 0", name, workSeqScans)
				}
				if candidatePoolScopeSeqScans != 0 {
					t.Errorf("%s executed %d Seq Scan nodes on ingestion_scopes inside CTE candidate_pool, want 0", name, candidatePoolScopeSeqScans)
				}
				if scopeMultiLoopSeqScans != 0 {
					t.Errorf("%s executed %d multi-loop Seq Scan nodes on ingestion_scopes, want 0", name, scopeMultiLoopSeqScans)
				}
				if maxWorkRows >= 500 {
					t.Errorf("%s scanned %.0f fact_work_items rows (threshold < 500); materialized historical succeeded rows", name, maxWorkRows)
				}
				if candidatePoolScopeRows >= 100 {
					t.Errorf("%s scanned %.0f ingestion_scopes rows inside CTE candidate_pool (threshold < 100); expected per-scope pkey probes", name, candidatePoolScopeRows)
				}
				if source == "" && scopeSeqScans != 0 {
					t.Errorf("%s executed %d Seq Scan nodes on ingestion_scopes with $4 = '', want 0", name, scopeSeqScans)
				}
				if source == "" && maxScopeRows >= 100 {
					t.Errorf("%s scanned %.0f ingestion_scopes rows with $4 = '' (threshold < 100); full-scope scan or Nested Loop", name, maxScopeRows)
				}
				if maxScopeNestedLoopRows >= 100 {
					t.Errorf("%s ran a multi-loop Nested Loop scanning %.0f ingestion_scopes rows (threshold < 100)", name, maxScopeNestedLoopRows)
				}
			})
		}
	}
}
