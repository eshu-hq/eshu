// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// TestLookupKeyBackfillRebuildsVersionedRowsAndKeys is the live proof for
// the #10875 rebuild: legacy facts with no sidecar rows get version-1
// relationship rows plus security-alert keys from the same derivation the
// save path uses, a rerun is a no-op, and the ready marker flips the keyed
// security reader on only when set.
func TestLookupKeyBackfillRebuildsVersionedRowsAndKeys(t *testing.T) {
	dsn := os.Getenv("ESHU_SECURITY_ALERT_KEYED_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_SECURITY_ALERT_KEYED_PROOF_DSN to run the lookup-key backfill proof")
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	schema := fmt.Sprintf("lookup_key_backfill_proof_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schema+", public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	for _, statement := range []string{
		`CREATE TABLE fact_records (
    fact_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    fact_kind TEXT NOT NULL, stable_fact_key TEXT NOT NULL DEFAULT '',
    schema_version TEXT NOT NULL DEFAULT '0', collector_kind TEXT NOT NULL DEFAULT 'u',
    fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'u',
    source_system TEXT NOT NULL DEFAULT 'git', source_fact_key TEXT NOT NULL DEFAULT '',
    source_uri TEXT NULL, source_record_id TEXT NULL, observed_at TIMESTAMPTZ NOT NULL,
    is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb
)`,
		`CREATE TABLE relationship_reference_candidate_keys (
    fact_id TEXT NOT NULL, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    source_repo_id TEXT NOT NULL, reference_key TEXT NOT NULL,
    keys_version SMALLINT NOT NULL DEFAULT 0, fact_kind TEXT NOT NULL DEFAULT '',
    artifact_type_norm TEXT NOT NULL DEFAULT '', path_norm TEXT NOT NULL DEFAULT '',
    content_argocd_kind BOOLEAN NOT NULL DEFAULT FALSE,
    content_salt_gitfs BOOLEAN NOT NULL DEFAULT FALSE,
    flux_git_nonempty BOOLEAN NOT NULL DEFAULT FALSE,
    um_kind_application BOOLEAN NOT NULL DEFAULT FALSE,
    um_artifact_argocd BOOLEAN NOT NULL DEFAULT FALSE,
    um_argocd_applications BOOLEAN NOT NULL DEFAULT FALSE,
    um_argocd_applicationsets BOOLEAN NOT NULL DEFAULT FALSE,
    um_flux_git_repositories BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (fact_id)
)`,
		`CREATE TABLE security_alert_reconciliation_keys (
    fact_id TEXT NOT NULL, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    key_kind TEXT NOT NULL, key_value TEXT NOT NULL,
    PRIMARY KEY (fact_id, key_kind, key_value)
)`,
		`CREATE TABLE security_alert_reconciliation_key_backfill_markers (marker_name TEXT PRIMARY KEY, completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW())`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, observed_at, payload) VALUES
('fact-terraform', 'scope-1', 'gen-1', 'content', NOW(), '{"repo_id": "acme/app", "artifact_type": "terraform", "relative_path": "main.tf", "content": "module x { source = acme/lib }"}'),
('fact-argocd', 'scope-1', 'gen-1', 'content', NOW(), '{"repo_id": "acme/app", "artifact_type": "argocd", "content_path": "app.yaml", "content": "kind: Application"}'),
('fact-alert', 'scope-1', 'gen-1', 'security_alert.repository_alert', NOW(), '{"repository_id": "acme/app"}'),
('fact-alert-empty', 'scope-1', 'gen-1', 'security_alert.repository_alert', NOW(), '{}')`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("proof ddl/seed: %v", err)
		}
	}
	store := SQLDB{DB: db}

	ready, err := SecurityAlertReconciliationKeysReady(ctx, store)
	if err != nil {
		t.Fatalf("readiness before backfill: %v", err)
	}
	if ready {
		t.Fatal("ready = true before the marker exists")
	}

	completed, err := LookupKeyBackfill{}.Run(ctx, store, 25, 500)
	if err != nil {
		t.Fatalf("backfill run: %v", err)
	}
	if !completed {
		t.Fatal("completed = false after a full single-scope run")
	}
	var versions []int
	rows, err := db.QueryContext(ctx, `SELECT keys_version FROM relationship_reference_candidate_keys ORDER BY fact_id`)
	if err != nil {
		t.Fatalf("read versions: %v", err)
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan version: %v", err)
		}
		versions = append(versions, v)
	}
	_ = rows.Close()
	if len(versions) != 2 || versions[0] != 1 || versions[1] != 1 {
		t.Fatalf("keys_version = %v, want two version-1 rows (content facts only)", versions)
	}
	var keyCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM security_alert_reconciliation_keys`).Scan(&keyCount); err != nil {
		t.Fatalf("count keys: %v", err)
	}
	if keyCount != 1 {
		t.Fatalf("security keys = %d, want 1", keyCount)
	}
	missing, err := countLookupKeyMissingFacts(ctx, store, "scope-1")
	if err != nil {
		t.Fatalf("count missing after run: %v", err)
	}
	if missing != 0 {
		t.Fatalf("missing = %d, want 0 (the keyless security fact is excluded by the keyable predicate)", missing)
	}
	scopes, err := lookupKeyBackfillScopes(ctx, store, 25)
	if err != nil {
		t.Fatalf("list scopes after run: %v", err)
	}
	if len(scopes) != 0 {
		t.Fatalf("scopes after run = %v, want none (converged: keyless facts do not hold a scope listed)", scopes)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM security_alert_reconciliation_keys WHERE fact_id = 'fact-alert'`); err != nil {
		t.Fatalf("drop alert keys: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE relationship_reference_candidate_keys SET keys_version = 0 WHERE fact_id = 'fact-terraform'`); err != nil {
		t.Fatalf("downgrade version: %v", err)
	}
	missing, err = countLookupKeyMissingFacts(ctx, store, "scope-1")
	if err != nil {
		t.Fatalf("count missing after drops: %v", err)
	}
	if missing != 2 {
		t.Fatalf("missing = %d, want 2 (keyless fact-alert and version-0 terraform; the keyless alert stays excluded)", missing)
	}
	healed, err := LookupKeyBackfill{}.Run(ctx, store, 25, 500)
	if err != nil {
		t.Fatalf("heal run: %v", err)
	}
	if !healed {
		t.Fatal("heal run completed = false, want true")
	}
	missing, err = countLookupKeyMissingFacts(ctx, store, "scope-1")
	if err != nil {
		t.Fatalf("count missing after heal: %v", err)
	}
	if missing != 0 {
		t.Fatalf("missing = %d after heal, want 0", missing)
	}
	var artifact, path string
	var argocd bool
	if err := db.QueryRowContext(ctx, `SELECT artifact_type_norm, path_norm, content_argocd_kind FROM relationship_reference_candidate_keys WHERE fact_id = 'fact-argocd'`).Scan(&artifact, &path, &argocd); err != nil {
		t.Fatalf("read rebuilt columns: %v", err)
	}
	if artifact != "argocd" || path != "app.yaml" || !argocd {
		t.Fatalf("rebuilt columns = (%q, %q, %v), want (argocd, app.yaml, true)", artifact, path, argocd)
	}

	var relBefore, keysBefore int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM relationship_reference_candidate_keys`).Scan(&relBefore); err != nil {
		t.Fatalf("count rel before rerun: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM security_alert_reconciliation_keys`).Scan(&keysBefore); err != nil {
		t.Fatalf("count keys before rerun: %v", err)
	}
	completed, err = LookupKeyBackfill{}.Run(ctx, store, 25, 500)
	if err != nil {
		t.Fatalf("backfill rerun: %v", err)
	}
	if !completed {
		t.Fatal("rerun completed = false, want true (nothing missing)")
	}
	var relAfter, keysAfter int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM relationship_reference_candidate_keys`).Scan(&relAfter); err != nil {
		t.Fatalf("count rel after rerun: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM security_alert_reconciliation_keys`).Scan(&keysAfter); err != nil {
		t.Fatalf("count keys after rerun: %v", err)
	}
	if relBefore != relAfter || keysBefore != keysAfter {
		t.Fatalf("rerun changed row counts rel %d->%d keys %d->%d, want identical", relBefore, relAfter, keysBefore, keysAfter)
	}

	if err := MarkSecurityAlertReconciliationKeysReady(ctx, store); err != nil {
		t.Fatalf("mark ready: %v", err)
	}
	ready, err = SecurityAlertReconciliationKeysReady(ctx, store)
	if err != nil {
		t.Fatalf("readiness after marker: %v", err)
	}
	if !ready {
		t.Fatal("ready = false after the marker exists")
	}
}

