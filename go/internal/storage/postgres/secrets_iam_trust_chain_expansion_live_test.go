// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestSecretsIAMTrustChainExpansionUsesPartialIndexLive proves migration 495
// on a live Postgres against the shape that timed out on QA (#12614): a
// fact_records table dominated by non-secrets rows across many active
// generations, where the pre-fix expansion statement drove a nested loop
// over every active generation through
// fact_records_scope_generation_keyset_idx and filtered fact_kind plus the
// JSONB anchors in the heap.
//
// It covers what the fake-based tests structurally cannot: a planner
// decision. Both the first-page and cursor statements must plan from
// fact_records_secrets_iam_trust_chain_idx under a forced generic plan (the
// mode the services get through database/sql), the keyset index must not
// appear, and the loader must return only the active cross-scope match --
// not the seed generation, not an inactive generation, not a tombstone.
func TestSecretsIAMTrustChainExpansionUsesPartialIndexLive(t *testing.T) {
	const (
		schema    = "eshu_12614_secrets_iam_expansion_live"
		seedScope = "k8s-scope"
		seedGen   = "k8s-gen"
		saKey     = "sha256:service-account"
	)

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
    payload JSONB NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX fact_records_scope_generation_keyset_idx
    ON fact_records (scope_id, generation_id, observed_at ASC, fact_id ASC);

INSERT INTO ingestion_scopes (scope_id, active_generation_id)
SELECT 'decoy-scope-' || i, 'decoy-gen-' || i FROM generate_series(1, 200) AS i;
INSERT INTO scope_generations (scope_id, generation_id, status)
SELECT 'decoy-scope-' || i, 'decoy-gen-' || i, 'active' FROM generate_series(1, 200) AS i;
INSERT INTO ingestion_scopes (scope_id, active_generation_id) VALUES
    ('`+seedScope+`', '`+seedGen+`'),
    ('aws-scope', 'aws-gen'),
    ('stale-scope', 'stale-gen-new');
INSERT INTO scope_generations (scope_id, generation_id, status) VALUES
    ('`+seedScope+`', '`+seedGen+`', 'active'),
    ('aws-scope', 'aws-gen', 'active'),
    ('stale-scope', 'stale-gen-new', 'active'),
    ('stale-scope', 'stale-gen-old', 'superseded');

INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, payload
)
SELECT 'decoy-' || lpad(i::text, 8, '0'),
       'decoy-scope-' || (1 + (i % 200)),
       'decoy-gen-' || (1 + (i % 200)),
       'file',
       'file:decoy:' || i,
       'git', 'decoy-' || i,
       TIMESTAMPTZ '2026-06-02 12:00:00+00' + (i % 86400) * INTERVAL '1 second',
       TIMESTAMPTZ '2026-06-02 12:00:00+00',
       jsonb_build_object('pad', repeat('x', 200), 'service_account_join_key', 'sha256:decoy-' || i)
FROM generate_series(1, 100000) AS i;

INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
    collector_kind, source_confidence, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload
) VALUES
    ('match-irsa', 'aws-scope', 'aws-gen', 'eks_irsa_annotation', 'eks_irsa_annotation:match', '1.0.0',
     'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'match-irsa',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
     '{"service_account_join_key":"`+saKey+`","role_arn":"arn:aws:iam::123456789012:role/payments-api"}'::jsonb),
    ('seed-gen-irsa', '`+seedScope+`', '`+seedGen+`', 'eks_irsa_annotation', 'eks_irsa_annotation:seed', '1.0.0',
     'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'seed-gen-irsa',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
     '{"service_account_join_key":"`+saKey+`"}'::jsonb),
    ('stale-gen-irsa', 'stale-scope', 'stale-gen-old', 'eks_irsa_annotation', 'eks_irsa_annotation:stale', '1.0.0',
     'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'stale-gen-irsa',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
     '{"service_account_join_key":"`+saKey+`"}'::jsonb),
    ('tombstone-irsa', 'aws-scope', 'aws-gen', 'eks_irsa_annotation', 'eks_irsa_annotation:tomb', '1.0.0',
     'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'tombstone-irsa',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00', TRUE,
     '{"service_account_join_key":"`+saKey+`"}'::jsonb),
    ('nomatch-sa', 'aws-scope', 'aws-gen', 'k8s_service_account', 'k8s_service_account:nomatch', '1.0.0',
     'secrets_iam_posture', 'reported', 'secrets_iam_posture', 'nomatch-sa',
     TIMESTAMPTZ '2026-06-02 12:00:00+00', TIMESTAMPTZ '2026-06-02 12:00:00+00', FALSE,
     '{"service_account_join_key":"sha256:someone-else"}'::jsonb);
