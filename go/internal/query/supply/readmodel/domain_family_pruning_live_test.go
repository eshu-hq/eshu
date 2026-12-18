// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12920 / #11944 disposable PostgreSQL 18.7 proof on the full post-524 LIST-partitioned fact_records schema (all 8 leaves seeded with 8,000+ padded rows) proving 8 -> 1 leaf partition pruning (fact_records_reducer_derived), shared-hit reduction, and exact bidirectional EXCEPT ALL 0/0 parity under both default and force_generic_plan modes for buildDependabotPostureQuery
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type readmodelExplainDoc struct {
	PlanningTime  float64            `json:"Planning Time"`
	ExecutionTime float64            `json:"Execution Time"`
	Plan          readmodelExplainNd `json:"Plan"`
}

type readmodelExplainNd struct {
	NodeType     string               `json:"Node Type"`
	RelationName string               `json:"Relation Name"`
	IndexName    string               `json:"Index Name"`
	ActualLoops  float64              `json:"Actual Loops"`
	SharedHit    int64                `json:"Shared Hit Blocks"`
	SharedRead   int64                `json:"Shared Read Blocks"`
	Plans        []readmodelExplainNd `json:"Plans"`
}

type readmodelExplainStats struct {
	Leaves        []string
	RootSharedHit int64
	PlanningMS    float64
	ExecutionMS   float64
}

func collectReadmodelExecutedLeaves(node readmodelExplainNd, seen map[string]bool) {
	if strings.HasPrefix(node.RelationName, "fact_records_") && node.ActualLoops > 0 {
		seen[node.RelationName] = true
	}
	for _, child := range node.Plans {
		collectReadmodelExecutedLeaves(child, seen)
	}
}

func renderPrepareParamType(t *testing.T, arg any) string {
	t.Helper()
	switch arg.(type) {
	case string:
		return "text"
	case driver.Valuer:
		return "text[]"
	default:
		t.Fatalf("unsupported prepare arg type %T", arg)
		return ""
	}
}

func renderExecuteLiteral(t *testing.T, arg any) string {
	t.Helper()
	quote := func(s string) string {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	switch v := arg.(type) {
	case string:
		return quote(v)
	case driver.Valuer:
		val, err := v.Value()
		if err != nil {
			t.Fatalf("driver.Valuer.Value(): %v", err)
		}
		if val == nil {
			return "NULL::text[]"
		}
		s, ok := val.(string)
		if !ok {
			t.Fatalf("array arg rendered as %T, want string", val)
		}
		return quote(s) + "::text[]"
	default:
		t.Fatalf("unsupported execute arg type %T", arg)
		return ""
	}
}

func explainReadmodelQuery(
	t *testing.T,
	ctx context.Context,
	conn *sql.Conn,
	stmtName string,
	planMode string,
	query string,
	args []any,
) readmodelExplainStats {
	t.Helper()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin explain tx (%s/%s): %v", stmtName, planMode, err)
	}
	defer func() { _ = tx.Rollback() }()

	if planMode != "default" {
		if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planMode); err != nil {
			t.Fatalf("SET LOCAL plan_cache_mode = %s: %v", planMode, err)
		}
	}

	trimmed := strings.TrimSuffix(strings.TrimSpace(query), ";")
	var raw []byte
	if planMode == "force_generic_plan" {
		paramTypes := make([]string, len(args))
		execLits := make([]string, len(args))
		for i, a := range args {
			paramTypes[i] = renderPrepareParamType(t, a)
			execLits[i] = renderExecuteLiteral(t, a)
		}
		prepSQL := fmt.Sprintf("PREPARE %s(%s) AS %s", stmtName, strings.Join(paramTypes, ", "), trimmed)
		if _, err := tx.ExecContext(ctx, prepSQL); err != nil {
			t.Fatalf("PREPARE %s (%s): %v", stmtName, planMode, err)
		}
		defer func() { _, _ = tx.ExecContext(ctx, "DEALLOCATE "+stmtName) }()
		execSQL := fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE %s(%s)", stmtName, strings.Join(execLits, ", "))
		if err := tx.QueryRowContext(ctx, execSQL).Scan(&raw); err != nil {
			t.Fatalf("EXPLAIN EXECUTE %s (%s): %v", stmtName, planMode, err)
		}
	} else {
		explainSQL := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) " + trimmed
		if err := tx.QueryRowContext(ctx, explainSQL, args...).Scan(&raw); err != nil {
			t.Fatalf("EXPLAIN %s (%s): %v", stmtName, planMode, err)
		}
	}

	var docs []readmodelExplainDoc
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("unmarshal EXPLAIN JSON (%s/%s): len=%d err=%v", stmtName, planMode, len(docs), err)
	}
	seen := make(map[string]bool)
	collectReadmodelExecutedLeaves(docs[0].Plan, seen)
	leaves := make([]string, 0, len(seen))
	for leaf := range seen {
		leaves = append(leaves, leaf)
	}
	slices.Sort(leaves)
	return readmodelExplainStats{
		Leaves:        leaves,
		RootSharedHit: docs[0].Plan.SharedHit,
		PlanningMS:    docs[0].PlanningTime,
		ExecutionMS:   docs[0].ExecutionTime,
	}
}

