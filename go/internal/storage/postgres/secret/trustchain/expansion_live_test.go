// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package trustchain

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// secretsIAMTrustChainIndex495SQL is the frozen pre-squash 495 index
// statement, re-applied verbatim below for the idempotency passes
// (Wave 2A folded 495 into 001_baseline.sql).
const secretsIAMTrustChainIndex495SQL = `CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_secrets_iam_trust_chain_idx
    ON fact_records (observed_at ASC, fact_id ASC)
    WHERE fact_kind IN (
        'aws_iam_principal',
        'aws_iam_trust_policy',
        'aws_iam_permission_policy',
        'aws_iam_policy_attachment',
        'aws_iam_permission_boundary',
        'gcp_iam_principal',
        'gcp_iam_trust_policy',
        'gcp_iam_permission_policy',
        'k8s_service_account',
        'k8s_workload_identity_use',
        'k8s_gcp_workload_identity_binding',
        'k8s_service_account_token_posture',
        'eks_irsa_annotation',
        'eks_pod_identity_association',
        'vault_auth_role',
        'vault_acl_policy',
        'vault_kv_metadata',
        'secrets_iam_coverage_warning'
    )
      AND is_tombstone = FALSE;`

// TestSecretsIAMTrustChainExpansionUsesPartialIndexLive proves migration 495
// on a live Postgres against the shape that timed out on QA (#12614): a
// fact_records table dominated by non-secrets rows across many active
// generations, where the pre-fix expansion statement drove a nested loop
// over every active generation through
// fact_records_scope_generation_keyset_idx and filtered fact_kind plus the
// JSONB anchors in the heap.
//
// The fixture is a minimal schema (only the columns the statements read),
// but it carries the main competing fact_records indexes production has
// (fact_records_scope_generation_keyset_idx,
// fact_records_scope_generation_idx and
// fact_records_collector_status_active_idx, DDL copied from the
// bootstrap) and a substantial non-matching secrets/IAM population:
// 20k anchor-mismatched secrets rows in active decoy generations, 5k
// anchor-matching rows in a superseded generation, and 5k
// anchor-matching tombstones in an active generation, on top of 100k
// non-secrets decoys. So the partial index itself is mostly rows the
// EXISTS active-generation probe or the anchor predicates must reject,
// not rows the query returns.
//
// It covers what the fake-based tests structurally cannot: a planner
// decision. Both the first-page and cursor statements must plan from
// fact_records_secrets_iam_trust_chain_idx under a forced generic plan (the
// mode the services get through database/sql), no competing fact_records
// index may appear, and the loader must return only the active cross-scope
// matches -- not the seed generation, not an inactive generation, not a
// generation the scope points at whose status is not active, not a
// tombstone. More than one production page of matches shares a single
// observed_at, so the (observed_at, fact_id) keyset must return every
// matching row exactly once across the page boundary: none skipped, none
// repeated. This proves predicate provability and planner choice at this
// fixture's density; it is not a production-density benchmark.
func TestSecretsIAMTrustChainExpansionUsesPartialIndexLive(t *testing.T) {
	const (
		schema    = "eshu_12614_secrets_iam_expansion_live"
		seedScope = "k8s-scope"
		seedGen   = "k8s-gen"
		saKey     = "sha256:service-account"
	)

	// The postgres-scheduled disposable_storage job sets this pair with its
	// DISPOSABLE opt-in instead of ESHU_POSTGRES_TEST_DSN, so bridge it onto
	// the local-run variable; local runs keep using ESHU_POSTGRES_TEST_DSN.
	if bridged := strings.TrimSpace(os.Getenv("ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES_DSN")); bridged != "" {
		if os.Getenv("ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES_DISPOSABLE") != "1" {
			t.Fatal("ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES_DSN is set without ESHU_TEST_SECRETS_IAM_EXPANSION_POSTGRES_DISPOSABLE=1")
		}
		t.Setenv("ESHU_POSTGRES_TEST_DSN", bridged)
	}
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live #12614 secrets/IAM expansion proof")
	}
	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	adminDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = adminDB.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	if _, err := adminDB.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE; CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create isolated proof schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := adminDB.ExecContext(cleanupCtx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Errorf("drop isolated proof schema: %v", err)
		}
	})

	parsedDSN, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse Postgres DSN: %v", err)
	}
	query := parsedDSN.Query()
	query.Set("search_path", schema)
	parsedDSN.RawQuery = query.Encode()
	db, err := sql.Open("pgx", parsedDSN.String())
	if err != nil {
		t.Fatalf("open isolated Postgres schema: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	if _, err := db.ExecContext(ctx, `
CREATE TABLE ingestion_scopes (
    scope_id TEXT PRIMARY KEY,
    active_generation_id TEXT
);
CREATE TABLE scope_generations (
    scope_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    status TEXT NOT NULL,
    PRIMARY KEY (scope_id, generation_id)
);
CREATE TABLE fact_records (
    fact_id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL,
    generation_id TEXT NOT NULL,
    fact_kind TEXT NOT NULL,
    stable_fact_key TEXT NOT NULL,
    schema_version TEXT NOT NULL DEFAULT '0.0.0',
    collector_kind TEXT NOT NULL DEFAULT 'unknown',
    fencing_token BIGINT NOT NULL DEFAULT 0,
    source_confidence TEXT NOT NULL DEFAULT 'unknown',
    source_system TEXT NOT NULL,
    source_fact_key TEXT NOT NULL,
    source_uri TEXT NULL,
    source_record_id TEXT NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    ingested_at TIMESTAMPTZ NOT NULL,
    is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    domain_family TEXT NOT NULL DEFAULT 'identity_secrets'
);
CREATE INDEX fact_records_scope_generation_keyset_idx
    ON fact_records (scope_id, generation_id, observed_at ASC, fact_id ASC);
CREATE INDEX fact_records_scope_generation_idx
    ON fact_records (scope_id, generation_id, fact_kind, observed_at DESC);
CREATE INDEX fact_records_collector_status_active_idx
    ON fact_records (
        scope_id,
        generation_id,
        source_system,
        fact_kind,
        observed_at DESC,
        ingested_at DESC
    )
    WHERE is_tombstone = FALSE;

INSERT INTO ingestion_scopes (scope_id, active_generation_id)
SELECT 'decoy-scope-' || i, 'decoy-gen-' || i FROM generate_series(1, 200) AS i;
INSERT INTO scope_generations (scope_id, generation_id, status)
SELECT 'decoy-scope-' || i, 'decoy-gen-' || i, 'active' FROM generate_series(1, 200) AS i;
INSERT INTO ingestion_scopes (scope_id, active_generation_id) VALUES
    ('`+seedScope+`', '`+seedGen+`'),
    ('aws-scope', 'aws-gen'),
    ('stale-scope', 'stale-gen-new'),
    ('pending-scope', 'pending-gen');
INSERT INTO scope_generations (scope_id, generation_id, status) VALUES
    ('`+seedScope+`', '`+seedGen+`', 'active'),
    ('aws-scope', 'aws-gen', 'active'),
    ('stale-scope', 'stale-gen-new', 'active'),
    ('stale-scope', 'stale-gen-old', 'superseded'),
    ('pending-scope', 'pending-gen', 'pending');

INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload
)
SELECT 'decoy-' || lpad(i::text, 8, '0'),
       'decoy-scope-' || (1 + (i % 200)),
       'decoy-gen-' || (1 + (i % 200)),
       'file',
       'code',
       'file:decoy:' || i,
       'git', 'decoy-' || i,
       TIMESTAMPTZ '2026-06-02 12:00:00+00' + (i % 86400) * INTERVAL '1 second',
       TIMESTAMPTZ '2026-06-02 12:00:00+00',
       jsonb_build_object('pad', repeat('x', 200), 'service_account_join_key', 'sha256:decoy-' || i)
FROM generate_series(1, 100000) AS i;

INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
    collector_kind, source_confidence, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload
)
SELECT 'nomatch-secrets-' || lpad(i::text, 8, '0'),
       'decoy-scope-' || (1 + (i % 200)),
       'decoy-gen-' || (1 + (i % 200)),
       (ARRAY['k8s_service_account','eks_irsa_annotation','aws_iam_principal','vault_auth_role'])[1 + (i % 4)],
       'identity_secrets',
       'secrets:nomatch:' || i, '1.0.0',
       'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'nomatch-secrets-' || i,
       TIMESTAMPTZ '2026-06-02 12:00:00+00' + (i % 86400) * INTERVAL '1 second',
       TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
       jsonb_build_object('pad', repeat('x', 200),
           'service_account_join_key', 'sha256:nonmatch-' || i,
           'role_arn', 'arn:aws:iam::123456789012:role/nonmatch-' || i)