ANALYZE fact_records;
ANALYZE ingestion_scopes;
ANALYZE scope_generations;
`); err != nil {
		t.Fatalf("seed expansion proof fixture: %v", err)
	}

	definitions := secretsIAMTrustChainIndexDefinitions(t)
	for pass := 1; pass <= 2; pass++ {
		if err := ApplyDefinitions(ctx, SQLDB{DB: db}, definitions); err != nil {
			t.Fatalf("apply migration 495 pass %d: %v", pass, err)
		}
	}
	if _, err := db.ExecContext(ctx, "ANALYZE fact_records"); err != nil {
		t.Fatalf("analyze after index build: %v", err)
	}

	anchors := emptySecretsIAMTrustChainAnchors()
	anchors.serviceAccountJoinKeys.add(saKey)
	store := NewFactStore(SQLDB{DB: db})
	loaded, err := store.listActiveSecretsIAMTrustChainFacts(ctx, anchors, seedScope, seedGen, nil)
	if err != nil {
		t.Fatalf("listActiveSecretsIAMTrustChainFacts() error = %v, want nil", err)
	}
	if got, want := len(loaded), 1; got != want {
		t.Fatalf("loaded facts = %d, want %d (%#v)", got, want, loaded)
	}
	if got := loaded[0].FactID; got != "match-irsa" {
		t.Fatalf("loaded fact = %q, want match-irsa", got)
	}

	for _, mode := range []string{"auto", "force_generic_plan"} {
		assertSecretsIAMExpansionPlan(ctx, t, db, mode, "first", listActiveSecretsIAMTrustChainFactsQuery,
			"text[], text[], text[], text[], text[], text[], text[], text, text, text[], int",
			"ARRAY['"+saKey+"']::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], '"+seedScope+"', '"+seedGen+"', ARRAY[]::text[], 500")
		assertSecretsIAMExpansionPlan(ctx, t, db, mode, "cursor", listActiveSecretsIAMTrustChainFactsCursorQuery,
			"text[], text[], text[], text[], text[], text[], text[], text, text, text[], timestamptz, text, int",
			"ARRAY['"+saKey+"']::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], ARRAY[]::text[], '"+seedScope+"', '"+seedGen+"', ARRAY[]::text[], TIMESTAMPTZ '2026-06-02 11:00:00+00', 'a', 500")
	}
}

func secretsIAMTrustChainIndexDefinitions(t *testing.T) []Definition {
	t.Helper()
	for _, definition := range BootstrapDefinitions() {
		if strings.HasSuffix(definition.Path, "495_fact_records_secrets_iam_trust_chain_idx.sql") {
			return []Definition{definition}
		}
	}
	t.Fatal("migration 495 definition not found")
	return nil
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
	name := "secrets_iam_expansion_" + label + "_probe"
	if _, err := conn.ExecContext(ctx, "PREPARE "+name+" ("+paramTypes+") AS "+statement); err != nil {
		t.Fatalf("prepare %s probe for %s plan: %v", label, planMode, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+name) }()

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
	if !strings.Contains(planText, secretsIAMTrustChainExpansionIndexName) {
		t.Fatalf("%s statement did not use %s under %s plan:\n%s", label, secretsIAMTrustChainExpansionIndexName, planMode, planText)
	}
	if strings.Contains(planText, "fact_records_scope_generation_keyset_idx") {
		t.Fatalf("%s statement fell back to the per-generation keyset scan under %s plan:\n%s", label, planMode, planText)
	}
	if strings.Contains(planText, "Seq Scan on fact_records") {
		t.Fatalf("%s statement sequentially scanned fact_records under %s plan:\n%s", label, planMode, planText)
	}
}
