// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestProducerActivationDomainFamilyPruningAndNullVisibilityLive proves on live
// PostgreSQL 18 (Surface 2 of #13121, Refs #11231):
//  1. On a post-524 8-partition LIST-partitioned fact_records table
//     (domain_family NOT NULL) with leaf-local
//     fact_records_terraform_state_resource_arn_idx on fact_records_cloud_infra,
//     every producer-activation probe and scope_replay_floor reopen listing
//     prunes to its exact DomainFamilyForFactKind partition subset:
//     - producerOwedConfigKindsQuery -> fact_records_code only (1/8)
//     - producerOwedDriftARNsQuery -> fact_records_cloud_infra only (1/8)
//     - listProducerDependentDriftItemsQuery -> fact_records_cloud_infra only (1/8)
//     - listProducerDependentDriftItemsByConfigQuery -> fact_records_cloud_infra
//     only (1/8) AND seeks fact_records_terraform_state_resource_arn_idx
//     - producerOwedOCIKeysQuery -> subset of {cloud_infra, code,
//     kubernetes_runtime} (<=3/8, zero scans on the other 5 leaves)
//     - listProducerDependentOCIItemsQuery -> subset of {cloud_infra, code,
//     kubernetes_runtime} (<=3/8, zero scans on the other 5 leaves)
//     - producerEvidenceExistsQuery -> subset of {cloud_infra, code,
//     kubernetes_runtime} (<=3/8, zero scans on the other 5 leaves)
//  2. On a pre-524 unpartitioned schema with nullable domain_family, every
//     producer-activation probe and reopen listing still returns rows whose
//     domain_family IS NULL.
func TestProducerActivationDomainFamilyPruningAndNullVisibilityLive(t *testing.T) {
	assertAllEightFactRecordPartitionsMatchesCanonical(t)

	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13121 producer-activation domain_family live proof")
	}

	t.Run("post524_8_partition_pruning_and_arn_index", func(t *testing.T) {
		db := postgresproof.OpenIsolatedSchema(t, dsn, "prod_act_df_part", setupProducerActivationPartitionedSchema)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		t.Cleanup(cancel)
		verifyProducerActivationPartitionPruningLive(t, ctx, db)
	})

	t.Run("pre524_null_domain_family_visibility", func(t *testing.T) {
		db := postgresproof.OpenIsolatedSchema(t, dsn, "prod_act_df_null", setupProducerActivationUnpartitionedNullableSchema)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		t.Cleanup(cancel)
		verifyProducerActivationNullDomainFamilyVisibilityLive(t, ctx, db)
	})
}

func setupProducerActivationCommonTablesSQL() []string {
	return []string{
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
		`CREATE INDEX scope_generations_scope_latest_lookup_idx ON scope_generations (scope_id, ingested_at DESC, generation_id DESC)`,
		`CREATE TABLE fact_work_items (
			work_item_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
			stage TEXT NOT NULL, domain TEXT NOT NULL, status TEXT NOT NULL,
			attempt_count INTEGER NOT NULL DEFAULT 0,
			reopened_at TIMESTAMPTZ NULL,
			created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL
		)`,
		`CREATE INDEX fact_work_items_reopen_lookup_idx ON fact_work_items (stage, domain, status, updated_at ASC, work_item_id ASC)`,
	}
}

func baselineARNIndexSQLForTest() (string, error) {
	const marker = "CREATE INDEX IF NOT EXISTS fact_records_terraform_state_resource_arn_idx "
	for _, line := range strings.Split(baselineSQLForTest(), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, marker) {
			return strings.ReplaceAll(trimmed, "CREATE INDEX CONCURRENTLY ", "CREATE INDEX "), nil
		}
	}
	return "", fmt.Errorf("missing %q in v1 baseline SQL", marker)
}

