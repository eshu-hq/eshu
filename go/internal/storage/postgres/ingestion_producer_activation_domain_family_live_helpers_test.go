// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// #13121 Slice 2 live proof helpers. This file defines no Test functions:
// the proof runs as a t.Run inside
// TestAWSCloudRuntimeDriftReopenGetsFreshElapsedBoundWhileStatePendingLive,
// so sibling slices never collide in the live-test inventory.

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

var producerDF13121Partitions = []string{
	"code", "documentation", "cloud_infra", "identity_secrets",
	"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
}

const (
	producerDF13121ARN        = "arn:aws:ec2:us-east-1:111122223333:instance/i-df13121"
	producerDF13121Digest     = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	producerDF13121Removed    = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	producerDF13121GitScope   = "repo_snapshot:df13121-git"
	producerDF13121GitGen     = "gen:df13121-git"
	producerDF13121StateScope = "state_snapshot:s3:df13121-state"
	producerDF13121StateGen   = "gen:df13121-state"
	producerDF13121AWSScope   = "aws:df13121"
	producerDF13121AWSGen     = "gen:df13121-aws"
	producerDF13121OCIScope   = "oci:df13121-producer"
	producerDF13121OCIOldGen  = "gen:df13121-oci-old"
	producerDF13121OCINewGen  = "gen:df13121-oci-new"
	producerDF13121K8sScope   = "k8s:df13121"
	producerDF13121K8sGen     = "gen:df13121-k8s"
)

// verifyProducerActivationDomainFamilyPruning13121 is the #13121 Slice 2
// proof on live PostgreSQL 18: on a post-524 LIST (domain_family) partitioned
// fact_records the seven producer-activation reopen reads prune strictly to
// their target leaves and the config two-hop state leg seeks the migration
// 180 ARN index on fact_records_cloud_infra, while pre-524 NULL
// domain_family rows are still matched on a nullable unpartitioned shape.
func verifyProducerActivationDomainFamilyPruning13121(t *testing.T) {
	t.Helper()
	if os.Getenv("ESHU_POSTGRES_DISPOSABLE") != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run live Postgres schema tests")
	}
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13121 producer-activation partition-pruning live proof")
	}
	t.Run("partitioned_pruning", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		db := postgresproof.OpenIsolatedSchema(t, dsn, "prod_df13121", setupProducerDF13121PartitionedSchema)
		seedProducerDF13121Corpus(t, ctx, db, false)
		if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
			t.Fatalf("analyze: %v", err)
		}
		owedAt := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)
		assertPrunes := func(name, query string, want []string, args ...any) string {
			t.Helper()
			plan := explainProducerDF13121(t, ctx, db, name, query, args...)
			for _, family := range producerDF13121Partitions {
				target := false
				for _, w := range want {
					if w == family {
						target = true
					}
				}
				if target && !strings.Contains(plan, "fact_records_"+family) {
					t.Fatalf("%s plan missing fact_records_%s:\n%s", name, family, plan)
				}
				if !target && strings.Contains(plan, "fact_records_"+family) {
					t.Fatalf("%s plan scans excluded leaf fact_records_%s:\n%s", name, family, plan)
				}
			}
			return plan
		}
		configPlan := assertPrunes("config listing", listProducerDependentDriftItemsByConfigQuery,
			[]string{"cloud_infra"}, "aws_cloud_runtime_drift", owedAt, []string{"s3"})
		assertPrunes("owed drift ARNs", producerOwedDriftARNsQuery,
			[]string{"cloud_infra"}, producerDF13121StateScope, producerDF13121StateGen)
		assertPrunes("drift listing", listProducerDependentDriftItemsQuery,
			[]string{"cloud_infra"}, "aws_cloud_runtime_drift", owedAt, []string{producerDF13121ARN})
		assertPrunes("owed config kinds", producerOwedConfigKindsQuery,
			[]string{"code"}, producerDF13121GitScope, producerDF13121GitGen)
		ociWant := []string{"cloud_infra", "code", "kubernetes_runtime"}
		assertPrunes("owed OCI keys", producerOwedOCIKeysQuery,
			ociWant, producerDF13121OCIScope, producerDF13121OCINewGen)
		assertPrunes("OCI listing", listProducerDependentOCIItemsQuery,
			ociWant, "kubernetes_correlation_materialization", owedAt,
			[]string{producerDF13121Digest}, []string{"example/app"}, []string{"v1"})
		assertPrunes("evidence probe", producerEvidenceExistsQuery,
			ociWant, producerDF13121OCIScope, producerDF13121OCINewGen)
		child := resolveProducerDF13121IndexChild(t, ctx, db,
			"fact_records_terraform_state_resource_arn_idx", "fact_records_cloud_infra")
		if !strings.Contains(configPlan, child) {
			t.Fatalf("config listing plan does not seek %s (child %s):\n%s",
				"fact_records_terraform_state_resource_arn_idx", child, configPlan)
		}
	})
	t.Run("null_domain_family_preserved", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		db := postgresproof.OpenIsolatedSchema(t, dsn, "prod_df13121_null", setupProducerDF13121NullableSchema)
		seedProducerDF13121Corpus(t, ctx, db, true)
		verifyProducerDF13121NullRows(t, ctx, db)
	})
}

