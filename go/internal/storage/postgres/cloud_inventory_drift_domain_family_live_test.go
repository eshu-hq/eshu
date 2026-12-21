// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestCloudInventoryAndAWSDriftDomainFamilyPruningLive proves #13121 Surface 3
// on live PostgreSQL 18:
//   - on the post-524 8-leaf LIST-partitioned fact_records schema (domain_family
//     NOT NULL, composite PK, leaf-local migration-180 ARN index on
//     fact_records_cloud_infra only), all four queries in
//     cloud_inventory_evidence_sql.go and aws_cloud_runtime_drift_evidence_sql.go
//     prune at plan time to fact_records_cloud_infra ONLY (1 of 8 partitions)
//     under both plan_cache_mode=auto and force_generic_plan, both ARN probes
//     seek fact_records_terraform_state_resource_arn_idx on
//     fact_records_cloud_infra with zero Seq Scans, and every query preserves
//     0/0 EXCEPT ALL row parity against its unpruned SQL twin;
//   - on a pre-524 unpartitioned nullable fact_records schema, all four queries
//     and their Go loaders return active rows whose domain_family IS NULL
//     alongside populated cloud_infra rows, while excluding non-matching
//     non-NULL families.
func TestCloudInventoryAndAWSDriftDomainFamilyPruningLive(t *testing.T) {
	assertAllEightFactRecordPartitionsMatchesCanonical(t)

	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13121 Surface 3 domain_family pruning live proof")
	}

	t.Run("post524_8partition_explain_and_arn_index", func(t *testing.T) {
		db := postgresproof.OpenIsolatedSchema(t, dsn, "ci_drift_df_part", setupCloudInventoryDriftPartitionedSchema)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		t.Cleanup(cancel)
		assertEightLeafPartitionedFactRecords(t, ctx, db)
		seed := seedCloudInventoryDriftPartitionedCorpus(t, ctx, db)
		verifyCloudInventoryDriftPartitionPlansAndParity(t, ctx, db, seed)
	})

	t.Run("pre524_null_domain_family_visibility", func(t *testing.T) {
		db := postgresproof.OpenIsolatedSchema(t, dsn, "ci_drift_df_null", setupCloudInventoryDriftNullableSchema)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		t.Cleanup(cancel)
		verifyCloudInventoryDriftNullDomainFamilyVisibility(t, ctx, db)
	})
}

var baseCloudInventoryDriftScopeDDL = []string{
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
}

func readMigration180ARNIndexSQL() (string, error) {
	raw, err := os.ReadFile(filepath.Join("migrations", "180_fact_records_terraform_state_resource_arn_idx.sql"))
	if err != nil {
		return "", fmt.Errorf("read migration 180: %w", err)
	}
	return strings.ReplaceAll(string(raw), "CREATE INDEX CONCURRENTLY IF NOT EXISTS ", "CREATE INDEX IF NOT EXISTS "), nil
}

func setupCloudInventoryDriftPartitionedSchema(ctx context.Context, db *sql.DB) error {
	arnIdxSQL, err := readMigration180ARNIndexSQL()
	if err != nil {
		return err
	}
	// Post-524 migration 524 routes kind-partial indexes to only their matching
	// domain_family leaf (fact_records_cloud_infra for terraform_state_resource),
	// keeping the exact index name on the leaf so non-cloud_infra partitions
	// carry NO ARN index.
	leafARNIdxSQL := strings.ReplaceAll(arnIdxSQL, "ON fact_records (", "ON fact_records_cloud_infra (")

	ddl := append(slices.Clone(baseCloudInventoryDriftScopeDDL),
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
		ddl = append(ddl, fmt.Sprintf(
			`CREATE TABLE fact_records_%s PARTITION OF fact_records FOR VALUES IN ('%s')`, family, family))
	}
	ddl = append(ddl,
		`CREATE INDEX fact_records_scope_generation_idx ON fact_records (scope_id, generation_id, fact_kind, observed_at DESC)`,
		leafARNIdxSQL,
	)
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply partitioned DDL %q: %w", stmt, err)
		}
	}
	return nil
}

