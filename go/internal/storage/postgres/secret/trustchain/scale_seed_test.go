// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package trustchain

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// Fixture floors for the scaled #12614 proof. Every value sits at or
// above density measured on a QA replica (operator-local record).
const (
	secretsIAMScaleSeedScope            = "k8s-seed-scope"
	secretsIAMScaleActiveGen            = "k8s-seed-gen-0"
	secretsIAMScaleVaultScope           = "vault-scope"
	secretsIAMScaleVaultGen             = "vault-gen"
	secretsIAMScaleGenerations          = 6
	secretsIAMScaleRowsPerGen           = 2400
	secretsIAMScaleOtherK8sScopes       = 4
	secretsIAMScaleOtherK8sRowsPerScope = 1200
	secretsIAMScaleDecoyScopes          = 9500
	secretsIAMScaleCIDecoyRows          = 1000000
	secretsIAMScaleFullDecoyRows        = 10000000
	secretsIAMScaleSAKeys               = 256
	secretsIAMScaleRoleARNs             = 40
	secretsIAMScaleSubjects             = 72
	secretsIAMScaleVaultRoles           = 4
)

const (
	secretsIAMScaleInsertScopeSQL = `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
)
`
	secretsIAMScaleInsertGenSQL = `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
)
`
	secretsIAMScaleInsertFactSQL = `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
    schema_version, collector_kind, source_confidence, source_system,
    source_fact_key, observed_at, ingested_at, is_tombstone, payload
)
`
	secretsIAMScaleK8sKindCaseSQL = `
        CASE
            WHEN i % 100 < 77 THEN 'k8s_workload_identity_use'
            WHEN i % 100 < 87 THEN 'k8s_service_account'
            WHEN i % 100 < 97 THEN 'k8s_service_account_token_posture'
            ELSE 'eks_irsa_annotation'
        END AS kind`
	secretsIAMScaleK8sPayloadBodySQL = `
CROSS JOIN LATERAL (
    SELECT CASE kind
        WHEN 'k8s_workload_identity_use' THEN jsonb_build_object(
            'service_account_join_key', sa_key,
            'workload_object_id', workload_id,
            'workload_kind', 'deployments',
            'pad', pad)
        WHEN 'k8s_service_account' THEN jsonb_build_object(
            'service_account_join_key', sa_key, 'pad', pad)
        WHEN 'k8s_service_account_token_posture' THEN jsonb_build_object(
            'cluster_id', cluster_id, 'provider', 'kubernetes',
            'collector_instance_id', collector_id,
            'redaction_policy_version', 'test-v1',
            'service_account_join_key', sa_key, 'pad', pad)
        ELSE jsonb_build_object(
            'service_account_join_key', sa_key,
            'role_arn', role_arn,
            'web_identity_subject_fingerprint', sub_fp,
            'pad', pad)
    END AS payload
) AS body`
)

// secretsIAMScaleStats records the fixture cardinalities the shape
// assertions pin against, all re-measured from the seeded tables.
type secretsIAMScaleStats struct {
	TrustRows            int64
	OtherActiveTrustRows int64
	IndexRows            int64
	SparseWantIDs        int
	PagedWantIDs         int
	VaultPolicyRows      int
	VaultKVRows          int
}