// setupProducerDF13121PartitionedSchema builds the post-524 shape: LIST
// (domain_family), NOT NULL, composite PK, eight leaves, the shipped
// migration 180 ARN index, and the minimal queue tables the shipped reopen
// listing joins.
func setupProducerDF13121PartitionedSchema(ctx context.Context, db *sql.DB) error {
	ddl := []string{
		`CREATE TABLE ingestion_scopes (
			scope_id TEXT PRIMARY KEY, scope_kind TEXT NOT NULL, source_system TEXT NOT NULL,
			source_key TEXT NOT NULL, collector_kind TEXT NOT NULL DEFAULT 'unknown',
			partition_key TEXT NOT NULL DEFAULT '', active_generation_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL DEFAULT 'active', payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE scope_generations (
			generation_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			trigger_kind TEXT NOT NULL, observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL, activated_at TIMESTAMPTZ NULL, superseded_at TIMESTAMPTZ NULL,
			payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE fact_records (
			fact_id TEXT NOT NULL,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
			fact_kind TEXT NOT NULL, domain_family TEXT NOT NULL, stable_fact_key TEXT NOT NULL,
			schema_version TEXT NOT NULL DEFAULT '0.0.0', collector_kind TEXT NOT NULL DEFAULT 'unknown',
			fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'unknown',
			source_system TEXT NOT NULL, source_fact_key TEXT NOT NULL,
			source_uri TEXT NULL, source_record_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb,
			PRIMARY KEY (domain_family, fact_id)
		) PARTITION BY LIST (domain_family)`,
		`CREATE TABLE fact_work_items (
			work_item_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
			stage TEXT NOT NULL, domain TEXT NOT NULL, status TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL,
			reopened_at TIMESTAMPTZ NULL
		)`,
	}
	for _, family := range producerDF13121Partitions {
		ddl = append(ddl, `CREATE TABLE fact_records_`+family+
			` PARTITION OF fact_records FOR VALUES IN ('`+family+`')`)
	}
	ddl = append(ddl, strings.ReplaceAll(
		MigrationSQL("fact_records_terraform_state_resource_arn_idx"),
		"CREATE INDEX CONCURRENTLY ", "CREATE INDEX "))
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// setupProducerDF13121NullableSchema builds the pre-524 shape: an
// unpartitioned fact_records whose domain_family admits NULL, so the proof
// can show the OR-IS-NULL arm still matches unbackfilled rows.
func setupProducerDF13121NullableSchema(ctx context.Context, db *sql.DB) error {
	ddl := []string{
		`CREATE TABLE ingestion_scopes (
			scope_id TEXT PRIMARY KEY, scope_kind TEXT NOT NULL, source_system TEXT NOT NULL,
			source_key TEXT NOT NULL, collector_kind TEXT NOT NULL DEFAULT 'unknown',
			partition_key TEXT NOT NULL DEFAULT '', active_generation_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL DEFAULT 'active', payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE scope_generations (
			generation_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			trigger_kind TEXT NOT NULL, observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL, activated_at TIMESTAMPTZ NULL, superseded_at TIMESTAMPTZ NULL,
			payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE fact_records (
			fact_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
			fact_kind TEXT NOT NULL, domain_family TEXT NULL, stable_fact_key TEXT NOT NULL,
			source_system TEXT NOT NULL, source_fact_key TEXT NOT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE fact_work_items (
			work_item_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
			stage TEXT NOT NULL, domain TEXT NOT NULL, status TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL,
			reopened_at TIMESTAMPTZ NULL
		)`,
	}
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// seedProducerDF13121Corpus seeds one linked producer/consumer corpus: a git
// config generation carrying an s3 backend, a state generation and an AWS
// generation sharing one ARN, an OCI producer generation carrying one live
// digest plus a tombstoned digest whose live predecessor sits in the older
// generation, and a k8s consumer generation referencing the live digest,
// plus floored succeeded work items. With nullFamilies every fact row carries
// NULL domain_family (the pre-524 shape); otherwise each row carries its
// canonical family, plus
// decoy bulk so the planner faces a selectivity choice and one row in every
// excluded leaf so pruning is observable.
func seedProducerDF13121Corpus(t *testing.T, ctx context.Context, db *sql.DB, nullFamilies bool) {
	t.Helper()
	now := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)
	fam := func(family string) string {
		if nullFamilies {
			return "NULL"
		}
		return "'" + family + "'"
	}
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed: %v\n%s", err, stmt)
		}
	}
	exec(`INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
		 observed_at, ingested_at, status, active_generation_id)
		VALUES
		($1, 'repo_snapshot', 'git', 'df13121-git', 'git', 'df13121-git', $6, $6, 'active', $2),
		($3, 'state_snapshot', 'terraform-state', 'df13121-state', 'terraform-state', 'df13121-state', $6, $6, 'active', $4),
		($5, 'aws_account_region', 'aws', 'df13121', 'aws', 'df13121', $6, $6, 'active', $7),
		($8, 'container_registry_repository', 'oci_registry', 'example/app', 'oci_registry', 'example/app', $6, $6, 'active', $9),
		($10, 'cluster', 'kubernetes', 'df13121', 'kubernetes_live', 'df13121', $6, $6, 'active', $11)`,
		producerDF13121GitScope, producerDF13121GitGen,
		producerDF13121StateScope, producerDF13121StateGen,
		producerDF13121AWSScope, now, producerDF13121AWSGen,
		producerDF13121OCIScope, producerDF13121OCINewGen,
		producerDF13121K8sScope, producerDF13121K8sGen)
	exec(`INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		VALUES
		($1, $2, 'commit', $3, $3, 'active', $3),
		($4, $5, 'snapshot', $3, $3, 'active', $3),
		($6, $7, 'snapshot', $3, $3, 'active', $3),
		($8, $9, 'snapshot', $10, $10, 'superseded', NULL),
		($11, $9, 'snapshot', $3, $3, 'active', $3),
		($12, $13, 'sync', $3, $3, 'active', $3)`,
		producerDF13121GitGen, producerDF13121GitScope, now,
		producerDF13121StateGen, producerDF13121StateScope,
		producerDF13121AWSGen, producerDF13121AWSScope,
		producerDF13121OCIOldGen, producerDF13121OCIScope, now.Add(-2*time.Hour),
		producerDF13121OCINewGen, producerDF13121K8sGen, producerDF13121K8sScope)
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system,
		 source_fact_key, observed_at, ingested_at, payload)
		VALUES
		('fact:df13121:cfg', $1, $2, 'file', `+fam("code")+`, 'fact:df13121:cfg', 'git', 'fact:df13121:cfg', $3, $3,
		 '{"repo_id":"df13121-git","relative_path":"main.tf","parsed_file_data":{"terraform_backends":[{"backend_kind":"s3","bucket":"b-13121","key":"k.tfstate"}]}}'::jsonb),
		('fact:df13121:state', $4, $5, 'terraform_state_resource', `+fam("cloud_infra")+`, 'fact:df13121:state', 'terraform-state', 'fact:df13121:state', $3, $3,
		 ('{"address":"aws_instance.web","mode":"managed","type":"aws_instance","attributes":{"id":"i-df13121","arn":"`+producerDF13121ARN+`"}}')::jsonb),
		('fact:df13121:aws', $6, $7, 'aws_resource', `+fam("cloud_infra")+`, 'fact:df13121:aws', 'aws', 'fact:df13121:aws', $3, $3,
		 ('{"resource_type":"aws_instance","arn":"`+producerDF13121ARN+`"}')::jsonb),
		('fact:df13121:manifest', $8, $9, 'oci_registry.image_manifest', `+fam("kubernetes_runtime")+`, 'fact:df13121:manifest', 'oci_registry', 'fact:df13121:manifest', $3, $3,
		 ('{"repository_id":"example/app","digest":"`+producerDF13121Digest+`"}')::jsonb),
		('fact:df13121:pod', $10, $11, 'kubernetes_live.pod_template', `+fam("kubernetes_runtime")+`, 'fact:df13121:pod', 'kubernetes', 'fact:df13121:pod', $3, $3,
		 ('{"object_id":"pod-13121","image_refs":["example/app@`+producerDF13121Digest+`"]}')::jsonb),
		('fact:df13121:manifest-removed-prev', $8, $12, 'oci_registry.image_manifest', `+fam("kubernetes_runtime")+`, 'fact:df13121:removed', 'oci_registry', 'fact:df13121:manifest-removed-prev', $3, $3,
		 ('{"repository_id":"example/app","digest":"`+producerDF13121Removed+`"}')::jsonb)`,
		producerDF13121GitScope, producerDF13121GitGen, now,
		producerDF13121StateScope, producerDF13121StateGen,
		producerDF13121AWSScope, producerDF13121AWSGen,
		producerDF13121OCIScope, producerDF13121OCINewGen,
		producerDF13121K8sScope, producerDF13121K8sGen,
		producerDF13121OCIOldGen)
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system,
		 source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES
		('fact:df13121:manifest-removed', $1, $2, 'oci_registry.image_manifest', `+fam("kubernetes_runtime")+`, 'fact:df13121:removed', 'oci_registry', 'fact:df13121:manifest-removed', $3, $3, TRUE, '{}'::jsonb)`,
		producerDF13121OCIScope, producerDF13121OCINewGen, now)
	exec(`INSERT INTO fact_work_items
		(work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
		VALUES
		('df13121-drift/aws_cloud_runtime_drift', $1, $2, 'reducer', 'aws_cloud_runtime_drift', 'succeeded', $3, $3),
		('df13121-oci/kubernetes_correlation_materialization', $4, $5, 'reducer', 'kubernetes_correlation_materialization', 'succeeded', $3, $3)`,
		producerDF13121AWSScope, producerDF13121AWSGen, now.Add(-time.Hour),
		producerDF13121K8sScope, producerDF13121K8sGen)
	if nullFamilies {
		return
	}
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system,
		 source_fact_key, observed_at, ingested_at, payload)
		SELECT 'fact:df13121:decoy:' || g, $2, $3, 'terraform_state_resource', 'cloud_infra',
		 'fact:df13121:decoy:' || g, 'terraform-state', 'fact:df13121:decoy:' || g, $1, $1,
		 ('{"address":"aws_iam_role.decoy' || g || '","mode":"managed","type":"aws_iam_role","attributes":{"id":"decoy-id-' || g || '","arn":"arn:aws:iam::111122223333:role/decoy-' || g || '"}}')::jsonb
		FROM generate_series(1, 5000) AS g`, now, producerDF13121StateScope, producerDF13121StateGen)
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system,
		 source_fact_key, observed_at, ingested_at, payload)
		VALUES
		('fact:df13121:doc', $1, $2, 'documentation_document', 'documentation', 'fact:df13121:doc', 'docs', 'fact:df13121:doc', $3, $3, '{}'::jsonb),
		('fact:df13121:rbac', $1, $2, 'k8s_rbac_role', 'identity_secrets', 'fact:df13121:rbac', 'kubernetes', 'fact:df13121:rbac', $3, $3, '{}'::jsonb),
		('fact:df13121:sbom', $1, $2, 'sbom.document', 'supply_chain', 'fact:df13121:sbom', 'sbom', 'fact:df13121:sbom', $3, $3, '{}'::jsonb),
		('fact:df13121:incident', $1, $2, 'incident.record', 'operations', 'fact:df13121:incident', 'ops', 'fact:df13121:incident', $3, $3, '{}'::jsonb),
		('fact:df13121:derived', $1, $2, 'reducer_aws_cloud_runtime_drift_finding', 'reducer_derived', 'fact:df13121:derived', 'reducer', 'fact:df13121:derived', $3, $3, '{}'::jsonb)`,
		producerDF13121AWSScope, producerDF13121AWSGen, now)
}