FROM generate_series(1, 20000) AS i;

INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
    collector_kind, source_confidence, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload
)
SELECT 'superseded-match-' || lpad(i::text, 8, '0'),
       'stale-scope', 'stale-gen-old', 'eks_irsa_annotation', 'identity_secrets',
       'eks_irsa_annotation:superseded-match-' || i, '1.0.0',
       'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'superseded-match-' || i,
       TIMESTAMPTZ '2026-06-02 12:00:00+00' + (i % 86400) * INTERVAL '1 second',
       TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
       jsonb_build_object('service_account_join_key', '`+saKey+`')
FROM generate_series(1, 5000) AS i;

INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
    collector_kind, source_confidence, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload
)
SELECT 'tombstone-match-' || lpad(i::text, 8, '0'),
       'aws-scope', 'aws-gen', 'eks_irsa_annotation', 'identity_secrets',
       'eks_irsa_annotation:tombstone-match-' || i, '1.0.0',
       'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'tombstone-match-' || i,
       TIMESTAMPTZ '2026-06-02 12:00:00+00' + (i % 86400) * INTERVAL '1 second',
       TIMESTAMPTZ '2026-06-02 12:00:00+00', TRUE,
       jsonb_build_object('service_account_join_key', '`+saKey+`')
FROM generate_series(1, 5000) AS i;

INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
    collector_kind, source_confidence, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload
) VALUES
    ('match-irsa', 'aws-scope', 'aws-gen', 'eks_irsa_annotation', 'identity_secrets', 'eks_irsa_annotation:match', '1.0.0',
     'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'match-irsa',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
     '{"service_account_join_key":"`+saKey+`","role_arn":"arn:aws:iam::123456789012:role/payments-api"}'::jsonb),
    ('seed-gen-irsa', '`+seedScope+`', '`+seedGen+`', 'eks_irsa_annotation', 'identity_secrets', 'eks_irsa_annotation:seed', '1.0.0',
     'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'seed-gen-irsa',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
     '{"service_account_join_key":"`+saKey+`"}'::jsonb),
    ('stale-gen-irsa', 'stale-scope', 'stale-gen-old', 'eks_irsa_annotation', 'identity_secrets', 'eks_irsa_annotation:stale', '1.0.0',
     'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'stale-gen-irsa',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
     '{"service_account_join_key":"`+saKey+`"}'::jsonb),
    ('pending-gen-irsa', 'pending-scope', 'pending-gen', 'eks_irsa_annotation', 'identity_secrets', 'eks_irsa_annotation:pending', '1.0.0',
     'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'pending-gen-irsa',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
     '{"service_account_join_key":"`+saKey+`"}'::jsonb),
    ('tombstone-irsa', 'aws-scope', 'aws-gen', 'eks_irsa_annotation', 'identity_secrets', 'eks_irsa_annotation:tomb', '1.0.0',
     'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'tombstone-irsa',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00', TRUE,
     '{"service_account_join_key":"`+saKey+`"}'::jsonb),
    ('nomatch-sa', 'aws-scope', 'aws-gen', 'k8s_service_account', 'identity_secrets', 'k8s_service_account:nomatch', '1.0.0',
     'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'nomatch-sa',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
     '{"service_account_join_key":"sha256:someone-else"}'::jsonb);