// seedSecretsIAMScaleFixture applies the store's full bootstrap
// (ApplyBootstrap: every migration, so fact_records carries the 495
// partial index, the 099 keyset index and every other production index
// the planner could choose instead) and then seeds every row
// server-side.
func seedSecretsIAMScaleFixture(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	decoyRows int,
) secretsIAMScaleStats {
	t.Helper()

	exec := func(label string, query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
	}
	bootstrapStarted := time.Now()
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply store bootstrap: %v", err)
	}
	t.Logf("scale bootstrap: elapsed=%s", time.Since(bootstrapStarted))

	// Scopes and generations: the seed scope with one active and five
	// superseded generations, four other active kubernetes_live scopes
	// carrying non-matching trust rows, the vault scope, and 9,500
	// decoy scopes each with an active generation.
	exec("seed decoy scopes", secretsIAMScaleInsertScopeSQL+`
SELECT 'decoy-scope-' || i, 'repository', 'git', 'decoy-' || i, 'git',
       'decoy-scope-' || i,
       TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00',
       'active', 'decoy-gen-' || i
FROM generate_series(1, $1) AS i`, secretsIAMScaleDecoyScopes)
	exec("seed decoy generations", secretsIAMScaleInsertGenSQL+`
SELECT 'decoy-gen-' || i, 'decoy-scope-' || i, 'snapshot',
       TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00',
       'active'
FROM generate_series(1, $1) AS i`, secretsIAMScaleDecoyScopes)
	exec("seed other kubernetes_live scopes", secretsIAMScaleInsertScopeSQL+`
SELECT 'k8s-other-scope-' || s, 'kubernetes_live', 'kubernetes_live',
       'k8s-other-' || s, 'kubernetes_live', 'k8s-other-scope-' || s,
       TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00',
       'active', 'k8s-other-gen-' || s
FROM generate_series(1, $1) AS s`, secretsIAMScaleOtherK8sScopes)
	exec("seed other kubernetes_live generations", secretsIAMScaleInsertGenSQL+`
SELECT 'k8s-other-gen-' || s, 'k8s-other-scope-' || s, 'snapshot',
       TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00',
       'active'
FROM generate_series(1, $1) AS s`, secretsIAMScaleOtherK8sScopes)
	exec("seed seed and vault scopes", secretsIAMScaleInsertScopeSQL+`
VALUES
    ('`+secretsIAMScaleSeedScope+`', 'kubernetes_live', 'kubernetes_live',
     'k8s-seed', 'kubernetes_live', '`+secretsIAMScaleSeedScope+`',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00',
     'active', '`+secretsIAMScaleActiveGen+`'),
    ('`+secretsIAMScaleVaultScope+`', 'vault', 'vault', 'vault-seed',
     'secrets_iam_posture', '`+secretsIAMScaleVaultScope+`',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00',
     'active', '`+secretsIAMScaleVaultGen+`')`)
	exec("seed seed generations", secretsIAMScaleInsertGenSQL+`
SELECT 'k8s-seed-gen-' || g, '`+secretsIAMScaleSeedScope+`', 'snapshot',
       TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00',
       CASE WHEN g = 0 THEN 'active' ELSE 'superseded' END
FROM generate_series(0, $1) AS g`, secretsIAMScaleGenerations-1)
	exec("seed vault generation", secretsIAMScaleInsertGenSQL+`
VALUES (
    '`+secretsIAMScaleVaultGen+`', '`+secretsIAMScaleVaultScope+`', 'snapshot',
    TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00',
    'active')`)

	// Seed-scope trust-chain rows: 2,400 per seed generation, kind mix
	// by i%100 (0-76 workload identity use 77%, 77-86 service account
	// 10%, 87-96 token posture 10%, 97-99 IRSA annotation 3%). Every
	// generation carries the same anchors. Payloads are decode-valid
	// for the loader's anchor extractor and padded with a repeated
	// md5 hex string so pg_column_size stays at production size.
	exec("seed trust-chain rows", secretsIAMScaleInsertFactSQL+`
SELECT 'tc-g' || g || '-' || lpad(i::text, 6, '0'),
       '`+secretsIAMScaleSeedScope+`', 'k8s-seed-gen-' || g,
       kind, fact_domain_family(kind), kind || ':tc-g' || g || '-' || i,
       '1.0.0', 'secrets_iam_posture', 'reported', 'secrets_iam_posture',
       'tc-g' || g || '-' || i,
       TIMESTAMPTZ '2026-06-02 12:00:00+00' + i * INTERVAL '1 second',
       TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE, payload
FROM generate_series(0, $1) AS g
CROSS JOIN generate_series(1, $2) AS i
CROSS JOIN LATERAL (
    SELECT `+secretsIAMScaleK8sKindCaseSQL+`,
        'sha256:sa-' || ((i - 1) % 256) AS sa_key,
        'arn:aws:iam::123456789012:role/scale-' || ((((i - 1) / 100) * 3 + (i % 100) - 97) % 40) AS role_arn,
        'sha256:sub-' || ((((i - 1) / 100) * 3 + (i % 100) - 97) % 72) AS sub_fp,
        'workload-' || i AS workload_id,
        'cluster-scale' AS cluster_id,
        'collector-scale' AS collector_id,
        repeat(md5(i::text || ':' || g::text), 25 + (i % 4)) AS pad
) AS shape`+secretsIAMScaleK8sPayloadBodySQL, secretsIAMScaleGenerations-1, secretsIAMScaleRowsPerGen)

	// Other active kubernetes_live scopes: 4,800 active-generation
	// trust rows whose anchors match none of the seven query arrays
	// (their payloads carry only service-account, role, and subject
	// fields, all non-matching; the policy, KV, and GCP fields are
	// absent), so with every array non-empty S1 and S2 evaluate all
	// 14 anchor OR arms across thousands of active index rows
	// instead of short-circuiting on arm 1.
	exec("seed other active kubernetes_live trust-chain rows", secretsIAMScaleInsertFactSQL+`
SELECT 'other-k8s-s' || s || '-' || lpad(i::text, 6, '0'),
       'k8s-other-scope-' || s, 'k8s-other-gen-' || s,
       kind, fact_domain_family(kind), kind || ':other-k8s-s' || s || '-' || i,
       '1.0.0', 'secrets_iam_posture', 'reported', 'secrets_iam_posture',
       'other-k8s-s' || s || '-' || i,
       TIMESTAMPTZ '2026-06-02 12:00:00+00' + (((s - 1) * 600 + i) % 2400) * INTERVAL '1 second',
       TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE, payload
FROM generate_series(1, $1) AS s
CROSS JOIN generate_series(1, $2) AS i
CROSS JOIN LATERAL (
    SELECT `+secretsIAMScaleK8sKindCaseSQL+`,
        'sha256:other-sa-' || s || '-' || ((i - 1) % 256) AS sa_key,
        'arn:aws:iam::999999999999:role/other-' || s || '-' || ((((i - 1) / 100) * 3 + (i % 100) - 97) % 40) AS role_arn,
        'sha256:other-sub-' || s || '-' || ((((i - 1) / 100) * 3 + (i % 100) - 97) % 72) AS sub_fp,
        'other-workload-' || s || '-' || i AS workload_id,
        'cluster-other-' || s AS cluster_id,
        'collector-other-' || s AS collector_id,
        repeat(md5('other:' || s::text || ':' || i::text), 25 + (i % 4)) AS pad
) AS shape`+secretsIAMScaleK8sPayloadBodySQL, secretsIAMScaleOtherK8sScopes, secretsIAMScaleOtherK8sRowsPerScope)

	// Vault scope: auth roles, their ACL policies, KV metadata, and
	// coverage warnings. All three vault kinds match S1 under the
	// populated anchor arrays (wantIDs = 10); S3 discovers them
	// across passes 1, 2, and 3.
	exec("seed vault auth roles", secretsIAMScaleInsertFactSQL+`
SELECT 'vault-role-' || j, '`+secretsIAMScaleVaultScope+`', '`+secretsIAMScaleVaultGen+`',
       'vault_auth_role', fact_domain_family('vault_auth_role'), 'vault_auth_role:vault-role-' || j, '1.0.0',
       'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'vault-role-' || j,
       TIMESTAMPTZ '2026-06-02 12:00:00+00' + j * INTERVAL '1 second',
       TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
       jsonb_build_object(
           'role_join_key', 'sha256:vault-role-' || j,
           'bound_service_account_join_keys',
               jsonb_build_array('sha256:sa-' || (j - 1), 'sha256:sa-' || (j + 63)),
           'token_policy_join_keys', jsonb_build_array('sha256:pol-' || (j - 1)),
           'pad', repeat(md5('vault-role-' || j::text), 26))
FROM generate_series(1, $1) AS j`, secretsIAMScaleVaultRoles)
	exec("seed vault acl policies", secretsIAMScaleInsertFactSQL+`
SELECT 'vault-policy-' || j, '`+secretsIAMScaleVaultScope+`', '`+secretsIAMScaleVaultGen+`',
       'vault_acl_policy', fact_domain_family('vault_acl_policy'), 'vault_acl_policy:vault-policy-' || j, '1.0.0',
       'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'vault-policy-' || j,
       TIMESTAMPTZ '2026-06-02 12:00:00+00' + (10 + j) * INTERVAL '1 second',
       TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
       jsonb_build_object(
           'policy_join_key', 'sha256:pol-' || (j - 1),
           'rules', jsonb_build_array(jsonb_build_object(
               'path_fingerprint', 'sha256:kv-' || ((j - 1) % 2),
               'capabilities', jsonb_build_array('read'))),
           'pad', repeat(md5('vault-policy-' || j::text), 26))
FROM generate_series(1, $1) AS j`, secretsIAMScaleVaultRoles)
	exec("seed vault kv metadata", secretsIAMScaleInsertFactSQL+`
SELECT 'vault-kv-' || j, '`+secretsIAMScaleVaultScope+`', '`+secretsIAMScaleVaultGen+`',
       'vault_kv_metadata', fact_domain_family('vault_kv_metadata'), 'vault_kv_metadata:vault-kv-' || j, '1.0.0',
       'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'vault-kv-' || j,
       TIMESTAMPTZ '2026-06-02 12:00:00+00' + (20 + j) * INTERVAL '1 second',
       TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
       jsonb_build_object(
           'mount_join_key', 'sha256:mount-0',
           'kv_path_fingerprint', 'sha256:kv-' || (j - 1),
           'pad', repeat(md5('vault-kv-' || j::text), 26))
FROM generate_series(1, 2) AS j`)
	exec("seed coverage warnings", secretsIAMScaleInsertFactSQL+`
SELECT 'vault-warning-' || j, '`+secretsIAMScaleVaultScope+`', '`+secretsIAMScaleVaultGen+`',
       'secrets_iam_coverage_warning', fact_domain_family('secrets_iam_coverage_warning'), 'secrets_iam_coverage_warning:vault-warning-' || j, '1.0.0',
       'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'vault-warning-' || j,
       TIMESTAMPTZ '2026-06-02 12:00:00+00' + (30 + j) * INTERVAL '1 second',
       TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
       jsonb_build_object(
           'provider', 'vault', 'warning_kind', 'scale-fixture',
           'pad', repeat(md5('vault-warning-' || j::text), 26))
FROM generate_series(1, 2) AS j`)

	// Non-secrets decoys spread over the decoy scopes. Payload stays
	// near 200 bytes, matching the planner proof's decoys.
	exec("seed decoy rows", `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload
)
SELECT 'decoy-' || lpad(i::text, 10, '0'),
       'decoy-scope-' || (1 + (i % $2)),
       'decoy-gen-' || (1 + (i % $2)),
       (ARRAY['file','repository','content_entity','aws_resource'])[1 + (i % 4)],
       fact_domain_family((ARRAY['file','repository','content_entity','aws_resource'])[1 + (i % 4)]),
       'decoy:' || i, 'git', 'decoy-' || i,
       TIMESTAMPTZ '2026-06-02 12:00:00+00' + (i % 86400) * INTERVAL '1 second',
       TIMESTAMPTZ '2026-06-02 12:00:00+00',
       jsonb_build_object(
           'pad', repeat('x', 140),
           'service_account_join_key', 'sha256:decoy-' || (i % 1000))
FROM generate_series(1, $1) AS i`, decoyRows, secretsIAMScaleDecoyScopes)

	exec("analyze fact records", "ANALYZE fact_records")
	exec("analyze scopes", "ANALYZE ingestion_scopes")
	exec("analyze generations", "ANALYZE scope_generations")

	return verifySecretsIAMScaleFixture(ctx, t, db, decoyRows)
}

