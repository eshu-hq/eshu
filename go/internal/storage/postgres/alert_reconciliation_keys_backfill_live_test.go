// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12012 disposable PostgreSQL 18 proof of the dedicated 2-arm partial-index security-alert key backfill, PostgresPackageWriter atomic sidecar refresh before and after ready stamp, keyless fact convergence, orphan gate, 0/0 EXCEPT ALL equivalence, and partial-index EXPLAIN plan shape; disposable database from ESHU_POSTGRES_DSN with ESHU_POSTGRES_DISPOSABLE=1
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openSecurityAlertBackfillLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run #12012 live security-alert key backfill proofs")
	}
	return postgresproof.OpenDisposableBootstrapDatabase(
		t, dsn, os.Getenv("ESHU_POSTGRES_DISPOSABLE"), 5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return ApplyBootstrap(ctx, SQLDB{DB: database})
		},
	)
}

func seedSecurityAlertBackfillScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, activeGenID string, extraGens ...string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES ($1, 'repository', 'git', $1, 'git', $1, NOW(), NOW(), 'active', $2)
ON CONFLICT (scope_id) DO NOTHING`, scopeID, activeGenID); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	insertGen := func(genID, status string) {
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
) VALUES ($1, $2, 'snapshot', NOW(), NOW(), $3)
ON CONFLICT (generation_id) DO NOTHING`, genID, scopeID, status); err != nil {
			t.Fatalf("seed generation %s/%s: %v", scopeID, genID, err)
		}
	}
	insertGen(activeGenID, "active")
	for _, genID := range extraGens {
		insertGen(genID, "superseded")
	}
}