ANALYZE fact_records;
ANALYZE ingestion_scopes;
ANALYZE scope_generations;
`); err != nil {
		t.Fatalf("seed expansion proof fixture: %v", err)
	}

	// One more than a full production page of additional matches, every row
	// at the same observed_at as match-irsa, so the page boundary falls
	// inside a single observed_at value and only the fact_id half of the
	// keyset cursor can separate the pages.
	bulkMatches := pgshared.ListFactsByKindPageSize + 1
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
    collector_kind, source_confidence, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload
)
SELECT 'page-match-' || lpad(i::text, 4, '0'),
       'aws-scope', 'aws-gen', 'eks_irsa_annotation', 'identity_secrets',
       'eks_irsa_annotation:page-match-' || i, '1.0.0',
       'secrets_iam_posture', 'reported', 'secrets_iam_posture',
       'page-match-' || lpad(i::text, 4, '0'),
       TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
       jsonb_build_object('service_account_join_key', '`+saKey+`')
FROM generate_series(1, $1) AS i
`, bulkMatches); err != nil {
		t.Fatalf("seed expansion pagination matches: %v", err)
	}
	if _, err := db.ExecContext(ctx, "ANALYZE fact_records"); err != nil {
		t.Fatalf("analyze expansion pagination matches: %v", err)
	}

	definitions := secretsIAMTrustChainIndexDefinitions(t)
	for pass := 1; pass <= 2; pass++ {
		if err := postgres.ApplyDefinitions(ctx, postgres.SQLDB{DB: db}, definitions); err != nil {
			t.Fatalf("apply migration 495 pass %d: %v", pass, err)
		}
	}
	if _, err := db.ExecContext(ctx, "ANALYZE fact_records"); err != nil {
		t.Fatalf("analyze after index build: %v", err)
	}

	anchors := emptySecretsIAMTrustChainAnchors()
	anchors.serviceAccountJoinKeys.add(saKey)
	store := NewEvidenceLoader(postgres.SQLDB{DB: db}, factstore.NewFactStore(postgres.SQLDB{DB: db}))
	loaded, err := store.listActiveSecretsIAMTrustChainFacts(ctx, anchors, seedScope, seedGen)
	if err != nil {
		t.Fatalf("listActiveSecretsIAMTrustChainFacts() error = %v, want nil", err)
	}
	wantIDs := map[string]int{"match-irsa": 1}
	for i := 1; i <= bulkMatches; i++ {
		wantIDs[fmt.Sprintf("page-match-%04d", i)] = 1
	}
	if got, want := len(loaded), len(wantIDs); got != want {
		t.Fatalf("loaded facts = %d, want %d", got, want)
	}
	gotIDs := map[string]int{}
	for i, envelope := range loaded {
		gotIDs[envelope.FactID]++
		if i > 0 {
			prev := loaded[i-1]
			if envelope.ObservedAt.Before(prev.ObservedAt) ||
				(envelope.ObservedAt.Equal(prev.ObservedAt) && envelope.FactID <= prev.FactID) {
				t.Fatalf("loaded order breaks at %d: (%s, %q) then (%s, %q)",
					i, prev.ObservedAt, prev.FactID, envelope.ObservedAt, envelope.FactID)
			}
		}
	}
	for id := range wantIDs {
		if gotIDs[id] != 1 {
			t.Fatalf("matching fact %q returned %d times, want exactly once", id, gotIDs[id])
		}
	}
	for id := range gotIDs {
		if wantIDs[id] != 1 {
			t.Fatalf("unexpected fact %q returned (seed, stale, tombstone, or non-match leaked)", id)
		}
	}

	for _, mode := range []string{"auto", "force_generic_plan"} {
		assertSecretsIAMExpansionPlan(ctx, t, db, mode, "first", listActiveSecretsIAMTrustChainFactsQuery,
			"text[], text[], text[], text[], text[], text[], text[], text[], text, text, int",
			"ARRAY['"+saKey+"']::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], '"+seedScope+"', '"+seedGen+"', 500")
		assertSecretsIAMExpansionPlan(ctx, t, db, mode, "cursor", listActiveSecretsIAMTrustChainFactsCursorQuery,
			"text[], text[], text[], text[], text[], text[], text[], text[], text, text, timestamptz, text, int",
			"ARRAY['"+saKey+"']::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], '"+seedScope+"', '"+seedGen+"', TIMESTAMPTZ '2026-06-02 11:00:00+00', 'a', 500")
	}
}