func assertReadmodelBidirectionalParity(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	label string,
	beforeSQL string,
	afterSQL string,
	args []any,
) int64 {
	t.Helper()
	bTrim := strings.TrimSuffix(strings.TrimSpace(beforeSQL), ";")
	aTrim := strings.TrimSuffix(strings.TrimSpace(afterSQL), ";")
	paritySQL := fmt.Sprintf(`
SELECT
  (SELECT COUNT(*) FROM (%s) AS _b_cnt),
  (SELECT COUNT(*) FROM (%s) AS _a_cnt),
  (SELECT COUNT(*) FROM (
    SELECT row_to_json(_b)::text FROM (%s) AS _b
    EXCEPT ALL
    SELECT row_to_json(_a)::text FROM (%s) AS _a
  ) AS _b_minus_a),
  (SELECT COUNT(*) FROM (
    SELECT row_to_json(_a)::text FROM (%s) AS _a
    EXCEPT ALL
    SELECT row_to_json(_b)::text FROM (%s) AS _b
  ) AS _a_minus_b)`, bTrim, aTrim, bTrim, aTrim, aTrim, bTrim)
	var beforeCount, afterCount, bMinusA, aMinusB int64
	if err := db.QueryRowContext(ctx, paritySQL, args...).Scan(&beforeCount, &afterCount, &bMinusA, &aMinusB); err != nil {
		t.Fatalf("%s parity query failed: %v", label, err)
	}
	if beforeCount != afterCount || bMinusA != 0 || aMinusB != 0 || afterCount == 0 {
		t.Fatalf("%s parity mismatch: before=%d after=%d (before EXCEPT after)=%d (after EXCEPT before)=%d",
			label, beforeCount, afterCount, bMinusA, aMinusB)
	}
	t.Logf("PARITY | %-28s | rows=%d | EXCEPT=%d/%d", label, afterCount, bMinusA, aMinusB)
	return afterCount
}