func TestSecurityAlertKeyBackfillProducerConsumerAndExceptAllLive(t *testing.T) {
	ctx, db := openSecurityAlertBackfillLiveDB(t)
	seedSecurityAlertBackfillScope(t, ctx, db, "scope-1", "gen-1", "gen-old")
	seedSecurityAlertBackfillScope(t, ctx, db, "scope-2", "gen-2")

	// Seed legacy unbackfilled rows (alerts, consumption, keyless empties, tombstone,
	// noise content row, and superseded generation row).
	for _, row := range []struct {
		id, scope, gen, kind string
		tombstone            bool
		payload              string
	}{
		{"a-empty-01", "scope-1", "gen-1", "security_alert.repository_alert", false, `{}`},
		{"a-empty-02", "scope-1", "gen-1", "security_alert.repository_alert", false, `{}`},
		{"a-empty-03", "scope-1", "gen-1", "security_alert.repository_alert", false, `{}`},
		{"a-empty-04", "scope-1", "gen-1", "security_alert.repository_alert", false, `{}`},
		{"a-empty-05", "scope-1", "gen-1", "security_alert.repository_alert", false, `{}`},
		{"a-empty-06", "scope-1", "gen-1", "security_alert.repository_alert", false, `{}`},
		{"f-01-repo-str", "scope-1", "gen-1", "security_alert.repository_alert", false, `{"repository_id": "acme/app"}`},
		{"f-02-repo-num", "scope-1", "gen-1", "security_alert.repository_alert", false, `{"repository_id": 12345}`},
		{"f-03-pkg-cve", "scope-1", "gen-1", "reducer_package_consumption_correlation", false, `{"package_id": "pkg:npm/left-pad", "cve_id": "CVE-2024-0001"}`},
		{"f-04-pkg-bool", "scope-1", "gen-1", "reducer_package_consumption_correlation", false, `{"package_id": true}`},
		{"f-05-cve-arr", "scope-1", "gen-1", "security_alert.repository_alert", false, `{"cve_ids": ["CVE-2024-0002", "CVE-2024-0009"], "ghsa_ids": ["GHSA-1"], "advisory_id": "GHSA-2"}`},
		{"f-06-cve-obj", "scope-2", "gen-2", "security_alert.repository_alert", false, `{"cve_ids": {"CVE-2024-0003": {}}, "ghsa_ids": {"GHSA-3": {}}}`},
		{"f-07-cve-num", "scope-2", "gen-2", "reducer_package_consumption_correlation", false, `{"cve_id": 20240001}`},
		{"f-08-multi-arm", "scope-2", "gen-2", "security_alert.repository_alert", false, `{"repository_id": "acme/app", "package_id": "pkg:npm/left-pad", "cve_id": "CVE-2024-0001", "cve_ids": ["CVE-2024-0002"], "ghsa_ids": ["GHSA-1"], "advisory_id": "GHSA-2"}`},
		{"f-09-num-arr", "scope-2", "gen-2", "security_alert.repository_alert", false, `{"cve_ids": [20240002]}`},
		{"f-10-noise", "scope-2", "gen-2", "security_alert.repository_alert", false, `{"repository_id": "other/repo"}`},
		{"f-11-empty", "scope-2", "gen-2", "security_alert.repository_alert", false, `{}`},
		{"f-12-tombstone", "scope-1", "gen-1", "security_alert.repository_alert", true, `{"repository_id": "acme/app"}`},
		{"f-13-wrong-kind", "scope-1", "gen-1", "content", false, `{"repository_id": "acme/app", "content": "kind: Application"}`},
		{"f-14-old-gen", "scope-1", "gen-old", "security_alert.repository_alert", false, `{"repository_id": "acme/app"}`},
	} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload
) VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, 'git', $1, NOW(), NOW(), $5, $6::jsonb)`,
			row.id, row.scope, row.gen, row.kind, row.tombstone, row.payload); err != nil {
			t.Fatalf("seed fact %s: %v", row.id, err)
		}
	}

	// Producer write BEFORE backfill stamps ready: PostgresPackageWriter must
	// populate security_alert_reconciliation_keys atomically in the same tx.
	pkgWriter := correlation.PostgresPackageWriter{DB: db}
	if _, err := pkgWriter.WriteCorrelations(ctx, correlation.PackageWrite{
		IntentID:     "intent-pre-stamp",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		SourceSystem: "package_registry",
		ConsumptionDecisions: []correlation.PackageConsumptionDecision{
			{
				PackageID:    "pkg:npm/pre-stamp",
				RepositoryID: "acme/pre-stamp",
				RelativePath: "package.json",
				Outcome:      correlation.PackageConsumptionManifestDeclared,
			},
		},
	}); err != nil {
		t.Fatalf("WriteCorrelations(pre-stamp): %v", err)
	}
	var preStampKeys int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM security_alert_reconciliation_keys
WHERE key_value IN ('pkg:npm/pre-stamp', 'acme/pre-stamp')`).Scan(&preStampKeys); err != nil {
		t.Fatalf("count pre-stamp keys: %v", err)
	}
	if preStampKeys != 2 {
		t.Fatalf("pre-stamp PostgresPackageWriter keys = %d, want 2 (repository + package)", preStampKeys)
	}

	store := SQLDB{DB: db}

	// Pass 1: bounded to 1 write batch of 5 rows -> skips the 6 leading keyless
	// rows without burning batch budget, refreshes 1 batch of keyable rows, and
	// stops without marking ready. Also proves noise content rows are NOT touched.
	pass1, err := RunSecurityAlertReconciliationKeyBackfillPass(ctx, store, 1, 5, time.Minute)
	if err != nil {
		t.Fatalf("pass 1: %v", err)
	}
	if pass1.Completed || pass1.Ready || pass1.MarkedReady {
		t.Fatalf("pass 1 = %+v, want Completed=false Ready=false MarkedReady=false", pass1)
	}
	var relKeyCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM relationship_reference_candidate_keys`).Scan(&relKeyCount); err != nil {
		t.Fatalf("count relationship keys: %v", err)
	}
	if relKeyCount != 0 {
		t.Fatalf("relationship_reference_candidate_keys = %d, want 0 (dedicated backfill must not touch content/file sidecar)", relKeyCount)
	}

	// Plant two orphans: nonexistent fact_id + stale generation on a live fact_id.
	for _, stmt := range []string{
		`INSERT INTO security_alert_reconciliation_keys (fact_id, scope_id, generation_id, key_kind, key_value) VALUES ('orphan-deleted', 'scope-1', 'gen-1', 'repository', 'acme/gone')`,
		`INSERT INTO security_alert_reconciliation_keys (fact_id, scope_id, generation_id, key_kind, key_value) VALUES ('f-01-repo-str', 'scope-1', 'gen-stale', 'repository', 'acme/stale-gen')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("plant orphan: %v", err)
		}
	}

	// Pass 2: finishes remaining keyable facts, skips f-11-empty without looping,
	// detects & cleans both orphans, re-verifies 0, and stamps ready.
	pass2, err := RunSecurityAlertReconciliationKeyBackfillPass(ctx, store, 25, 5, time.Minute)
	if err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	if !pass2.Completed || !pass2.Ready || !pass2.MarkedReady || pass2.OrphansFound != 2 || pass2.OrphansDeleted != 2 || pass2.OrphansRemaining != 0 {
		t.Fatalf("pass 2 = %+v, want Completed=true Ready=true MarkedReady=true OrphansFound=2 OrphansDeleted=2 OrphansRemaining=0", pass2)
	}

	// Pass 3: already ready -> idles without rescan.
	pass3, err := RunSecurityAlertReconciliationKeyBackfillPass(ctx, store, 25, 5, time.Minute)
	if err != nil {
		t.Fatalf("pass 3: %v", err)
	}
	if !pass3.Ready || !pass3.AlreadyReady || pass3.MarkedReady {
		t.Fatalf("pass 3 = %+v, want Ready=true AlreadyReady=true MarkedReady=false", pass3)
	}

	// Producer write AFTER ready marker is stamped: insert a brand-new consumption
	// correlation and update the pre-stamp decision's repository/package keys.
	if _, err := pkgWriter.WriteCorrelations(ctx, correlation.PackageWrite{
		IntentID:     "intent-post-stamp",
		ScopeID:      "scope-2",
		GenerationID: "gen-2",
		SourceSystem: "package_registry",
		ConsumptionDecisions: []correlation.PackageConsumptionDecision{
			{
				PackageID:    "pkg:npm/post-stamp",
				RepositoryID: "acme/post-stamp",
				RelativePath: "package.json",
				Outcome:      correlation.PackageConsumptionManifestDeclared,
			},
		},
	}); err != nil {
		t.Fatalf("WriteCorrelations(post-stamp): %v", err)
	}
	// Re-write the same post-stamp consumption identity with updated metadata to
	// confirm idempotent delete+insert leaves zero duplicates and zero orphans.
	if _, err := pkgWriter.WriteCorrelations(ctx, correlation.PackageWrite{
		IntentID:     "intent-post-stamp-v2",
		ScopeID:      "scope-2",
		GenerationID: "gen-2",
		SourceSystem: "package_registry",
		ConsumptionDecisions: []correlation.PackageConsumptionDecision{
			{
				PackageID:    "pkg:npm/post-stamp",
				RepositoryID: "acme/post-stamp",
				RelativePath: "package.json",
				Reason:       "replayed decision",
				Outcome:      correlation.PackageConsumptionManifestDeclared,
			},
		},
	}); err != nil {
		t.Fatalf("WriteCorrelations(post-stamp replay): %v", err)
	}

	orphansAfter, err := SecurityAlertReconciliationKeyOrphanCensus(ctx, store)
	if err != nil {
		t.Fatalf("orphan census after post-stamp writes: %v", err)
	}
	if len(orphansAfter) != 0 {
		t.Fatalf("orphans after post-stamp writes = %+v, want none", orphansAfter)
	}

	// Bidirectional EXCEPT ALL = 0/0 across all 6 arms + live PostgresPackageWriter rows.
	legacyMinusKeyedSQL := "SELECT count(*) FROM ((" + listActiveSecurityAlertReconciliationFactsQuery + ") EXCEPT ALL (" + listActiveSecurityAlertReconciliationFactsKeyedQuery + ")) AS diff"
	keyedMinusLegacySQL := "SELECT count(*) FROM ((" + listActiveSecurityAlertReconciliationFactsKeyedQuery + ") EXCEPT ALL (" + listActiveSecurityAlertReconciliationFactsQuery + ")) AS diff"
	legacyCountSQL := "SELECT count(*) FROM (" + listActiveSecurityAlertReconciliationFactsQuery + ") AS matched"

	for _, tc := range []struct {
		name      string
		repos     []string
		pkgs      []string
		cves      []string
		ghsas     []string
		cursor    string
		limit     int
		wantCount int
	}{
		{
			name:      "all_six_arms_plus_pre_and_post_stamp_writer",
			repos:     []string{"acme/app", "12345", "acme/pre-stamp", "acme/post-stamp"},
			pkgs:      []string{"pkg:npm/left-pad", "true", "pkg:npm/pre-stamp", "pkg:npm/post-stamp"},
			cves:      []string{"CVE-2024-0001", "CVE-2024-0002", "CVE-2024-0003", "20240001", "20240002"},
			ghsas:     []string{"GHSA-1", "GHSA-2", "GHSA-3"},
			limit:     500,
			wantCount: 10,
		},
		{
			name:      "post_stamp_package_writer_only",
			repos:     []string{"acme/post-stamp"},
			pkgs:      []string{"pkg:npm/post-stamp"},
			limit:     500,
			wantCount: 1,
		},
		{
			name:      "pre_stamp_package_writer_only",
			repos:     []string{"acme/pre-stamp"},
			limit:     500,
			wantCount: 1,
		},
		{
			name:      "arms_3_and_5_cve_array_object_scalar",
			cves:      []string{"CVE-2024-0001", "CVE-2024-0002", "CVE-2024-0003", "20240001", "20240002"},
			limit:     500,
			wantCount: 5,
		},
		{
			name:      "arms_4_and_6_ghsa_array_object_advisory",
			ghsas:     []string{"GHSA-1", "GHSA-2", "GHSA-3"},
			limit:     500,
			wantCount: 3,
		},
		{
			name:      "cursor_paged_slice",
			repos:     []string{"acme/app", "12345", "acme/post-stamp"},
			pkgs:      []string{"pkg:npm/left-pad", "true", "pkg:npm/post-stamp"},
			cves:      []string{"CVE-2024-0001", "CVE-2024-0002", "CVE-2024-0003", "20240001"},
			ghsas:     []string{"GHSA-1", "GHSA-2", "GHSA-3"},
			cursor:    "f-03-pkg-cve",
			limit:     4,
			wantCount: 4,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []any{
				array.StringArray(tc.repos),
				array.StringArray(tc.pkgs),
				array.StringArray(tc.cves),
				array.StringArray(tc.ghsas),
				tc.cursor,
				tc.limit,
			}
			var legacyCount, legacyMinusKeyed, keyedMinusLegacy int
			if err := db.QueryRowContext(ctx, legacyCountSQL, args...).Scan(&legacyCount); err != nil {
				t.Fatalf("legacy count: %v", err)
			}
			if err := db.QueryRowContext(ctx, legacyMinusKeyedSQL, args...).Scan(&legacyMinusKeyed); err != nil {
				t.Fatalf("legacy EXCEPT ALL keyed: %v", err)
			}
			if err := db.QueryRowContext(ctx, keyedMinusLegacySQL, args...).Scan(&keyedMinusLegacy); err != nil {
				t.Fatalf("keyed EXCEPT ALL legacy: %v", err)
			}
			if legacyCount != tc.wantCount {
				t.Fatalf("matched count = %d, want %d", legacyCount, tc.wantCount)
			}
			if legacyMinusKeyed != 0 || keyedMinusLegacy != 0 {
				t.Fatalf("EXCEPT ALL divergence: legacy-keyed=%d keyed-legacy=%d (want 0/0)", legacyMinusKeyed, keyedMinusLegacy)
			}
		})
	}
}