// TestSecurityAlertReconciliationKeyBackfillOrphanGateAndExceptAllEquivalenceLive
// is the live PostgreSQL 18 proof for #12012:
//  1. A bounded RunSecurityAlertReconciliationKeyBackfillPass with remaining
//     scopes does NOT stamp the ready marker.
//  2. Once the rebuild completes, planted orphans (including a cross-generation
//     orphan sharing a live fact_id) are detected, cleaned without removing live
//     keys, re-verified at 0, and only then is security_alert_reconciliation_keys_v1
//     stamped.
//  3. A subsequent pass sees AlreadyReady=true and idles.
//  4. Bidirectional EXCEPT ALL between the shipped legacy 6-arm query constant
//     (listActiveSecurityAlertReconciliationFactsQuery) and the shipped keyed
//     query constant (listActiveSecurityAlertReconciliationFactsKeyedQuery)
//     returns 0/0 across all 6 arms, isolated arms, and cursor pages with >0
//     matched rows.
func TestSecurityAlertReconciliationKeyBackfillOrphanGateAndExceptAllEquivalenceLive(t *testing.T) {
	dsn := os.Getenv("ESHU_SECURITY_ALERT_KEYED_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_SECURITY_ALERT_KEYED_PROOF_DSN to run the security-alert backfill + EXCEPT ALL live proof")
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	schema := fmt.Sprintf("alert_key_backfill_12012_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schema+", public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}

	for _, stmt := range []string{
		`CREATE TABLE ingestion_scopes (scope_id TEXT PRIMARY KEY, active_generation_id TEXT)`,
		`CREATE TABLE scope_generations (scope_id TEXT NOT NULL, generation_id TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active', PRIMARY KEY (scope_id, generation_id))`,
		`CREATE TABLE fact_records (
    fact_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    fact_kind TEXT NOT NULL, stable_fact_key TEXT NOT NULL DEFAULT '',
    schema_version TEXT NOT NULL DEFAULT '0', collector_kind TEXT NOT NULL DEFAULT 'u',
    fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'u',
    source_system TEXT NOT NULL DEFAULT 'git', source_fact_key TEXT NOT NULL DEFAULT '',
    source_uri TEXT NULL, source_record_id TEXT NULL, observed_at TIMESTAMPTZ NOT NULL,
    is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb
)`,
		`CREATE TABLE relationship_reference_candidate_keys (
    fact_id TEXT NOT NULL, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    source_repo_id TEXT NOT NULL, reference_key TEXT NOT NULL,
    keys_version SMALLINT NOT NULL DEFAULT 0, fact_kind TEXT NOT NULL DEFAULT '',
    artifact_type_norm TEXT NOT NULL DEFAULT '', path_norm TEXT NOT NULL DEFAULT '',
    content_argocd_kind BOOLEAN NOT NULL DEFAULT FALSE,
    content_salt_gitfs BOOLEAN NOT NULL DEFAULT FALSE,
    flux_git_nonempty BOOLEAN NOT NULL DEFAULT FALSE,
    um_kind_application BOOLEAN NOT NULL DEFAULT FALSE,
    um_artifact_argocd BOOLEAN NOT NULL DEFAULT FALSE,
    um_argocd_applications BOOLEAN NOT NULL DEFAULT FALSE,
    um_argocd_applicationsets BOOLEAN NOT NULL DEFAULT FALSE,
    um_flux_git_repositories BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (fact_id)
)`,
		`CREATE TABLE security_alert_reconciliation_keys (
    fact_id TEXT NOT NULL, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
    key_kind TEXT NOT NULL, key_value TEXT NOT NULL,
    PRIMARY KEY (fact_id, key_kind, key_value)
)`,
		`CREATE INDEX security_alert_reconciliation_keys_partition_idx ON security_alert_reconciliation_keys (scope_id, generation_id, fact_id)`,
		`CREATE INDEX security_alert_reconciliation_keys_lookup_idx ON security_alert_reconciliation_keys (key_kind, key_value, scope_id, generation_id, fact_id)`,
		`CREATE TABLE security_alert_reconciliation_key_backfill_markers (marker_name TEXT PRIMARY KEY, completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW())`,
		`INSERT INTO ingestion_scopes (scope_id, active_generation_id) VALUES ('scope-1', 'gen-1'), ('scope-2', 'gen-2')`,
		`INSERT INTO scope_generations (scope_id, generation_id, status) VALUES
('scope-1', 'gen-1', 'active'),
('scope-1', 'gen-old', 'superseded'),
('scope-2', 'gen-2', 'active')`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, observed_at, is_tombstone, payload) VALUES
('f-01-repo-str',   'scope-1', 'gen-1',   'security_alert.repository_alert',         NOW(), FALSE, '{"repository_id": "acme/app"}'),
('f-02-repo-num',   'scope-1', 'gen-1',   'security_alert.repository_alert',         NOW(), FALSE, '{"repository_id": 12345}'),
('f-03-pkg-cve',    'scope-1', 'gen-1',   'reducer_package_consumption_correlation', NOW(), FALSE, '{"package_id": "pkg:npm/left-pad", "cve_id": "CVE-2024-0001"}'),
('f-04-pkg-bool',   'scope-1', 'gen-1',   'reducer_package_consumption_correlation', NOW(), FALSE, '{"package_id": true}'),
('f-05-cve-arr',    'scope-1', 'gen-1',   'security_alert.repository_alert',         NOW(), FALSE, '{"cve_ids": ["CVE-2024-0002", "CVE-2024-0009"], "ghsa_ids": ["GHSA-1"], "advisory_id": "GHSA-2"}'),
('f-06-cve-obj',    'scope-2', 'gen-2',   'security_alert.repository_alert',         NOW(), FALSE, '{"cve_ids": {"CVE-2024-0003": {}}, "ghsa_ids": {"GHSA-3": {}}}'),
('f-07-cve-num',    'scope-2', 'gen-2',   'reducer_package_consumption_correlation', NOW(), FALSE, '{"cve_id": 20240001}'),
('f-08-multi-arm',  'scope-2', 'gen-2',   'security_alert.repository_alert',         NOW(), FALSE, '{"repository_id": "acme/app", "package_id": "pkg:npm/left-pad", "cve_id": "CVE-2024-0001", "cve_ids": ["CVE-2024-0002"], "ghsa_ids": ["GHSA-1"], "advisory_id": "GHSA-2"}'),
('f-09-num-arr',    'scope-2', 'gen-2',   'security_alert.repository_alert',         NOW(), FALSE, '{"cve_ids": [20240002]}'),
('f-10-noise',      'scope-2', 'gen-2',   'security_alert.repository_alert',         NOW(), FALSE, '{"repository_id": "other/repo"}'),
('f-11-empty',      'scope-2', 'gen-2',   'security_alert.repository_alert',         NOW(), FALSE, '{}'),
('f-12-tombstone',  'scope-1', 'gen-1',   'security_alert.repository_alert',         NOW(), TRUE,  '{"repository_id": "acme/app"}'),
('f-13-wrong-kind', 'scope-1', 'gen-1',   'content',                                 NOW(), FALSE, '{"repository_id": "acme/app"}'),
('f-14-old-gen',    'scope-1', 'gen-old', 'security_alert.repository_alert',         NOW(), FALSE, '{"repository_id": "acme/app"}')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("ddl/seed: %v\n%s", err, stmt)
		}
	}

	store := SQLDB{DB: db}

	// Pass 1: bounded to 1 scope -> scope-1 rebuilt, scope-2 remains -> must NOT mark ready.
	pass1, err := RunSecurityAlertReconciliationKeyBackfillPass(ctx, store, 1, 5)
	if err != nil {
		t.Fatalf("pass 1: %v", err)
	}
	if pass1.Completed || pass1.Ready || pass1.MarkedReady {
		t.Fatalf("pass 1 = %+v, want Completed=false Ready=false MarkedReady=false", pass1)
	}
	if ready, err := SecurityAlertReconciliationKeysReady(ctx, store); err != nil || ready {
		t.Fatalf("ready after partial pass = (%v, %v), want (false, nil)", ready, err)
	}

	// Plant two orphans: one with a nonexistent fact_id and one with a live fact_id under a stale generation.
	for _, stmt := range []string{
		`INSERT INTO security_alert_reconciliation_keys (fact_id, scope_id, generation_id, key_kind, key_value) VALUES ('orphan-deleted', 'scope-1', 'gen-1', 'repository', 'acme/gone')`,
		`INSERT INTO security_alert_reconciliation_keys (fact_id, scope_id, generation_id, key_kind, key_value) VALUES ('f-01-repo-str', 'scope-1', 'gen-stale', 'repository', 'acme/stale-gen')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("plant orphan: %v", err)
		}
	}

	// Pass 2: finishes scope-2, detects both orphans, cleans them without touching live keys, re-verifies 0, marks ready.
	pass2, err := RunSecurityAlertReconciliationKeyBackfillPass(ctx, store, 25, 5)
	if err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	if !pass2.Completed || !pass2.Ready || !pass2.MarkedReady || pass2.OrphansFound != 2 || pass2.OrphansDeleted != 2 || pass2.OrphansRemaining != 0 {
		t.Fatalf("pass 2 = %+v, want Completed=true Ready=true MarkedReady=true OrphansFound=2 OrphansDeleted=2 OrphansRemaining=0", pass2)
	}

	// Pass 3: already ready -> idles without rescan.
	pass3, err := RunSecurityAlertReconciliationKeyBackfillPass(ctx, store, 25, 5)
	if err != nil {
		t.Fatalf("pass 3: %v", err)
	}
	if !pass3.Ready || !pass3.AlreadyReady || pass3.MarkedReady {
		t.Fatalf("pass 3 = %+v, want Ready=true AlreadyReady=true MarkedReady=false", pass3)
	}

	// Verify 0 orphans remain directly via census.
	orphansAfter, err := SecurityAlertReconciliationKeyOrphanCensus(ctx, store)
	if err != nil {
		t.Fatalf("orphan census after ready: %v", err)
	}
	if len(orphansAfter) != 0 {
		t.Fatalf("orphans after ready = %+v, want none", orphansAfter)
	}

	// Bidirectional EXCEPT ALL = 0/0 derived directly from the shipped query constants.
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
			name:      "all_six_arms_combined",
			repos:     []string{"acme/app", "12345"},
			pkgs:      []string{"pkg:npm/left-pad", "true"},
			cves:      []string{"CVE-2024-0001", "CVE-2024-0002", "CVE-2024-0003", "20240001", "20240002"},
			ghsas:     []string{"GHSA-1", "GHSA-2", "GHSA-3"},
			limit:     500,
			wantCount: 8,
		},
		{
			name:      "arm_1_repository_only",
			repos:     []string{"acme/app", "12345"},
			limit:     500,
			wantCount: 3,
		},
		{
			name:      "arm_2_package_only",
			pkgs:      []string{"pkg:npm/left-pad", "true"},
			limit:     500,
			wantCount: 3,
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
			repos:     []string{"acme/app", "12345"},
			pkgs:      []string{"pkg:npm/left-pad", "true"},
			cves:      []string{"CVE-2024-0001", "CVE-2024-0002", "CVE-2024-0003", "20240001"},
			ghsas:     []string{"GHSA-1", "GHSA-2", "GHSA-3"},
			cursor:    "f-03-pkg-cve",
			limit:     3,
			wantCount: 3,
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
			t.Logf("case=%s matched=%d legacy_except_all_keyed=%d keyed_except_all_legacy=%d",
				tc.name, legacyCount, legacyMinusKeyed, keyedMinusLegacy)
		})
	}
}