func seedReadmodelPruningCorpus(t *testing.T, ctx context.Context, db *sql.DB, now time.Time) {
	t.Helper()

	scopes := []struct {
		scopeID, scopeKind, sourceSystem, sourceKey, collectorKind, genID string
	}{
		{"scope:prune:bg", "repository", "git", "repository:bg", "git", "gen:prune:bg"},
		{"scope:prune:dependabot", "security_alert", "github", "repo:prune-readmodel", "security_alert", "gen:prune:dependabot"},
	}
	for _, sc := range scopes {
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id, payload
) VALUES ($1, $2, $3, $4, $5, $1, $6, $6, 'active', $7, '{}'::jsonb)`,
			sc.scopeID, sc.scopeKind, sc.sourceSystem, sc.sourceKey, sc.collectorKind, now, sc.genID); err != nil {
			t.Fatalf("seed ingestion_scope %s: %v", sc.scopeID, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, status, observed_at, ingested_at, activated_at, payload
) VALUES ($1, $2, 'snapshot', 'active', $3, $3, $3, '{}'::jsonb)`,
			sc.genID, sc.scopeID, now); err != nil {
			t.Fatalf("seed scope_generation %s: %v", sc.genID, err)
		}
	}
	// Superseded generation for dependabot to confirm active-generation filtering.
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, status, observed_at, ingested_at, payload
) VALUES ('gen:prune:dependabot-old', 'scope:prune:dependabot', 'snapshot', 'superseded', $1, $1, '{}'::jsonb)`,
		now.Add(-time.Hour)); err != nil {
		t.Fatalf("seed superseded generation: %v", err)
	}

	// Dependabot reconciliation facts: 2 active positive rows, 1 superseded row, 1 tombstone.
	depRows := []struct {
		id, gen, key, payload string
		tomb                  bool
	}{
		{
			"fact:prune:dep:1", "gen:prune:dependabot", "dep:1",
			`{"provider":"github","provider_alert_id":"101","provider_repository_id":"repo-gh-1","repository_id":"repository:repo-prune-readmodel","package_id":"pkg:golang/example.com/a","cve_ids":["CVE-2026-12920"],"ghsa_ids":["GHSA-1292-0001-aaaa"],"severity":"high","provider_state":"open","reconciliation_status":"matched"}`,
			false,
		},
		{
			"fact:prune:dep:2", "gen:prune:dependabot", "dep:2",
			`{"provider":"github","provider_alert_id":"102","provider_repository_id":"repo-gh-1","repository_id":"repository:repo-prune-readmodel","package_id":"pkg:golang/example.com/b","cve_ids":["CVE-2026-12921"],"ghsa_ids":["GHSA-1292-0002-bbbb"],"severity":"medium","provider_state":"fixed","reconciliation_status":"fixed"}`,
			false,
		},
		{
			"fact:prune:dep:old", "gen:prune:dependabot-old", "dep:old",
			`{"provider":"github","provider_alert_id":"103","provider_repository_id":"repo-gh-1","repository_id":"repository:repo-prune-readmodel","package_id":"pkg:golang/example.com/c","cve_ids":["CVE-2026-12922"],"ghsa_ids":["GHSA-1292-0003-cccc"],"severity":"low","provider_state":"open","reconciliation_status":"matched"}`,
			false,
		},
		{
			"fact:prune:dep:tomb", "gen:prune:dependabot", "dep:tomb",
			`{"provider":"github","provider_alert_id":"104","provider_repository_id":"repo-gh-1","repository_id":"repository:repo-prune-readmodel","package_id":"pkg:golang/example.com/d","cve_ids":["CVE-2026-12923"],"ghsa_ids":["GHSA-1292-0004-dddd"],"severity":"critical","provider_state":"open","reconciliation_status":"matched"}`,
			true,
		},
	}
	for _, r := range depRows {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family,
    stable_fact_key, schema_version, collector_kind, fencing_token,
    source_confidence, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload
) VALUES (
    $1, 'scope:prune:dependabot', $2, 'reducer_security_alert_reconciliation', 'reducer_derived',
    $1, '1.0.0', 'security_alert', 1,
    'authoritative', 'github', $3,
    $4, $4, $5, $6::jsonb
)`, r.id, r.gen, r.key, now, r.tomb, r.payload); err != nil {
			t.Fatalf("seed dependabot fact %s: %v", r.id, err)
		}
	}

	// Seed 1,000 padded background rows per each of the 8 LIST-partition leaves
	// (8,000 background rows total) so unpruned scans walk multiple heap pages
	// across all 8 leaves.
	bulkLeaves := []struct {
		family string
		kind   string
	}{
		{"code", "file"},
		{"documentation", "documentation_document"},
		{"cloud_infra", "aws_resource"},
		{"identity_secrets", "aws_iam_principal"},
		{"kubernetes_runtime", "kubernetes_live.namespace"},
		{"supply_chain", "sbom.component"},
		{"operations", "incident.record"},
		{"reducer_derived", "reducer_workload_identity"},
	}
	for _, leaf := range bulkLeaves {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family,
    stable_fact_key, schema_version, collector_kind, fencing_token,
    source_confidence, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload
)
SELECT
    $1 || ':bg:' || g, 'scope:prune:bg', 'gen:prune:bg', $2, $1,
    $1 || ':bg:' || g, '1.0.0', 'test', 1,
    'authoritative', 'test', $1 || ':bg:' || g,
    $3, $3, FALSE,
    jsonb_build_object('seq', g, 'pad', repeat('x', 256))