func setupProducerActivationPartitionedSchema(ctx context.Context, db *sql.DB) error {
	ddl := append(setupProducerActivationCommonTablesSQL(),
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
	)
	for _, family := range allEightFactRecordPartitions {
		ddl = append(ddl, fmt.Sprintf(`CREATE TABLE fact_records_%s PARTITION OF fact_records FOR VALUES IN ('%s')`, family, family))
	}
	arnIdxSQL, err := baselineARNIndexSQLForTest()
	if err != nil {
		return err
	}
	arnIdxSQL = strings.ReplaceAll(arnIdxSQL, "ON fact_records ", "ON fact_records_cloud_infra ")
	ddl = append(ddl,
		`CREATE INDEX fact_records_scope_generation_idx ON fact_records (scope_id, generation_id, fact_kind, observed_at DESC)`,
		arnIdxSQL,
	)
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply partitioned producer-activation DDL %q: %w", stmt, err)
		}
	}
	return nil
}

func setupProducerActivationUnpartitionedNullableSchema(ctx context.Context, db *sql.DB) error {
	arnIdxSQL, err := baselineARNIndexSQLForTest()
	if err != nil {
		return err
	}
	arnIdxSQL = strings.ReplaceAll(arnIdxSQL, "ON fact_records_cloud_infra ", "ON fact_records ")
	ddl := append(setupProducerActivationCommonTablesSQL(),
		`CREATE TABLE fact_records (
			fact_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
			fact_kind TEXT NOT NULL, domain_family TEXT NULL, stable_fact_key TEXT NOT NULL,
			schema_version TEXT NOT NULL DEFAULT '0.0.0', collector_kind TEXT NOT NULL DEFAULT 'unknown',
			fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'unknown',
			source_system TEXT NOT NULL, source_fact_key TEXT NOT NULL,
			source_uri TEXT NULL, source_record_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE INDEX fact_records_scope_generation_idx ON fact_records (scope_id, generation_id, fact_kind, observed_at DESC)`,
		arnIdxSQL,
	)
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply unpartitioned nullable producer-activation DDL %q: %w", stmt, err)
		}
	}
	return nil
}

func producerActivationExplainPlan(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN error: %v\nquery:\n%s", err, query)
	}
	defer func() { _ = rows.Close() }()
	var b strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN row: %v", err)
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN rows: %v", err)
	}
	return b.String()
}

func referencedFactRecordPartitions(plan string) []string {
	var found []string
	for _, fam := range allEightFactRecordPartitions {
		if strings.Contains(plan, "fact_records_"+fam) {
			found = append(found, fam)
		}
	}
	slices.Sort(found)
	return found
}