// explainProducerDF13121 runs query under EXPLAIN (ANALYZE, BUFFERS) and
// returns the plan text.
func explainProducerDF13121(t *testing.T, ctx context.Context, db *sql.DB, name, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN %s: %v", name, err)
	}
	var b strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan %s: %v", name, err)
		}
		b.WriteString(line + "\n")
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("rows %s: %v", name, err)
	}
	return b.String()
}

// resolveProducerDF13121IndexChild returns the leaf child index name of a
// partitioned parent index on one leaf table, through pg_inherits.
func resolveProducerDF13121IndexChild(t *testing.T, ctx context.Context, db *sql.DB, parent, leaf string) string {
	t.Helper()
	var child string
	err := db.QueryRowContext(ctx, `
SELECT child.relname
FROM pg_inherits
JOIN pg_class AS parent ON parent.oid = pg_inherits.inhparent
JOIN pg_class AS child ON child.oid = pg_inherits.inhrelid
JOIN pg_index AS idx ON idx.indexrelid = child.oid
JOIN pg_class AS tbl ON tbl.oid = idx.indrelid
WHERE parent.relname = $1 AND tbl.relname = $2`, parent, leaf).Scan(&child)
	if err != nil {
		t.Fatalf("resolve %s child on %s: %v", parent, leaf, err)
	}
	return child
}