FROM generate_series(1, 1000) AS g`, leaf.family, leaf.kind, now); err != nil {
			t.Fatalf("seed 1,000 padded rows in leaf %s: %v", leaf.family, err)
		}
	}

	for _, tbl := range []string{
		"fact_records",
		"ingestion_scopes",
		"scope_generations",
	} {
		if _, err := db.ExecContext(ctx, "ANALYZE "+tbl); err != nil {
			t.Fatalf("ANALYZE %s: %v", tbl, err)
		}
	}
}

func TestDependabotPostureDomainFamilyPartitionPruningLive(t *testing.T) {
	ctx, db := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_POSTGRES_DSN"),
		os.Getenv("ESHU_POSTGRES_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: database})
		},
	)

	// 1. Verify post-524 partitioned schema.
	var relkind string
	if err := db.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = to_regclass('fact_records')`).Scan(&relkind); err != nil {
		t.Fatalf("probe fact_records relkind: %v", err)
	}
	if relkind != "p" {
		t.Fatalf("fact_records relkind = %q, want 'p' (post-524 LIST partitioned)", relkind)
	}
	var childCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_inherits WHERE inhparent = to_regclass('fact_records')`).Scan(&childCount); err != nil {
		t.Fatalf("count fact_records leaf partitions: %v", err)
	}
	if childCount != 8 {
		t.Fatalf("fact_records leaf partitions = %d, want 8", childCount)
	}

	// 2. Seed 8,000+ rows across all 8 leaves.
	now := time.Date(2026, time.December, 18, 12, 0, 0, 0, time.UTC)
	seedReadmodelPruningCorpus(t, ctx, db, now)

	var totalFactRows int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fact_records`).Scan(&totalFactRows); err != nil {
		t.Fatalf("count seeded fact_records: %v", err)
	}
	if totalFactRows < 8000 {
		t.Fatalf("seeded fact_records count = %d, want >= 8000", totalFactRows)
	}

	depAllSQL, depAllArgs := buildDependabotPostureQuery("repository:repo-prune-readmodel", Grant{AllScopes: true})
	depScopedSQL, depScopedArgs := buildDependabotPostureQuery("repository:repo-prune-readmodel", Grant{
		AllowedRepositoryIDs: []string{"repository:repo-prune-readmodel"},
		AllowedScopeIDs:      []string{"scope:prune:other"},
	})
	stripDepPred := func(q string) string {
		stripped := strings.Replace(q, "\n    AND fact.domain_family = 'reducer_derived'", "", 1)
		if stripped == q {
			t.Fatalf("dependabot query missing expected domain_family predicate:\n%s", q)
		}
		return stripped
	}

	type proofCase struct {
		name      string
		beforeSQL string
		afterSQL  string
		args      []any
	}
	cases := []proofCase{
		{
			name:      "dependabot_posture_all_scopes",
			beforeSQL: stripDepPred(depAllSQL),
			afterSQL:  depAllSQL,
			args:      depAllArgs,
		},
		{
			name:      "dependabot_posture_scoped",
			beforeSQL: stripDepPred(depScopedSQL),
			afterSQL:  depScopedSQL,
			args:      depScopedArgs,
		},
	}

	explainConn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire explain conn: %v", err)
	}
	defer func() { _ = explainConn.Close() }()

	wantLeaves := []string{"fact_records_reducer_derived"}
	for idx, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows := assertReadmodelBidirectionalParity(t, ctx, db, tc.name, tc.beforeSQL, tc.afterSQL, tc.args)
			for _, mode := range []string{"default", "force_generic_plan"} {
				before := explainReadmodelQuery(t, ctx, explainConn, fmt.Sprintf("rm_before_%d", idx), mode, tc.beforeSQL, tc.args)
				after := explainReadmodelQuery(t, ctx, explainConn, fmt.Sprintf("rm_after_%d", idx), mode, tc.afterSQL, tc.args)
				t.Logf("EXPLAIN | %-29s | %-18s | rows=%d | BEFORE leaves=%d %v shared_hit=%d plan_ms=%.3f exec_ms=%.3f | AFTER leaves=%d %v shared_hit=%d plan_ms=%.3f exec_ms=%.3f",
					tc.name, mode, rows,
					len(before.Leaves), before.Leaves, before.RootSharedHit, before.PlanningMS, before.ExecutionMS,
					len(after.Leaves), after.Leaves, after.RootSharedHit, after.PlanningMS, after.ExecutionMS,
				)
				if !slices.Equal(after.Leaves, wantLeaves) {
					t.Errorf("%s (%s) AFTER executed leaves = %v, want %v", tc.name, mode, after.Leaves, wantLeaves)
				}
				if len(before.Leaves) != 8 {
					t.Errorf("%s (%s) BEFORE executed leaves = %d (%v), want 8", tc.name, mode, len(before.Leaves), before.Leaves)
				}
				if after.RootSharedHit >= before.RootSharedHit {
					t.Errorf("%s (%s) AFTER shared_hit = %d, want strictly less than BEFORE %d", tc.name, mode, after.RootSharedHit, before.RootSharedHit)
				}
			}
		})
	}
}