func verifyProducerActivationPartitionPruningLive(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	now := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)
	owedAt := now.Add(5 * time.Minute)
	const (
		matchedARN    = "arn:aws:ec2:us-east-1:111122223333:instance/i-13121-matched"
		digestLive    = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		digestRemoved = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)

	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed statement failed: %v\n%s", err, stmt)
		}
	}

	seedScope := func(scopeID, kind, source, collector, activeGen string) {
		exec(`INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
			 observed_at, ingested_at, status, active_generation_id)
			VALUES ($1, $2, $3, $1, $4, $1, $5, $5, 'active', NULL)`,
			scopeID, kind, source, collector, now)
		if activeGen != "" {
			exec(`INSERT INTO scope_generations
				(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
				VALUES ($1, $2, 'sync', $3, $3, 'active', $3)`,
				activeGen, scopeID, now)
			exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, activeGen)
		}
	}

	// 1. Config producer scope (git file with terraform_backends)
	seedScope("git:13121-cfg", "repository", "git", "git", "gen:13121-cfg")
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		VALUES ('f:cfg:backend', 'git:13121-cfg', 'gen:13121-cfg', 'file', 'code', 'file:backend.tf', 'git', 'file:backend.tf', $1, $1,
		        '{"repo_id":"iac","relative_path":"backend.tf","parsed_file_data":{"terraform_backends":[{"backend_kind":"s3"}]}}'::jsonb)`, now)

	// 2. Active state_snapshot scope holding matchedARN + 3000 decoy terraform_state_resource rows so the planner chooses the ARN partial index
	seedScope("state_snapshot:s3:13121", "state_snapshot", "terraform_state", "terraform_state", "gen:13121-state")
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		VALUES ('f:state:matched', 'state_snapshot:s3:13121', 'gen:13121-state', 'terraform_state_resource', 'cloud_infra', 'tsr:matched', 'terraform_state', 'tsr:matched', $1, $1, $2::jsonb)`,
		now, fmt.Sprintf(`{"address":"aws_instance.app","attributes":{"arn":%q}}`, matchedARN))
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		SELECT 'f:state:decoy:' || g, 'state_snapshot:s3:13121', 'gen:13121-state', 'terraform_state_resource', 'cloud_infra',
		       'tsr:decoy:' || g, 'terraform_state', 'tsr:decoy:' || g, $1, $1,
		       jsonb_build_object('address', 'aws_instance.decoy_' || g, 'attributes', jsonb_build_object('arn', 'arn:aws:ec2:us-east-1:111122223333:instance/i-decoy-' || g))
		FROM generate_series(1, 3000) AS g`, now)

	// 3. AWS consumer scope with aws_resource holding matchedARN and succeeded drift work item
	seedScope("aws:111122223333:us-east-1:ec2", "aws_cloud", "aws", "aws", "gen:13121-aws")
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		VALUES ('f:aws:matched', 'aws:111122223333:us-east-1:ec2', 'gen:13121-aws', 'aws_resource', 'cloud_infra', 'aws:matched', 'aws', 'aws:matched', $1, $1, $2::jsonb)`,
		now, fmt.Sprintf(`{"arn":%q}`, matchedARN))
	exec(`INSERT INTO fact_work_items
		(work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, created_at, updated_at)
		VALUES ('work:13121:aws-drift', 'aws:111122223333:us-east-1:ec2', 'gen:13121-aws', 'reducer', 'aws_cloud_runtime_drift', 'succeeded', 1, $1, $1)`, now)

	// 4. OCI producer scope with an older generation (live digestRemoved) and current generation (live digestLive + tombstoned digestRemoved)
	seedScope("oci:13121-prod", "container_registry_repository", "oci_registry", "oci_registry", "gen:13121-oci-new")
	exec(`INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		VALUES ('gen:13121-oci-old', 'oci:13121-prod', 'sync', $1, $1, 'superseded', $1)`, now.Add(-time.Hour))
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES
		  ('f:oci:old', 'oci:13121-prod', 'gen:13121-oci-old', 'oci_registry.image_manifest', 'kubernetes_runtime', 'oci:removed', 'oci_registry', 'oci:removed', $1, $1, FALSE, $3::jsonb),
		  ('f:oci:tomb', 'oci:13121-prod', 'gen:13121-oci-new', 'oci_registry.image_manifest', 'kubernetes_runtime', 'oci:removed', 'oci_registry', 'oci:removed', $2, $2, TRUE, '{}'::jsonb),
		  ('f:oci:live', 'oci:13121-prod', 'gen:13121-oci-new', 'oci_registry.image_manifest', 'kubernetes_runtime', 'oci:live', 'oci_registry', 'oci:live', $2, $2, FALSE, $4::jsonb)`,
		now.Add(-time.Hour), now,
		fmt.Sprintf(`{"repository_id":"example/app","digest":%q}`, digestRemoved),
		fmt.Sprintf(`{"repository_id":"example/app","digest":%q}`, digestLive))

	// 5. K8s consumer scope referencing digestLive with succeeded work item
	seedScope("k8s:13121-cluster", "cluster", "kubernetes", "kubernetes_live", "gen:13121-k8s")
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		VALUES ('f:k8s:pod', 'k8s:13121-cluster', 'gen:13121-k8s', 'kubernetes_live.pod_template', 'kubernetes_runtime', 'pod:1', 'kubernetes', 'pod:1', $1, $1, $2::jsonb)`,
		now, fmt.Sprintf(`{"image_refs":[%q],"containers":[{"image":%q,"resolved_image_digest":%q}]}`,
			"example/app@"+digestLive, "example/app@"+digestLive, "example/app@"+digestLive))
	exec(`INSERT INTO fact_work_items
		(work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, created_at, updated_at)
		VALUES ('work:13121:k8s-corr', 'k8s:13121-cluster', 'gen:13121-k8s', 'reducer', 'kubernetes_correlation_materialization', 'succeeded', 1, $1, $1)`, now)

	// 6. Decoy rows in ALL 5 non-producer partitions so any unpruned scan shows up clearly in EXPLAIN (ANALYZE, BUFFERS)
	seedScope("decoy:other-partitions", "repository", "test", "test", "gen:13121-decoy")
	for _, decoy := range []struct {
		kind, family string
	}{
		{"documentation_document", "documentation"},
		{"vault_acl_policy", "identity_secrets"},
		{"vulnerability.cve", "supply_chain"},
		{"incident.record", "operations"},
		{"reducer_aws_cloud_runtime_drift_finding", "reducer_derived"},
	} {
		exec(`INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
			SELECT 'f:decoy:' || $1 || ':' || g, 'decoy:other-partitions', 'gen:13121-decoy', $2, $1,
			       'decoy:' || $1 || ':' || g, 'test', 'decoy:' || $1 || ':' || g, $3, $3, '{"decoy":true}'::jsonb
			FROM generate_series(1, 200) AS g`, decoy.family, decoy.kind, now)
	}
	exec(`ANALYZE`)

	// Functional assertions on every query
	cfgKinds, err := listProducerOwedConfigKinds(ctx, SQLDB{DB: db}, "git:13121-cfg", "gen:13121-cfg")
	if err != nil || !slices.Equal(cfgKinds, []string{"s3"}) {
		t.Fatalf("listProducerOwedConfigKinds = %v err=%v, want [s3]", cfgKinds, err)
	}
	driftARNs, err := listProducerOwedDriftARNs(ctx, SQLDB{DB: db}, "state_snapshot:s3:13121", "gen:13121-state")
	if err != nil || !slices.Contains(driftARNs, matchedARN) {
		t.Fatalf("listProducerOwedDriftARNs count=%d err=%v, want to contain %s", len(driftARNs), err, matchedARN)
	}
	driftIDs, err := listProducerDependentItemIDs(ctx, SQLDB{DB: db}, listProducerDependentDriftItemsQuery,
		"aws_cloud_runtime_drift", owedAt, []string{matchedARN})
	if err != nil || !slices.Equal(driftIDs, []string{"work:13121:aws-drift"}) {
		t.Fatalf("listProducerDependentDriftItemsQuery = %v err=%v, want [work:13121:aws-drift]", driftIDs, err)
	}
	cfgDriftIDs, err := listProducerDependentItemIDs(ctx, SQLDB{DB: db}, listProducerDependentDriftItemsByConfigQuery,
		"aws_cloud_runtime_drift", owedAt, []string{"s3"})
	if err != nil || !slices.Equal(cfgDriftIDs, []string{"work:13121:aws-drift"}) {
		t.Fatalf("listProducerDependentDriftItemsByConfigQuery = %v err=%v, want [work:13121:aws-drift]", cfgDriftIDs, err)
	}
	ociKeys, err := listProducerOwedOCIKeys(ctx, SQLDB{DB: db}, "oci:13121-prod", "gen:13121-oci-new")
	if err != nil || !slices.Contains(ociKeys.digests, digestLive) || !slices.Contains(ociKeys.digests, digestRemoved) {
		t.Fatalf("listProducerOwedOCIKeys = %+v err=%v, want both live and removed digests", ociKeys, err)
	}
	ociIDs, err := listProducerDependentItemIDs(ctx, SQLDB{DB: db}, listProducerDependentOCIItemsQuery,
		"kubernetes_correlation_materialization", owedAt, ociKeys.digests, ociKeys.pairRepos, ociKeys.pairTags)
	if err != nil || !slices.Equal(ociIDs, []string{"work:13121:k8s-corr"}) {
		t.Fatalf("listProducerDependentOCIItemsQuery = %v err=%v, want [work:13121:k8s-corr]", ociIDs, err)
	}
	for _, probeCase := range []struct {
		scope, gen string
		want       bool
	}{
		{"oci:13121-prod", "gen:13121-oci-new", true},
		{"state_snapshot:s3:13121", "gen:13121-state", true},
		{"git:13121-cfg", "gen:13121-cfg", true},
		{"decoy:other-partitions", "gen:13121-decoy", false},
	} {
		got, err := GenerationCarriesProducerEvidence(ctx, SQLDB{DB: db}, probeCase.scope, probeCase.gen)
		if err != nil || got != probeCase.want {
			t.Fatalf("GenerationCarriesProducerEvidence(%s, %s) = %v err=%v, want %v",
				probeCase.scope, probeCase.gen, got, err, probeCase.want)
		}
	}

	// EXPLAIN (ANALYZE, BUFFERS) partition-pruning and index-usage assertions
	threeFamilies := []string{"cloud_infra", "code", "kubernetes_runtime"}
	for _, tc := range []struct {
		name           string
		query          string
		args           []any
		allowedLeaves  []string
		requiredLeaves []string
		wantSubstrings []string
	}{
		{
			name:           "producerOwedConfigKindsQuery",
			query:          producerOwedConfigKindsQuery,
			args:           []any{"git:13121-cfg", "gen:13121-cfg"},
			allowedLeaves:  []string{"code"},
			requiredLeaves: []string{"code"},
		},
		{
			name:           "producerOwedDriftARNsQuery",
			query:          producerOwedDriftARNsQuery,
			args:           []any{"state_snapshot:s3:13121", "gen:13121-state"},
			allowedLeaves:  []string{"cloud_infra"},
			requiredLeaves: []string{"cloud_infra"},
		},
		{
			name:           "listProducerDependentDriftItemsQuery",
			query:          listProducerDependentDriftItemsQuery,
			args:           []any{"aws_cloud_runtime_drift", owedAt, []string{matchedARN}},
			allowedLeaves:  []string{"cloud_infra"},
			requiredLeaves: []string{"cloud_infra"},
		},
		{
			name:           "listProducerDependentDriftItemsByConfigQuery",
			query:          listProducerDependentDriftItemsByConfigQuery,
			args:           []any{"aws_cloud_runtime_drift", owedAt, []string{"s3"}},
			allowedLeaves:  []string{"cloud_infra"},
			requiredLeaves: []string{"cloud_infra"},
			wantSubstrings: []string{"fact_records_terraform_state_resource_arn_idx"},
		},
		{
			name:          "producerOwedOCIKeysQuery",
			query:         producerOwedOCIKeysQuery,
			args:          []any{"oci:13121-prod", "gen:13121-oci-new"},
			allowedLeaves: threeFamilies,
		},
		{
			name:          "listProducerDependentOCIItemsQuery",
			query:         listProducerDependentOCIItemsQuery,
			args:          []any{"kubernetes_correlation_materialization", owedAt, ociKeys.digests, ociKeys.pairRepos, ociKeys.pairTags},
			allowedLeaves: threeFamilies,
		},
		{
			name:          "producerEvidenceExistsQuery",
			query:         producerEvidenceExistsQuery,
			args:          []any{"decoy:other-partitions", "gen:13121-decoy"},
			allowedLeaves: threeFamilies,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := producerActivationExplainPlan(t, ctx, db, tc.query, tc.args...)
			gotLeaves := referencedFactRecordPartitions(plan)
			t.Logf("%s referenced %d/8 partitions %v:\n%s", tc.name, len(gotLeaves), gotLeaves, plan)
			for _, req := range tc.requiredLeaves {
				if !slices.Contains(gotLeaves, req) {
					t.Errorf("%s plan missing required partition fact_records_%s (got %v):\n%s", tc.name, req, gotLeaves, plan)
				}
			}
			for _, leaf := range gotLeaves {
				if !slices.Contains(tc.allowedLeaves, leaf) {
					t.Errorf("%s plan scanned disallowed partition fact_records_%s (allowed %v, got %v):\n%s",
						tc.name, leaf, tc.allowedLeaves, gotLeaves, plan)
				}
			}
			for _, sub := range tc.wantSubstrings {
				if !strings.Contains(plan, sub) {
					t.Errorf("%s plan missing expected index/fragment %q:\n%s", tc.name, sub, plan)
				}
			}
		})
	}
}