func TestSecurityAlertKeyBackfillPlanUsesPartialIndexesLive(t *testing.T) {
	ctx, db := openSecurityAlertBackfillLiveDB(t)
	seedSecurityAlertBackfillScope(t, ctx, db, "scope-plan", "gen-plan")

	// Seed 5,000 noise content rows so a Seq Scan on fact_records is strictly
	// worse than the two partial indexes, plus 200 alerts and 50 consumptions.
	// Post-522 fact_records is LIST-partitioned, so the code noise lands on
	// the code leaf while the planner probes the supply_chain and
	// reducer_derived leaves. Co-locate 5,000 sbom noise rows with the alerts
	// and 2,000 workload-identity noise rows with the consumptions so the Seq
	// Scan on each probed leaf stays strictly worse than its partials.
	//
	// The plan below assumes a vacuum-fresh heap, so the seed commits with
	// synchronous_commit = on (#12087). The CI server runs
	// synchronous_commit = off. PostgreSQL skips a tuple's xmin-committed
	// hint bit while the inserting commit's WAL is unflushed and the page LSN
	// is older than that commit's LSN, and VACUUM marks a page all-visible
	// only when every tuple carries the hint (SetHintBits and
	// heap_prune_record_unchanged_lp_normal in PostgreSQL 18). An
	// asynchronous seed vacuumed straight away left relallvisible = 0 here.
	// Index Only Scans then lose their cost edge, and the
	// alert arm takes a Bitmap Heap Scan on the smallest partial index that
	// shares its predicate (the GIN fact_records_security_alert_ghsa_ids_idx).
	seedTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin plan fixture seed: %v", err)
	}
	defer func() { _ = seedTx.Rollback() }()
	if _, err := seedTx.ExecContext(ctx, `SET LOCAL synchronous_commit = on`); err != nil {
		t.Fatalf("pin synchronous plan fixture seed: %v", err)
	}
	for _, stmt := range []string{
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		 SELECT 'content-' || g, 'scope-plan', 'gen-plan', 'content', fact_domain_family('content'), 'content-' || g, 'git', 'content-' || g, NOW(), NOW(),
		        jsonb_build_object('content', repeat('x', 200))
		 FROM generate_series(1, 5000) AS g`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		 SELECT 'alert-' || lpad(g::text, 5, '0'), 'scope-plan', 'gen-plan', 'security_alert.repository_alert', fact_domain_family('security_alert.repository_alert'), 'alert-' || g, 'github', 'alert-' || g, NOW(), NOW(),
		        jsonb_build_object('repository_id', 'acme/repo-' || (g % 10), 'cve_id', 'CVE-2024-' || g)
		 FROM generate_series(1, 200) AS g`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		 SELECT 'cons-' || lpad(g::text, 5, '0'), 'scope-plan', 'gen-plan', 'reducer_package_consumption_correlation', fact_domain_family('reducer_package_consumption_correlation'), 'cons-' || g, 'package_registry', 'cons-' || g, NOW(), NOW(),
		        jsonb_build_object('repository_id', 'acme/repo-' || (g % 10), 'package_id', 'pkg:npm/p-' || g)
		 FROM generate_series(1, 50) AS g`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		 SELECT 'sbom-' || g, 'scope-plan', 'gen-plan', 'sbom.component', fact_domain_family('sbom.component'), 'sbom-' || g, 'sbom', 'sbom-' || g, NOW(), NOW(),
		        jsonb_build_object('component', repeat('y', 200))
		 FROM generate_series(1, 5000) AS g`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		 SELECT 'wid-' || g, 'scope-plan', 'gen-plan', 'reducer_workload_identity', fact_domain_family('reducer_workload_identity'), 'wid-' || g, 'reducer', 'wid-' || g, NOW(), NOW(),
		        jsonb_build_object('workload', repeat('z', 200))
		 FROM generate_series(1, 2000) AS g`,
	} {
		if _, err := seedTx.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed plan fixture: %v", err)
		}
	}
	if err := seedTx.Commit(); err != nil {
		t.Fatalf("commit plan fixture seed: %v", err)
	}
	for _, stmt := range []string{
		`VACUUM ANALYZE fact_records`,
		`VACUUM ANALYZE security_alert_reconciliation_keys`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("vacuum plan fixture: %v", err)
		}
	}
	// Fail on the premise, not on a downstream index name, when the heap is
	// not vacuum-fresh. Post-522 the storage lives on the leaves, so the
	// freshness premise sums the whole partition family (parent pages are
	// near zero and would fail the check alone).
	var relPages, relAllVisible int64
	if err := db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(c.relpages), p.relpages),
		        COALESCE(SUM(c.relallvisible), p.relallvisible)
		 FROM pg_class p
		 LEFT JOIN pg_inherits i ON i.inhparent = p.oid
		 LEFT JOIN pg_class c ON c.oid = i.inhrelid
		 WHERE p.oid = 'fact_records'::regclass
		 GROUP BY p.relpages, p.relallvisible`,
	).Scan(&relPages, &relAllVisible); err != nil {
		t.Fatalf("read fact_records visibility: %v", err)
	}
	if relPages == 0 || relAllVisible != relPages {
		t.Fatalf("plan fixture heap is not vacuum-fresh: fact_records family relpages=%d relallvisible=%d, want equal and nonzero", relPages, relAllVisible)
	}

	var selectPlanJSON string
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+selectMissingSecurityAlertFactIDsSQL, "", 500).Scan(&selectPlanJSON); err != nil {
		t.Fatalf("EXPLAIN selectMissingSecurityAlertFactIDsSQL: %v", err)
	}
	nodes := flattenExplainPlanNodes(t, selectPlanJSON)
	var sawAlertIdx, sawConsumptionIdx bool
	for _, node := range nodes {
		if node.NodeType == "Seq Scan" {
			if !strings.HasPrefix(node.RelationName, "fact_records") ||
				node.RelationName == "fact_records" ||
				node.RelationName == "fact_records_supply_chain" ||
				node.RelationName == "fact_records_reducer_derived" ||
				node.ActualRows > 0 || node.RowsRemovedFilter > 0 || node.SharedHitBlocks+node.SharedReadBlocks > 0 {
				t.Fatalf("selectMissingSecurityAlertFactIDsSQL chose Seq Scan on %s (rows=%.2f removed=%.0f hit=%.0f read=%.0f):\n%s",
					node.RelationName, node.ActualRows, node.RowsRemovedFilter, node.SharedHitBlocks, node.SharedReadBlocks, selectPlanJSON)
			}
		}
		if node.IndexName == "fact_records_security_alert_cve_id_idx" ||
			node.IndexName == "fact_records_security_alert_repository_lookup_idx" ||
			node.IndexName == "fact_records_supply_chain_impact_package_id_idx" {
			sawAlertIdx = true
		}
		// fact_records_supply_chain_impact_repo_scope_probe_idx (#12020,
		// migration 405) is partial on the consumption and ci_cd kinds with
		// is_tombstone = FALSE, the narrowest index matching this arm, so the
		// planner prefers it once it exists.
		if node.IndexName == "fact_records_supply_chain_impact_payload_scope_id_idx" ||
			node.IndexName == "fact_records_supply_chain_impact_repo_scope_probe_idx" ||
			node.IndexName == "fact_records_package_correlations_v2_package_lookup_idx" ||
			node.IndexName == "fact_records_package_correlations_v2_repository_lookup_idx" {
			sawConsumptionIdx = true
		}
	}
	if !sawAlertIdx || !sawConsumptionIdx {
		t.Fatalf("selectMissingSecurityAlertFactIDsSQL did not use both partial indexes (alert=%v consumption=%v):\n%s",
			sawAlertIdx, sawConsumptionIdx, selectPlanJSON)
	}

	var loadPlanJSON string
	sampleIDs := make([]string, 20)
	for i := range sampleIDs {
		sampleIDs[i] = fmt.Sprintf("alert-%05d", i+1)
	}
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+loadSecurityAlertFactsByIDsSQL, array.StringArray(sampleIDs)).Scan(&loadPlanJSON); err != nil {
		t.Fatalf("EXPLAIN loadSecurityAlertFactsByIDsSQL: %v", err)
	}
	loadNodes := flattenExplainPlanNodes(t, loadPlanJSON)
	// PostgreSQL 18 B-tree skip scan can satisfy fact_id = ANY($1) via
	// migration 511's composite unique index (domain_family, fact_id) once
	// domain_family is populated (#11944 Stage 2B), so accept either unique
	// fact_id index while still rejecting Seq Scan. Post-522 the parent
	// fact_records_pkey is partitioned, so probes render leaf pkeys.
	sawPkey := false
	for _, node := range loadNodes {
		if node.NodeType == "Seq Scan" {
			if !strings.HasPrefix(node.RelationName, "fact_records") ||
				node.RelationName == "fact_records" ||
				node.RelationName == "fact_records_supply_chain" ||
				node.RelationName == "fact_records_reducer_derived" ||
				node.ActualRows > 0 || node.RowsRemovedFilter > 0 || node.SharedHitBlocks+node.SharedReadBlocks > 0 {
				t.Fatalf("loadSecurityAlertFactsByIDsSQL chose Seq Scan on %s (rows=%.2f removed=%.0f hit=%.0f read=%.0f):\n%s",
					node.RelationName, node.ActualRows, node.RowsRemovedFilter, node.SharedHitBlocks, node.SharedReadBlocks, loadPlanJSON)
			}
		}
		if node.IndexName == "fact_records_pkey" ||
			node.IndexName == "fact_records_domain_family_fact_id_uniq" ||
			(strings.HasPrefix(node.IndexName, "fact_records_") && strings.HasSuffix(node.IndexName, "_pkey")) {
			sawPkey = true
		}
	}
	if !sawPkey {
		t.Fatalf("loadSecurityAlertFactsByIDsSQL did not use a fact_records pkey:\n%s", loadPlanJSON)
	}
}

type explainPlanNode struct {
	NodeType          string            `json:"Node Type"`
	RelationName      string            `json:"Relation Name"`
	IndexName         string            `json:"Index Name"`
	ActualRows        float64           `json:"Actual Rows"`
	RowsRemovedFilter float64           `json:"Rows Removed by Filter"`
	SharedHitBlocks   float64           `json:"Shared Hit Blocks"`
	SharedReadBlocks  float64           `json:"Shared Read Blocks"`
	Plans             []explainPlanNode `json:"Plans"`
}

func flattenExplainPlanNodes(t *testing.T, raw string) []explainPlanNode {
	t.Helper()
	var top []struct {
		Plan explainPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &top); err != nil {
		t.Fatalf("decode EXPLAIN JSON: %v\n%s", err, raw)
	}
	var out []explainPlanNode
	var walk func(n explainPlanNode)
	walk = func(n explainPlanNode) {
		out = append(out, n)
		for _, child := range n.Plans {
			walk(child)
		}
	}
	for _, item := range top {
		walk(item.Plan)
	}
	return out
}