func secretsIAMTrustChainIndexDefinitions(t *testing.T) []postgres.Definition {
	t.Helper()
	return []postgres.Definition{{
		Name: "fact_records_secrets_iam_trust_chain_idx",
		Path: "test/495_fact_records_secrets_iam_trust_chain_idx.sql",
		SQL:  secretsIAMTrustChainIndex495SQL,
	}}
}

func assertSecretsIAMExpansionPlan(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	planMode string,
	label string,
	statement string,
	paramTypes string,
	executeArgs string,
) {
	t.Helper()

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire connection for %s %s plan: %v", label, planMode, err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", planMode, err)
	}
	defer func() {
		resetCtx, resetCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer resetCancel()
		if _, resetErr := conn.ExecContext(resetCtx, "RESET plan_cache_mode"); resetErr != nil {
			t.Errorf("reset plan_cache_mode after %s %s: %v", label, planMode, resetErr)
		}
	}()
	name := "secrets_iam_expansion_" + label + "_probe"
	if _, err := conn.ExecContext(ctx, "PREPARE "+name+" ("+paramTypes+") AS "+statement); err != nil {
		t.Fatalf("prepare %s probe for %s plan: %v", label, planMode, err)
	}
	defer func() {
		deallocCtx, deallocCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer deallocCancel()
		_, _ = conn.ExecContext(deallocCtx, "DEALLOCATE "+name)
	}()

	execute := "EXECUTE " + name + "(" + executeArgs + ")"
	for i := 0; i < 6; i++ {
		if _, err := conn.ExecContext(ctx, execute); err != nil {
			t.Fatalf("execute %s probe under %s plan: %v", label, planMode, err)
		}
	}
	rows, err := conn.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+execute)
	if err != nil {
		t.Fatalf("explain %s probe under %s plan: %v", label, planMode, err)
	}
	defer func() { _ = rows.Close() }()

	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan %s plan line under %s plan: %v", label, planMode, err)
		}
		plan.WriteString(line)
		plan.WriteString("\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read %s plan under %s plan: %v", label, planMode, err)
	}
	planText := plan.String()
	if !strings.Contains(planText, postgres.SecretsIAMTrustChainExpansionIndexName) {
		t.Fatalf("%s statement did not use %s under %s plan:\n%s", label, postgres.SecretsIAMTrustChainExpansionIndexName, planMode, planText)
	}
	if strings.Contains(planText, "fact_records_scope_generation_keyset_idx") {
		t.Fatalf("%s statement fell back to the per-generation keyset scan under %s plan:\n%s", label, planMode, planText)
	}
	for _, competing := range []string{"fact_records_scope_generation_idx", "fact_records_collector_status_active_idx"} {
		if strings.Contains(planText, competing) {
			t.Fatalf("%s statement used competing index %s under %s plan:\n%s", label, competing, planMode, planText)
		}
	}
	if strings.Contains(planText, "Seq Scan on fact_records") {
		t.Fatalf("%s statement sequentially scanned fact_records under %s plan:\n%s", label, planMode, planText)
	}
}