func verifyProducerActivationNullDomainFamilyVisibilityLive(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	now := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)
	owedAt := now.Add(5 * time.Minute)
	const (
		matchedARN    = "arn:aws:ec2:us-east-1:111122223333:instance/i-13121-null"
		digestLive    = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
		digestRemoved = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	)

	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed nullable statement failed: %v\n%s", err, stmt)
		}
	}
	seedScope := func(scopeID, kind, source, collector, activeGen string) {
		exec(`INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
			 observed_at, ingested_at, status, active_generation_id)
			VALUES ($1, $2, $3, $1, $4, $1, $5, $5, 'active', NULL)`,
			scopeID, kind, source, collector, now)
		exec(`INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
			VALUES ($1, $2, 'sync', $3, $3, 'active', $3)`,
			activeGen, scopeID, now)
		exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, activeGen)
	}

	// All fact_records rows deliberately carry domain_family = NULL (pre-524 unbackfilled state).
	seedScope("git:null-cfg", "repository", "git", "git", "gen:null-cfg")
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		VALUES ('f:null:cfg', 'git:null-cfg', 'gen:null-cfg', 'file', NULL, 'file:backend.tf', 'git', 'file:backend.tf', $1, $1,
		        '{"repo_id":"iac","relative_path":"backend.tf","parsed_file_data":{"terraform_backends":[{"backend_kind":"s3"}]}}'::jsonb)`, now)

	seedScope("state_snapshot:s3:null", "state_snapshot", "terraform_state", "terraform_state", "gen:null-state")
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		VALUES ('f:null:state', 'state_snapshot:s3:null', 'gen:null-state', 'terraform_state_resource', NULL, 'tsr:null', 'terraform_state', 'tsr:null', $1, $1, $2::jsonb)`,
		now, fmt.Sprintf(`{"address":"aws_instance.null","attributes":{"arn":%q}}`, matchedARN))

	seedScope("aws:111122223333:us-east-1:null", "aws_cloud", "aws", "aws", "gen:null-aws")
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		VALUES ('f:null:aws', 'aws:111122223333:us-east-1:null', 'gen:null-aws', 'aws_resource', NULL, 'aws:null', 'aws', 'aws:null', $1, $1, $2::jsonb)`,
		now, fmt.Sprintf(`{"arn":%q}`, matchedARN))
	exec(`INSERT INTO fact_work_items
		(work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, created_at, updated_at)
		VALUES ('work:null:aws-drift', 'aws:111122223333:us-east-1:null', 'gen:null-aws', 'reducer', 'aws_cloud_runtime_drift', 'succeeded', 1, $1, $1)`, now)

	seedScope("oci:null-prod", "container_registry_repository", "oci_registry", "oci_registry", "gen:null-oci-new")
	exec(`INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		VALUES ('gen:null-oci-old', 'oci:null-prod', 'sync', $1, $1, 'superseded', $1)`, now.Add(-time.Hour))
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES
		  ('f:null:oci:old', 'oci:null-prod', 'gen:null-oci-old', 'oci_registry.image_manifest', NULL, 'oci:null-removed', 'oci_registry', 'oci:null-removed', $1, $1, FALSE, $3::jsonb),
		  ('f:null:oci:tomb', 'oci:null-prod', 'gen:null-oci-new', 'oci_registry.image_manifest', NULL, 'oci:null-removed', 'oci_registry', 'oci:null-removed', $2, $2, TRUE, '{}'::jsonb),
		  ('f:null:oci:live', 'oci:null-prod', 'gen:null-oci-new', 'oci_registry.image_manifest', NULL, 'oci:null-live', 'oci_registry', 'oci:null-live', $2, $2, FALSE, $4::jsonb)`,
		now.Add(-time.Hour), now,
		fmt.Sprintf(`{"repository_id":"example/null","digest":%q}`, digestRemoved),
		fmt.Sprintf(`{"repository_id":"example/null","digest":%q}`, digestLive))

	seedScope("k8s:null-cluster", "cluster", "kubernetes", "kubernetes_live", "gen:null-k8s")
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		VALUES ('f:null:pod', 'k8s:null-cluster', 'gen:null-k8s', 'kubernetes_live.pod_template', NULL, 'pod:null', 'kubernetes', 'pod:null', $1, $1, $2::jsonb)`,
		now, fmt.Sprintf(`{"image_refs":[%q],"containers":[{"image":%q,"resolved_image_digest":%q}]}`,
			"example/null@"+digestLive, "example/null@"+digestLive, "example/null@"+digestLive))
	exec(`INSERT INTO fact_work_items
		(work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, created_at, updated_at)
		VALUES ('work:null:k8s-corr', 'k8s:null-cluster', 'gen:null-k8s', 'reducer', 'kubernetes_correlation_materialization', 'succeeded', 1, $1, $1)`, now)

	cfgKinds, err := listProducerOwedConfigKinds(ctx, SQLDB{DB: db}, "git:null-cfg", "gen:null-cfg")
	if err != nil || !slices.Equal(cfgKinds, []string{"s3"}) {
		t.Fatalf("NULL domain_family listProducerOwedConfigKinds = %v err=%v, want [s3]", cfgKinds, err)
	}
	driftARNs, err := listProducerOwedDriftARNs(ctx, SQLDB{DB: db}, "state_snapshot:s3:null", "gen:null-state")
	if err != nil || !slices.Equal(driftARNs, []string{matchedARN}) {
		t.Fatalf("NULL domain_family listProducerOwedDriftARNs = %v err=%v, want [%s]", driftARNs, err, matchedARN)
	}
	driftIDs, err := listProducerDependentItemIDs(ctx, SQLDB{DB: db}, listProducerDependentDriftItemsQuery,
		"aws_cloud_runtime_drift", owedAt, driftARNs)
	if err != nil || !slices.Equal(driftIDs, []string{"work:null:aws-drift"}) {
		t.Fatalf("NULL domain_family listProducerDependentDriftItemsQuery = %v err=%v, want [work:null:aws-drift]", driftIDs, err)
	}
	cfgDriftIDs, err := listProducerDependentItemIDs(ctx, SQLDB{DB: db}, listProducerDependentDriftItemsByConfigQuery,
		"aws_cloud_runtime_drift", owedAt, cfgKinds)
	if err != nil || !slices.Equal(cfgDriftIDs, []string{"work:null:aws-drift"}) {
		t.Fatalf("NULL domain_family listProducerDependentDriftItemsByConfigQuery = %v err=%v, want [work:null:aws-drift]", cfgDriftIDs, err)
	}
	ociKeys, err := listProducerOwedOCIKeys(ctx, SQLDB{DB: db}, "oci:null-prod", "gen:null-oci-new")
	if err != nil || !slices.Contains(ociKeys.digests, digestLive) || !slices.Contains(ociKeys.digests, digestRemoved) {
		t.Fatalf("NULL domain_family listProducerOwedOCIKeys = %+v err=%v, want live+removed digests", ociKeys, err)
	}
	ociIDs, err := listProducerDependentItemIDs(ctx, SQLDB{DB: db}, listProducerDependentOCIItemsQuery,
		"kubernetes_correlation_materialization", owedAt, ociKeys.digests, ociKeys.pairRepos, ociKeys.pairTags)
	if err != nil || !slices.Equal(ociIDs, []string{"work:null:k8s-corr"}) {
		t.Fatalf("NULL domain_family listProducerDependentOCIItemsQuery = %v err=%v, want [work:null:k8s-corr]", ociIDs, err)
	}
	for _, probeCase := range []struct {
		scope, gen string
	}{
		{"git:null-cfg", "gen:null-cfg"},
		{"state_snapshot:s3:null", "gen:null-state"},
		{"oci:null-prod", "gen:null-oci-new"},
	} {
		got, err := GenerationCarriesProducerEvidence(ctx, SQLDB{DB: db}, probeCase.scope, probeCase.gen)
		if err != nil || !got {
			t.Fatalf("NULL domain_family GenerationCarriesProducerEvidence(%s, %s) = %v err=%v, want true",
				probeCase.scope, probeCase.gen, got, err)
		}
	}
}