type cloudInventoryDriftSeed struct {
	cloudScopeID string
	cloudGenID   string
	awsScopeID   string
	awsGenID     string
	stateScopeID string
	stateGenID   string
	arnsJSON     string
}

func seedCloudInventoryDriftPartitionedCorpus(t *testing.T, ctx context.Context, db *sql.DB) cloudInventoryDriftSeed {
	t.Helper()
	now := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}

	s := cloudInventoryDriftSeed{
		cloudScopeID: "cloud:13121:acct-1",
		cloudGenID:   "gen:cloud:13121:active",
		awsScopeID:   "aws:111122223333:us-east-1:s3",
		awsGenID:     "gen:aws:13121:active",
		stateScopeID: "state_snapshot:s3:13121-state",
		stateGenID:   "gen:state:13121:active",
	}

	seedScope := func(scopeID, scopeKind, sourceSystem, genID string) {
		exec(`INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, active_generation_id, observed_at, ingested_at, status)
			VALUES ($1, $2, $3, $1, $3, $1, $4, $5, $5, 'active')`,
			scopeID, scopeKind, sourceSystem, genID, now)
		exec(`INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
			VALUES ($1, $2, 'snapshot', $3, $3, 'active', $3)`,
			genID, scopeID, now)
	}
	seedScope(s.cloudScopeID, "cloud", "aws", s.cloudGenID)
	seedScope(s.awsScopeID, "aws_account_region", "aws", s.awsGenID)
	seedScope(s.stateScopeID, "state_snapshot", "terraform_state", s.stateGenID)
	seedScope("scope:bg:13121", "repository", "synthetic", "gen:bg:13121")

	// Seed bulk decoy rows in ALL 8 partitions so any unpruned scan visibly
	// pays real buffer hits across the 7 non-cloud_infra partitions and so the
	// planner must seek fact_records_terraform_state_resource_arn_idx on
	// fact_records_cloud_infra instead of sequentially scanning it.
	bgKinds := []struct{ family, kind string }{
		{"code", "file"},
		{"documentation", "documentation_document"},
		{"cloud_infra", "aws_resource"},
		{"identity_secrets", "aws_iam_principal"},
		{"kubernetes_runtime", "oci_registry.image_manifest"},
		{"supply_chain", "vulnerability.cve"},
		{"operations", "incident.record"},
		{"reducer_derived", "reducer_workload_identity"},
	}
	for _, bg := range bgKinds {
		exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			SELECT 'bg:'||$1||':'||g, 'scope:bg:13121', 'gen:bg:13121', $2, $1, 'bg:'||$1||':'||g, 'synthetic', 'bg:'||$1||':'||g,
			       $3, $3, FALSE, jsonb_build_object('pad', repeat('x', 200), 'n', g) FROM generate_series(1, 1000) AS g`,
			bg.family, bg.kind, now)
	}
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		SELECT 'tf:decoy:'||g, $1, $2, 'terraform_state_resource', 'cloud_infra', 'tf:decoy:'||g, 'terraform_state', 'tf:decoy:'||g,
		       $3, $3, FALSE, jsonb_build_object('address', 'aws_s3_bucket.decoy_'||g, 'type', 'aws_s3_bucket', 'mode', 'managed', 'attributes', jsonb_build_object('arn', 'arn:aws:s3:::decoy-bucket-'||g))
		FROM generate_series(1, 3000) AS g`,
		s.stateScopeID, s.stateGenID, now)

	matchedARN := "arn:aws:s3:::13121-managed-bucket"
	unmatchedARN := "arn:aws:s3:::13121-orphan-bucket"
	dataOnlyARN := "arn:aws:s3:::13121-data-only-bucket"

	insertFact := func(id, scopeID, genID, kind, payload string) {
		fam, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload) VALUES ($1,$2,$3,$4,$5,$1,'test',$1,$6,$6,FALSE,$7::jsonb)`,
			id, scopeID, genID, kind, fam, now, payload)
	}

	// Cloud inventory source facts (4 providers), AWS drift source facts, and Terraform state.
	insertFact("ci:aws:1", s.cloudScopeID, s.cloudGenID, cloud.AWSResourceFactKind, fmt.Sprintf(`{"arn":%q,"resource_type":"aws_s3_bucket","account_id":"111122223333","region":"us-east-1"}`, matchedARN))
	insertFact("ci:gcp:1", s.cloudScopeID, s.cloudGenID, cloud.GCPCloudResourceFactKind, `{"full_resource_name":"//compute.googleapis.com/projects/p1/zones/us-central1-a/instances/vm1","asset_type":"compute.googleapis.com/Instance","project_id":"p1"}`)
	insertFact("ci:az:1", s.cloudScopeID, s.cloudGenID, cloud.AzureCloudResourceFactKind, `{"arm_resource_id":"/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Storage/storageAccounts/sa1","resource_type":"microsoft.storage/storageaccounts","subscription_id":"sub-1"}`)
	insertFact("ci:cf:1", s.cloudScopeID, s.cloudGenID, cloud.CloudflareZoneFactKind, `{"account_id":"cf-acct-1","zone_id":"zone-1","zone_name":"example.com"}`)
	insertFact("drift:aws:1", s.awsScopeID, s.awsGenID, cloud.AWSResourceFactKind, fmt.Sprintf(`{"arn":%q,"resource_type":"aws_s3_bucket","account_id":"111122223333"}`, matchedARN))
	insertFact("drift:aws:2", s.awsScopeID, s.awsGenID, cloud.AWSResourceFactKind, fmt.Sprintf(`{"arn":%q,"resource_type":"aws_s3_bucket","account_id":"111122223333"}`, unmatchedARN))
	insertFact("tf:snap:1", s.stateScopeID, s.stateGenID, "terraform_state_snapshot", `{"lineage":"lin-13121","serial":9}`)
	insertFact("tf:res:managed", s.stateScopeID, s.stateGenID, cloud.TerraformStateResourceFactKind, fmt.Sprintf(`{"address":"aws_s3_bucket.managed","type":"aws_s3_bucket","mode":"managed","attributes":{"arn":%q}}`, matchedARN))
	insertFact("tf:res:data", s.stateScopeID, s.stateGenID, cloud.TerraformStateResourceFactKind, fmt.Sprintf(`{"address":"data.aws_s3_bucket.ref","type":"aws_s3_bucket","mode":"data","attributes":{"arn":%q}}`, dataOnlyARN))

	exec(`ANALYZE fact_records, ingestion_scopes, scope_generations`)

	encoded, err := json.Marshal([]string{matchedARN, unmatchedARN, dataOnlyARN})
	if err != nil {
		t.Fatalf("marshal arns: %v", err)
	}
	s.arnsJSON = string(encoded)
	return s
}

func verifyCloudInventoryDriftPartitionPlansAndParity(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	seed cloudInventoryDriftSeed,
) {
	t.Helper()

	stripDF := func(q string) string {
		out := strings.ReplaceAll(q, "  AND (fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL)\n", "")
		out = strings.ReplaceAll(out, "          AND (fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL)\n", "")
		out = strings.ReplaceAll(out, "      AND (s.domain_family = 'cloud_infra' OR s.domain_family IS NULL)\n", "")
		return out
	}

	cases := []struct {
		name            string
		query           string
		args            []string
		wantRows        float64
		wantARNIndex    bool
		requireNoSeqScn bool
	}{
		{
			name:         "listCloudInventorySourceFactsForGenerationQuery",
			query:        listCloudInventorySourceFactsForGenerationQuery,
			args:         []string{awsDriftQuoteLiteral(seed.cloudScopeID) + "::text", awsDriftQuoteLiteral(seed.cloudGenID) + "::text"},
			wantRows:     4,
			wantARNIndex: false,
		},
		{
			name:            "listActiveTerraformStateMatchesForAWSARNsQuery",
			query:           listActiveTerraformStateMatchesForAWSARNsQuery,
			args:            []string{awsDriftQuoteLiteral(seed.arnsJSON) + "::jsonb"},
			wantRows:        1, // excludes mode='data'
			wantARNIndex:    true,
			requireNoSeqScn: true,
		},
		{
			name:         "listAWSCloudRuntimeResourcesForGenerationQuery",
			query:        listAWSCloudRuntimeResourcesForGenerationQuery,
			args:         []string{awsDriftQuoteLiteral(seed.awsScopeID) + "::text", awsDriftQuoteLiteral(seed.awsGenID) + "::text"},
			wantRows:     2,
			wantARNIndex: false,
		},
		{
			name:            "listActiveStateResourcesForAWSARNsQuery",
			query:           listActiveStateResourcesForAWSARNsQuery,
			args:            []string{awsDriftQuoteLiteral(seed.awsScopeID) + "::text", awsDriftQuoteLiteral(seed.awsGenID) + "::text", awsDriftQuoteLiteral(seed.arnsJSON) + "::jsonb"},
			wantRows:        1,
			wantARNIndex:    true,
			requireNoSeqScn: true,
		},
	}

	wantLeaf := []string{"fact_records_cloud_infra"}
	for _, tc := range cases {
		for _, mode := range []string{"auto", "force_generic_plan"} {
			m := explainPreparedPartitionPlan(t, ctx, db, mode, tc.query, tc.args...)
			t.Logf("[%s][%s] scanned=%d(%v) planned=%d(%v) subplans_removed=%d rows=%.0f hit=%d read=%d exec=%.3fms plan=%.3fms idx=%v",
				tc.name, mode, len(m.ScannedPartitions), m.ScannedPartitions, len(m.PlannedPartitions), m.PlannedPartitions,
				m.SubplansRemoved, m.ActualRows, m.SharedHitBlocks, m.SharedReadBlocks, m.ExecutionTimeMs, m.PlanningTimeMs, m.IndexNames)

			if m.ActualRows != tc.wantRows {
				t.Errorf("%s [%s]: actual rows = %.0f, want %.0f", tc.name, mode, m.ActualRows, tc.wantRows)
			}
			if !slices.Equal(m.ScannedPartitions, wantLeaf) {
				t.Errorf("%s [%s]: scanned partitions = %v, want %v (1 of 8)", tc.name, mode, m.ScannedPartitions, wantLeaf)
			}
			if !slices.Equal(m.PlannedPartitions, wantLeaf) {
				t.Errorf("%s [%s]: planned partitions = %v, want %v (compile-time pruning)", tc.name, mode, m.PlannedPartitions, wantLeaf)
			}
			if tc.wantARNIndex && !slices.Contains(m.IndexNames, awsDriftStateARNIndexName) {
				t.Errorf("%s [%s]: plan did not use %s; indexes=%v\nplan=%s",
					tc.name, mode, awsDriftStateARNIndexName, m.IndexNames, m.RawJSON)
			}
			if tc.requireNoSeqScn && planHasFactRecordsSeqScan(t, m.RawJSON) {
				t.Errorf("%s [%s]: unexpected Seq Scan on a fact_records partition:\n%s", tc.name, mode, m.RawJSON)
			}
		}

		unpruned := stripDF(tc.query)
		if unpruned != tc.query {
			assertExceptZeroZeroParity(t, ctx, db, tc.name, tc.query, unpruned, tc.args)
		}
	}
}

func planHasFactRecordsSeqScan(t *testing.T, rawJSON string) bool {
	t.Helper()
	var top []struct {
		Plan map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &top); err != nil || len(top) == 0 {
		t.Fatalf("decode EXPLAIN JSON: %v", err)
	}
	found := false
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		relName, _ := node["Relation Name"].(string)
		if strings.Contains(nodeType, "Seq Scan") && strings.HasPrefix(relName, "fact_records") {
			found = true
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if childMap, ok := child.(map[string]any); ok {
					walk(childMap)
				}
			}
		}
	}
	walk(top[0].Plan)
	return found
}

func setupCloudInventoryDriftNullableSchema(ctx context.Context, db *sql.DB) error {
	arnIdxSQL, err := readMigration180ARNIndexSQL()
	if err != nil {
		return err
	}

	ddl := append(slices.Clone(baseCloudInventoryDriftScopeDDL),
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
			return fmt.Errorf("apply nullable DDL %q: %w", stmt, err)
		}
	}
	return nil
}

func verifyCloudInventoryDriftNullDomainFamilyVisibility(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	now := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed nullable %q: %v", stmt, err)
		}
	}

	const (
		awsScope   = "aws:null-df:us-east-1"
		awsGen     = "gen:aws:null-df"
		stateScope = "state_snapshot:s3:null-df"
		stateGen   = "gen:state:null-df"
		arnPop     = "arn:aws:s3:::null-df-populated"
		arnNull    = "arn:aws:s3:::null-df-unbackfilled"
		arnWrongDF = "arn:aws:s3:::null-df-wrong-family"
	)

	for _, sc := range []struct{ id, kind, sys, gen string }{
		{awsScope, "aws_account_region", "aws", awsGen},
		{stateScope, "state_snapshot", "terraform_state", stateGen},
	} {
		exec(`INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, active_generation_id, observed_at, ingested_at, status)
			VALUES ($1, $2, $3, $1, $3, $1, $4, $5, $5, 'active')`,
			sc.id, sc.kind, sc.sys, sc.gen, now)
		exec(`INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
			VALUES ($1, $2, 'snapshot', $3, $3, 'active', $3)`,
			sc.gen, sc.id, now)
	}

	insertFact := func(id, scopeID, genID, kind string, family sql.NullString, payload string) {
		exec(`INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			VALUES ($1, $2, $3, $4, $5, $1, 'test', $1, $6, $6, FALSE, $7::jsonb)`,
			id, scopeID, genID, kind, family, now, payload)
	}
	popDF := sql.NullString{String: string(facts.DomainFamilyCloudInfra), Valid: true}
	nullDF := sql.NullString{}
	wrongDF := sql.NullString{String: string(facts.DomainFamilyCode), Valid: true}

	// Populated + NULL + wrong-family AWS rows in the same generation.
	insertFact("aws:pop", awsScope, awsGen, cloud.AWSResourceFactKind, popDF,
		fmt.Sprintf(`{"arn":%q,"resource_id":"null-df-populated","resource_type":"aws_s3_bucket","account_id":"111122223333","region":"us-east-1"}`, arnPop))
	insertFact("aws:null", awsScope, awsGen, cloud.AWSResourceFactKind, nullDF,
		fmt.Sprintf(`{"arn":%q,"resource_id":"null-df-unbackfilled","resource_type":"aws_s3_bucket","account_id":"111122223333","region":"us-east-1"}`, arnNull))
	insertFact("aws:wrong", awsScope, awsGen, cloud.AWSResourceFactKind, wrongDF,
		fmt.Sprintf(`{"arn":%q,"resource_id":"null-df-wrong-family","resource_type":"aws_s3_bucket","account_id":"111122223333","region":"us-east-1"}`, arnWrongDF))

	// NULL-family terraform_state_snapshot (proving snap LATERAL sees NULL rows).
	insertFact("tf:snap:null", stateScope, stateGen, "terraform_state_snapshot", nullDF,
		`{"lineage":"lin-null-df","serial":3}`)
	// Populated + NULL + wrong-family terraform_state_resource rows.
	insertFact("tf:pop", stateScope, stateGen, cloud.TerraformStateResourceFactKind, popDF,
		fmt.Sprintf(`{"address":"aws_s3_bucket.pop","type":"aws_s3_bucket","mode":"managed","attributes":{"arn":%q}}`, arnPop))
	insertFact("tf:null", stateScope, stateGen, cloud.TerraformStateResourceFactKind, nullDF,
		fmt.Sprintf(`{"address":"aws_s3_bucket.null","type":"aws_s3_bucket","mode":"managed","attributes":{"arn":%q}}`, arnNull))
	insertFact("tf:wrong", stateScope, stateGen, cloud.TerraformStateResourceFactKind, wrongDF,
		fmt.Sprintf(`{"address":"aws_s3_bucket.wrong","type":"aws_s3_bucket","mode":"managed","attributes":{"arn":%q}}`, arnWrongDF))

	// 1. Cloud inventory source loader sees both populated and NULL rows, excludes wrong family.
	invLoader := PostgresCloudInventoryEvidenceLoader{DB: SQLDB{DB: db}}
	invRecords, err := invLoader.LoadCloudInventoryEvidence(ctx, awsScope, awsGen)
	if err != nil {
		t.Fatalf("LoadCloudInventoryEvidence(nullable): %v", err)
	}
	var gotInvARNs []string
	for _, r := range invRecords {
		gotInvARNs = append(gotInvARNs, r.RawIdentity)
	}
	slices.Sort(gotInvARNs)
	if want := []string{arnPop, arnNull}; !slices.Equal(gotInvARNs, want) {
		t.Fatalf("LoadCloudInventoryEvidence(nullable) ARNs = %v, want %v", gotInvARNs, want)
	}

	// 2. Cloud inventory ARN state matcher sees both populated and NULL state rows AND NULL snapshot lineage.
	matches, err := invLoader.LoadActiveTerraformStateMatchesByARN(ctx, awsScope, awsGen, []string{arnPop, arnNull, arnWrongDF})
	if err != nil {
		t.Fatalf("LoadActiveTerraformStateMatchesByARN(nullable): %v", err)
	}
	if len(matches) != 2 {
		t.Fatalf("LoadActiveTerraformStateMatchesByARN(nullable) count = %d, want 2: %+v", len(matches), matches)
	}
	matchByARN := make(map[string]string, len(matches))
	for _, m := range matches {
		matchByARN[m.ARN] = m.Lineage
	}
	for _, arn := range []string{arnPop, arnNull} {
		lineage, ok := matchByARN[arn]
		if !ok {
			t.Fatalf("missing match for %s in %+v", arn, matches)
		}
		if lineage != "lin-null-df" {
			t.Fatalf("match[%s].Lineage = %q, want %q (NULL-family snapshot must remain visible)", arn, lineage, "lin-null-df")
		}
	}

	// 3. AWS runtime drift loader sees both populated and NULL AWS + state rows, excludes wrong family.
	driftLoader := PostgresAWSCloudRuntimeDriftEvidenceLoader{DB: SQLDB{DB: db}}
	driftRows, err := driftLoader.LoadAWSCloudRuntimeDriftEvidence(ctx, awsScope, awsGen)
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence(nullable): %v", err)
	}
	if len(driftRows) != 2 {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence(nullable) count = %d, want 2: %+v", len(driftRows), driftRows)
	}
	for _, row := range driftRows {
		if row.ARN != arnPop && row.ARN != arnNull {
			t.Fatalf("unexpected drift row ARN %q (wrong family must be excluded)", row.ARN)
		}
		if row.Cloud == nil || row.State == nil {
			t.Fatalf("drift row %s missing cloud or state on nullable schema: %+v", row.ARN, row)
		}
	}
}