// verifySecretsIAMScaleFixture re-measures every fixture floor and
// expected cardinality from the seeded tables, so a seed drift fails
// here instead of silently weakening the shapes that follow.
func verifySecretsIAMScaleFixture(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	decoyRows int,
) secretsIAMScaleStats {
	t.Helper()

	var stats secretsIAMScaleStats
	count := func(label string, query string, args ...any) int64 {
		t.Helper()
		var value int64
		if err := db.QueryRowContext(ctx, query, args...).Scan(&value); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		return value
	}

	stats.TrustRows = count("count seed trust rows",
		`SELECT count(*) FROM fact_records WHERE scope_id = $1`, secretsIAMScaleSeedScope)
	if want := int64(secretsIAMScaleGenerations * secretsIAMScaleRowsPerGen); stats.TrustRows != want {
		t.Fatalf("seed trust rows = %d, want %d", stats.TrustRows, want)
	}
	perGen := count("count generations at floor", `
SELECT count(*) FROM (
    SELECT generation_id FROM fact_records
    WHERE scope_id = $1
    GROUP BY generation_id
    HAVING count(*) >= $2
) AS gens`, secretsIAMScaleSeedScope, secretsIAMScaleRowsPerGen)
	if perGen != secretsIAMScaleGenerations {
		t.Fatalf("seed generations with >= %d rows = %d, want %d",
			secretsIAMScaleRowsPerGen, perGen, secretsIAMScaleGenerations)
	}

	stats.OtherActiveTrustRows = count("count other active kubernetes_live trust rows", `
SELECT count(*)
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id AND generation.generation_id = fact.generation_id
WHERE fact.scope_id LIKE 'k8s-other-scope-%'
  AND fact.fact_kind = ANY($1::text[])
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'`, secretsIAMTrustChainExpansionFactKinds)
	if want := int64(secretsIAMScaleOtherK8sScopes * secretsIAMScaleOtherK8sRowsPerScope); stats.OtherActiveTrustRows != want {
		t.Fatalf("other active kubernetes_live trust rows = %d, want %d", stats.OtherActiveTrustRows, want)
	}
	anchors := secretsIAMScaleAnchors()
	otherAnchorOverlap := count("count other scope anchor overlap", `
SELECT count(*) FROM fact_records
WHERE scope_id LIKE 'k8s-other-scope-%'
  AND (
      payload->>'service_account_join_key' = ANY($1::text[])
      OR payload->>'role_arn' = ANY($2::text[])
      OR payload->>'web_identity_subject_fingerprint' = ANY($3::text[])
  )`,
		anchors.serviceAccountJoinKeys.values(),
		anchors.roleARNs.values(),
		anchors.webIdentitySubjectFingerprints.values())
	if otherAnchorOverlap != 0 {
		t.Fatalf("other active kubernetes_live rows matching query anchors = %d, want 0", otherAnchorOverlap)
	}

	stats.IndexRows = count("count partial index rows", `
SELECT count(*) FROM fact_records
WHERE fact_kind = ANY($1::text[]) AND is_tombstone = FALSE`,
		secretsIAMTrustChainExpansionFactKinds)
	if stats.IndexRows < 14400 {
		t.Fatalf("partial index rows N_idx = %d, want >= 14400", stats.IndexRows)
	}

	var distinctSA, distinctRoles, distinctSubjects int64
	if err := db.QueryRowContext(ctx, `
SELECT count(DISTINCT payload->>'service_account_join_key'),
       count(DISTINCT payload->>'role_arn'),
       count(DISTINCT payload->>'web_identity_subject_fingerprint')
FROM fact_records WHERE scope_id = $1 AND generation_id = $2`,
		secretsIAMScaleSeedScope, secretsIAMScaleActiveGen).Scan(&distinctSA, &distinctRoles, &distinctSubjects); err != nil {
		t.Fatalf("count distinct anchors: %v", err)
	}
	if distinctSA < secretsIAMScaleSAKeys {
		t.Fatalf("distinct service_account_join_key in active generation = %d, want >= %d",
			distinctSA, secretsIAMScaleSAKeys)
	}
	if distinctRoles < secretsIAMScaleRoleARNs {
		t.Fatalf("distinct role_arn in active generation = %d, want >= %d",
			distinctRoles, secretsIAMScaleRoleARNs)
	}
	if distinctSubjects < secretsIAMScaleSubjects {
		t.Fatalf("distinct web_identity_subject_fingerprint in active generation = %d, want >= %d",
			distinctSubjects, secretsIAMScaleSubjects)
	}

	var avgPayload float64
	var maxPayload int64
	if err := db.QueryRowContext(ctx, `
SELECT avg(pg_column_size(payload)), max(pg_column_size(payload))
FROM fact_records WHERE fact_kind = ANY($1::text[]) AND is_tombstone = FALSE`,
		secretsIAMTrustChainExpansionFactKinds).Scan(&avgPayload, &maxPayload); err != nil {
		t.Fatalf("measure payload sizes: %v", err)
	}
	t.Logf("matching payload pg_column_size: avg=%.1f max=%d", avgPayload, maxPayload)
	if avgPayload < 860 {
		t.Fatalf("matching payload avg pg_column_size = %.1f, want >= 860", avgPayload)
	}
	if maxPayload < 1100 {
		t.Fatalf("matching payload max pg_column_size = %d, want >= 1100", maxPayload)
	}

	decoyScopes := count("count decoy scopes",
		`SELECT count(*) FROM ingestion_scopes WHERE scope_id LIKE 'decoy-scope-%'`)
	if decoyScopes < 9500 {
		t.Fatalf("decoy scopes = %d, want >= 9500", decoyScopes)
	}
	decoyCount := count("count decoy rows",
		`SELECT count(*) FROM fact_records WHERE fact_id LIKE 'decoy-%'`)
	if decoyCount != int64(decoyRows) {
		t.Fatalf("decoy rows = %d, want %d", decoyCount, decoyRows)
	}

	// Kind mix in the active generation: 1848/240/240/72 of 2,400.
	rows, err := db.QueryContext(ctx, `
SELECT fact_kind, count(*) FROM fact_records
WHERE scope_id = $1 AND generation_id = $2 GROUP BY fact_kind`,
		secretsIAMScaleSeedScope, secretsIAMScaleActiveGen)
	if err != nil {
		t.Fatalf("count kind mix: %v", err)
	}
	defer func() { _ = rows.Close() }()
	wantMix := map[string]int64{
		"k8s_workload_identity_use":         1848,
		"k8s_service_account":               240,
		"k8s_service_account_token_posture": 240,
		"eks_irsa_annotation":               72,
	}
	gotMix := map[string]int64{}
	for rows.Next() {
		var kind string
		var n int64
		if err := rows.Scan(&kind, &n); err != nil {
			t.Fatalf("scan kind mix: %v", err)
		}
		gotMix[kind] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read kind mix: %v", err)
	}
	for kind, want := range wantMix {
		if gotMix[kind] != want {
			t.Fatalf("active generation kind %q count = %d, want %d", kind, gotMix[kind], want)
		}
	}

	var sparseRoles, vaultPolicies, vaultKV int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FILTER (WHERE fact_kind = 'vault_auth_role'),
       count(*) FILTER (WHERE fact_kind = 'vault_acl_policy'),
       count(*) FILTER (WHERE fact_kind = 'vault_kv_metadata')
FROM fact_records
WHERE scope_id = $1 AND generation_id = $2 AND is_tombstone = FALSE`,
		secretsIAMScaleVaultScope, secretsIAMScaleVaultGen).Scan(&sparseRoles, &vaultPolicies, &vaultKV); err != nil {
		t.Fatalf("count vault fixture rows: %v", err)
	}
	stats.SparseWantIDs = sparseRoles
	if stats.SparseWantIDs != secretsIAMScaleVaultRoles || stats.SparseWantIDs >= 500 {
		t.Fatalf("sparse vault auth roles = %d, want %d (< 500)", stats.SparseWantIDs, secretsIAMScaleVaultRoles)
	}
	stats.PagedWantIDs = int(count("count active seed generation rows", `
SELECT count(*) FROM fact_records
WHERE scope_id = $1 AND generation_id = $2 AND is_tombstone = FALSE`,
		secretsIAMScaleSeedScope, secretsIAMScaleActiveGen))
	if stats.PagedWantIDs != secretsIAMScaleRowsPerGen || stats.PagedWantIDs < 1501 {
		t.Fatalf("paged active seed rows = %d, want %d (>= 1501)", stats.PagedWantIDs, secretsIAMScaleRowsPerGen)
	}
	stats.VaultPolicyRows = vaultPolicies
	if stats.VaultPolicyRows != secretsIAMScaleVaultRoles {
		t.Fatalf("vault acl policies = %d, want %d", stats.VaultPolicyRows, secretsIAMScaleVaultRoles)
	}
	stats.VaultKVRows = vaultKV
	if stats.VaultKVRows != 2 {
		t.Fatalf("vault kv metadata = %d, want 2", stats.VaultKVRows)
	}
	return stats
}