// verifyProducerDF13121NullRows proves the pre-524 contract on the nullable
// shape: every NULL-domain_family evidence row is still matched by the owed
// probes, the evidence probe (including its tombstone arm over a removed key
// with a live predecessor), and the reopen listings, chained the way the
// production settle chains them (owed keys first, then listings against
// those keys).
func verifyProducerDF13121NullRows(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	store := SQLDB{DB: db}
	owedAt := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)
	kinds, err := listProducerOwedConfigKinds(ctx, store, producerDF13121GitScope, producerDF13121GitGen)
	if err != nil {
		t.Fatalf("list owed config kinds: %v", err)
	}
	if len(kinds) != 1 || kinds[0] != "s3" {
		t.Fatalf("owed config kinds = %v, want [s3]", kinds)
	}
	arns, err := listProducerOwedDriftARNs(ctx, store, producerDF13121StateScope, producerDF13121StateGen)
	if err != nil {
		t.Fatalf("list owed drift ARNs: %v", err)
	}
	if len(arns) != 1 || arns[0] != producerDF13121ARN {
		t.Fatalf("owed drift ARNs = %v, want [%s]", arns, producerDF13121ARN)
	}
	keys, err := listProducerOwedOCIKeys(ctx, store, producerDF13121OCIScope, producerDF13121OCINewGen)
	if err != nil {
		t.Fatalf("list owed OCI keys: %v", err)
	}
	wantDigests := map[string]struct{}{producerDF13121Digest: {}, producerDF13121Removed: {}}
	if len(keys.digests) != len(wantDigests) {
		t.Fatalf("owed OCI digests = %v, want live + removed", keys.digests)
	}
	for _, digest := range keys.digests {
		if _, ok := wantDigests[digest]; !ok {
			t.Fatalf("owed OCI digests = %v, want live + removed", keys.digests)
		}
	}
	carries, err := GenerationCarriesProducerEvidence(ctx, store, producerDF13121OCIScope, producerDF13121OCINewGen)
	if err != nil {
		t.Fatalf("probe producer evidence: %v", err)
	}
	if !carries {
		t.Fatalf("probe producer evidence = false, want true (live + tombstoned NULL-family rows)")
	}
	var unfiltered bool
	if err := db.QueryRowContext(ctx, producerEvidenceExistsUnprefilteredQuery, producerDF13121OCIScope, producerDF13121OCINewGen).Scan(&unfiltered); err != nil {
		t.Fatalf("probe producer evidence unprefiltered: %v", err)
	}
	if unfiltered != carries {
		t.Fatalf("probe disagreement: prefiltered=%v unprefiltered=%v", carries, unfiltered)
	}
	driftIDs, err := listProducerDependentItemIDs(ctx, store, listProducerDependentDriftItemsQuery,
		"aws_cloud_runtime_drift", owedAt, arns)
	if err != nil {
		t.Fatalf("list drift dependents: %v", err)
	}
	if len(driftIDs) != 1 || driftIDs[0] != "df13121-drift/aws_cloud_runtime_drift" {
		t.Fatalf("drift dependents = %v, want [df13121-drift/aws_cloud_runtime_drift]", driftIDs)
	}
	configIDs, err := listProducerDependentItemIDs(ctx, store, listProducerDependentDriftItemsByConfigQuery,
		"aws_cloud_runtime_drift", owedAt, kinds)
	if err != nil {
		t.Fatalf("list config dependents: %v", err)
	}
	if len(configIDs) != 1 || configIDs[0] != "df13121-drift/aws_cloud_runtime_drift" {
		t.Fatalf("config dependents = %v, want [df13121-drift/aws_cloud_runtime_drift]", configIDs)
	}
	ociIDs, err := listProducerDependentItemIDs(ctx, store, listProducerDependentOCIItemsQuery,
		"kubernetes_correlation_materialization", owedAt, keys.digests, keys.pairRepos, keys.pairTags)
	if err != nil {
		t.Fatalf("list OCI dependents: %v", err)
	}
	if len(ociIDs) != 1 || ociIDs[0] != "df13121-oci/kubernetes_correlation_materialization" {
		t.Fatalf("OCI dependents = %v, want [df13121-oci/kubernetes_correlation_materialization]", ociIDs)
	}
	// Isolate producerTombstoneEvidenceArmSQL by deleting the co-located live
	// manifest so SELECT EXISTS cannot short-circuit on the live arm and must
	// match the NULL-family predecessor row.
	if _, err := db.ExecContext(ctx, `DELETE FROM fact_records WHERE fact_id = 'fact:df13121:manifest'`); err != nil {
		t.Fatalf("delete live manifest for tombstone-only evidence check: %v", err)
	}
	tombstoneCarries, err := GenerationCarriesProducerEvidence(ctx, store, producerDF13121OCIScope, producerDF13121OCINewGen)
	if err != nil {
		t.Fatalf("probe tombstone-only producer evidence: %v", err)
	}
	if !tombstoneCarries {
		t.Fatalf("probe tombstone-only producer evidence = false, want true (tombstone + NULL-family predecessor)")
	}
	var tombstoneUnfiltered bool
	if err := db.QueryRowContext(ctx, producerEvidenceExistsUnprefilteredQuery, producerDF13121OCIScope, producerDF13121OCINewGen).Scan(&tombstoneUnfiltered); err != nil {
		t.Fatalf("probe tombstone-only producer evidence unprefiltered: %v", err)
	}
	if tombstoneUnfiltered != tombstoneCarries {
		t.Fatalf("tombstone-only probe disagreement: prefiltered=%v unprefiltered=%v", tombstoneCarries, tombstoneUnfiltered)
	}
}
