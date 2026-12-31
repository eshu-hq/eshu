// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
	cloudevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/evidence"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

// openDriftDomainFamilyProofDB bridges the ARN proof family DSN onto
// ESHU_POSTGRES_DSN and opens an isolated disposable database, mirroring
// the drift proof env the #13121 proof shared before extraction.
func openDriftDomainFamilyProofDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv("ESHU_AWS_DRIFT_ARN_PROOF_DSN")); dsn != "" {
		if os.Getenv("ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE") != "1" {
			t.Fatalf("ESHU_AWS_DRIFT_ARN_PROOF_DSN is set without ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE=1")
		}
		t.Setenv("ESHU_POSTGRES_DSN", dsn)
	}
	return openIsolatedLiveDB(t, "aws_drift_df_13121",
		"set ESHU_AWS_DRIFT_ARN_PROOF_DSN (or ESHU_POSTGRES_DSN) to run the #13121 domain_family partition pruning live proof")
}

var df13121AllPartitions = []string{
	"code", "documentation", "cloud_infra", "identity_secrets",
	"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
}

// runCloudInventoryAndAWSDriftDomainFamilyLiveProof13121 proves Slice 3 of
// #13121 against live PostgreSQL 18:
//  1. On a post-524 LIST (domain_family) partitioned fact_records table with
//     rows seeded in every partition, all four queries across
//     cloud_inventory_evidence_sql.go and aws_cloud_runtime_drift_evidence_sql.go
//     prune exclusively to fact_records_cloud_infra (zero references to the
//     other 7 partitions) and both ARN lookups seek
//     fact_records_terraform_state_resource_arn_idx on fact_records_cloud_infra
//     (in both custom and generic plans).
//  2. On a pre-524 unpartitioned schema with nullable domain_family, rows with
//     domain_family IS NULL are returned identically to domain_family =
//     'cloud_infra' rows across all four queries.
func runCloudInventoryAndAWSDriftDomainFamilyLiveProof13121(t *testing.T) {
	database, ctx := openDriftDomainFamilyProofDB(t)

	t.Run("post_524_partition_pruning", func(t *testing.T) {
		assertFactRecordsPartitioned13121(t, ctx, database)
		fixture := seedAWSDriftStateARNFixture(t, ctx, database, 60, false)
		now := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)

		// Seed terraform_state_snapshot rows on active state generations so
		// listActiveTerraformStateMatchesForAWSARNsQuery exercises its LEFT JOIN
		// LATERAL snapshot probe against fact_records_cloud_infra.
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
   source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT 'snap:' || i, 'state_snapshot:s3:h' || i, 'state:' || i || ':g3',
       'terraform_state_snapshot', fact_domain_family('terraform_state_snapshot'),
       'snap:' || i, 'terraform_state', 'snap:' || i, $1, $1,
       jsonb_build_object('lineage', 'lin-' || i, 'serial', 1)
FROM generate_series(1, 60) AS i`, now); err != nil {
			t.Fatalf("seed terraform_state_snapshot rows: %v", err)
		}

		// Seed a multi-provider cloud inventory scope/generation in cloud_infra.
		const invScope, invGen = "cloud:df13121", "cloud:df13121:g1"
		testfixtures.SeedAWSCloudRuntimeDriftScope(t, ctx, database, invScope, "cloud", invGen, now)
		testfixtures.SeedAWSCloudRuntimeDriftGeneration(t, ctx, database, invGen, invScope, "active", now)
		for _, row := range []struct{ id, kind, payload string }{
			{"inv-aws", "aws_resource", `{"arn":"arn:aws:s3:::df13121-inv","resource_type":"aws_s3_bucket"}`},
			{"inv-gcp", "gcp_cloud_resource", `{"full_resource_name":"//compute.googleapis.com/projects/p/zones/z/instances/i","asset_type":"compute.googleapis.com/Instance"}`},
			{"inv-az", "azure_cloud_resource", `{"arm_resource_id":"/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Storage/storageAccounts/sa","resource_type":"microsoft.storage/storageaccounts"}`},
			{"inv-cf", "cloudflare_zone", `{"account_id":"acct-1","zone_id":"zone-1","zone_name":"example.com"}`},
		} {
			if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
   source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, 'cloud', $1, $5, $5, $6::jsonb)`,
				row.id, invScope, invGen, row.kind, now, row.payload); err != nil {
				t.Fatalf("seed cloud inventory fact %s: %v", row.id, err)
			}
		}

		// Seed decoy rows in each of the other 7 partitions so unpruned plans
		// would visibly scan them.
		const decoyScope, decoyGen = "decoy:df13121", "decoy:df13121:g1"
		testfixtures.SeedAWSCloudRuntimeDriftScope(t, ctx, database, decoyScope, "decoy", decoyGen, now)
		testfixtures.SeedAWSCloudRuntimeDriftGeneration(t, ctx, database, decoyGen, decoyScope, "active", now)
		for _, decoy := range []struct{ id, kind string }{
			{"decoy-code", "file"},
			{"decoy-doc", "documentation_document"},
			{"decoy-iam", "aws_iam_principal"},
			{"decoy-k8s", "ci.run"},
			{"decoy-sc", "sbom.component"},
			{"decoy-ops", "incident.record"},
			{"decoy-red", "reducer_cloud_asset_resolution"},
		} {
			if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
   source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, 'decoy', $1, $5, $5, '{}'::jsonb)`,
				decoy.id, decoyScope, decoyGen, decoy.kind, now); err != nil {
				t.Fatalf("seed decoy %s: %v", decoy.id, err)
			}
		}
		if _, err := database.ExecContext(ctx, `ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_records`); err != nil {
			t.Fatalf("analyze: %v", err)
		}

		arnIndexOnCloudInfra := resolveCloudInfraARNIndex13121(t, ctx, database)
		encodedARNs, err := json.Marshal(fixture.arns)
		if err != nil {
			t.Fatalf("marshal arns: %v", err)
		}

		assertPruned := func(name, query string, requireARNIndex bool, args ...any) {
			t.Helper()
			plan := explainAnalyzeText13121(t, ctx, database, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
			assertPlanPrunesToCloudInfra13121(t, name, plan, requireARNIndex, arnIndexOnCloudInfra)
		}
		assertPruned("cloudevidence.ListCloudInventorySourceFactsForGenerationQuery", cloudevidence.ListCloudInventorySourceFactsForGenerationQuery, false, invScope, invGen)
		assertPruned("cloudevidence.ListActiveTerraformStateMatchesForAWSARNsQuery", cloudevidence.ListActiveTerraformStateMatchesForAWSARNsQuery, true, string(encodedARNs))
		assertPruned("drift.ListAWSCloudRuntimeResourcesForGenerationQuery", drift.ListAWSCloudRuntimeResourcesForGenerationQuery, false, fixture.awsScopeID, fixture.awsGenerationID)
		assertPruned("drift.ListActiveStateResourcesForAWSARNsQuery", drift.ListActiveStateResourcesForAWSARNsQuery, true, fixture.awsScopeID, fixture.awsGenerationID, string(encodedARNs))

		// Also prove generic plans (pgx prepared statement cache) prune exclusively
		// to fact_records_cloud_infra and seek the ARN index.
		assertGenericPruned13121(t, ctx, database, "df13121_ci_arn", "(jsonb)", cloudevidence.ListActiveTerraformStateMatchesForAWSARNsQuery, arnIndexOnCloudInfra,
			awsDriftQuoteLiteral(string(encodedARNs)))
		assertGenericPruned13121(t, ctx, database, "df13121_drift_arn", "(text, text, jsonb)", drift.ListActiveStateResourcesForAWSARNsQuery, arnIndexOnCloudInfra,
			awsDriftQuoteLiteral(fixture.awsScopeID)+", "+awsDriftQuoteLiteral(fixture.awsGenerationID)+", "+awsDriftQuoteLiteral(string(encodedARNs)))

		// Confirm functional outputs on the post-524 partitioned table.
		invRows := collectQueryRows13121(t, ctx, database, cloudevidence.ListCloudInventorySourceFactsForGenerationQuery, invScope, invGen)
		if len(invRows) != 4 {
			t.Fatalf("ListCloudInventorySourceFactsForGenerationQuery returned %d rows, want 4", len(invRows))
		}
		ciStateRows := collectQueryRows13121(t, ctx, database, cloudevidence.ListActiveTerraformStateMatchesForAWSARNsQuery, string(encodedARNs))
		if len(ciStateRows) != fixture.wantRows {
			t.Fatalf("listActiveTerraformStateMatchesForAWSARNsQuery returned %d rows, want %d", len(ciStateRows), fixture.wantRows)
		}
		for _, row := range ciStateRows {
			if !strings.Contains(row, "|lin-") {
				t.Fatalf("listActiveTerraformStateMatchesForAWSARNsQuery row missing snapshot lineage: %s", row)
			}
		}
		awsRows := collectQueryRows13121(t, ctx, database, drift.ListAWSCloudRuntimeResourcesForGenerationQuery, fixture.awsScopeID, fixture.awsGenerationID)
		if len(awsRows) != 120 {
			t.Fatalf("drift.ListAWSCloudRuntimeResourcesForGenerationQuery returned %d rows, want 120", len(awsRows))
		}
		driftStateRows := collectQueryRows13121(t, ctx, database, drift.ListActiveStateResourcesForAWSARNsQuery, fixture.awsScopeID, fixture.awsGenerationID, string(encodedARNs))
		if len(driftStateRows) != fixture.wantRows {
			t.Fatalf("drift.ListActiveStateResourcesForAWSARNsQuery returned %d rows, want %d", len(driftStateRows), fixture.wantRows)
		}
	})

	t.Run("pre_524_null_domain_family_parity", func(t *testing.T) {
		assertPre524NullDomainFamilyParity13121(t, ctx, database)
	})
}

func assertFactRecordsPartitioned13121(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	var relkind string
	if err := db.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE relname = 'fact_records' AND relnamespace = current_schema()::regnamespace`).Scan(&relkind); err != nil {
		t.Fatalf("check fact_records relkind: %v", err)
	}
	if relkind != "p" {
		t.Fatalf("fact_records relkind = %q, want 'p' (post-524 LIST-partitioned table)", relkind)
	}
	for _, fam := range df13121AllPartitions {
		var exists bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_class WHERE relname = $1 AND relnamespace = current_schema()::regnamespace)`, "fact_records_"+fam).Scan(&exists); err != nil || !exists {
			t.Fatalf("missing partition fact_records_%s (exists=%t, err=%v)", fam, exists, err)
		}
	}
}

func resolveCloudInfraARNIndex13121(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	var idxName string
	err := db.QueryRowContext(ctx, `
SELECT idx_cls.relname
FROM pg_index AS idx
JOIN pg_class AS idx_cls ON idx_cls.oid = idx.indexrelid
JOIN pg_class AS tbl_cls ON tbl_cls.oid = idx.indrelid
WHERE tbl_cls.relname = 'fact_records_cloud_infra'
  AND tbl_cls.relnamespace = current_schema()::regnamespace
  AND (
      idx_cls.relname = $1
      OR idx_cls.oid IN (
          SELECT inhrelid FROM pg_inherits
          JOIN pg_class AS parent ON parent.oid = pg_inherits.inhparent
          WHERE parent.relname = $1
      )
  )
LIMIT 1`, awsDriftStateARNIndexName).Scan(&idxName)
	if err != nil {
		t.Fatalf("resolve %s on fact_records_cloud_infra: %v", awsDriftStateARNIndexName, err)
	}
	return idxName
}

func explainAnalyzeText13121(t *testing.T, ctx context.Context, db *sql.DB, stmt string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, stmt, args...)
	if err != nil {
		t.Fatalf("EXPLAIN failed: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var b strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN line: %v", err)
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN lines: %v", err)
	}
	return b.String()
}

func assertPlanPrunesToCloudInfra13121(t *testing.T, name, plan string, requireARNIndex bool, arnIndex string) {
	t.Helper()
	t.Logf("[%s EXPLAIN (ANALYZE, BUFFERS)]\n%s", name, plan)
	if !strings.Contains(plan, "fact_records_cloud_infra") {
		t.Fatalf("%s plan does not reference fact_records_cloud_infra:\n%s", name, plan)
	}
	for _, fam := range df13121AllPartitions {
		if fam == "cloud_infra" {
			continue
		}
		if strings.Contains(plan, "fact_records_"+fam) {
			t.Fatalf("%s plan references non-target partition fact_records_%s (no pruning):\n%s", name, fam, plan)
		}
	}
	if requireARNIndex && !strings.Contains(plan, arnIndex) {
		t.Fatalf("%s plan does not seek %s on fact_records_cloud_infra:\n%s", name, arnIndex, plan)
	}
}

func assertGenericPruned13121(t *testing.T, ctx context.Context, db *sql.DB, stmtName, paramTypes, query, arnIndex, execArgs string) {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("pin conn for %s: %v", stmtName, err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PREPARE %s%s AS %s", stmtName, paramTypes, query)); err != nil {
		t.Fatalf("prepare %s: %v", stmtName, err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "DEALLOCATE "+stmtName) }()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatalf("force_generic_plan %s: %v", stmtName, err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "RESET plan_cache_mode") }()
	rows, err := conn.QueryContext(ctx, fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s(%s)", stmtName, execArgs))
	if err != nil {
		t.Fatalf("explain generic %s: %v", stmtName, err)
	}
	defer func() { _ = rows.Close() }()
	var b strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan generic EXPLAIN %s: %v", stmtName, err)
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate generic EXPLAIN %s: %v", stmtName, err)
	}
	assertPlanPrunesToCloudInfra13121(t, stmtName+"_generic", b.String(), true, arnIndex)
}

func collectQueryRows13121(t *testing.T, ctx context.Context, queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, query string, args ...any,
) []string {
	t.Helper()
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns: %v", err)
	}
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan row: %v", err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			switch x := v.(type) {
			case []byte:
				parts[i] = string(x)
			default:
				parts[i] = fmt.Sprint(x)
			}
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate rows: %v", err)
	}
	return out
}

func assertPre524NullDomainFamilyParity13121(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("pin conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	const schema = "pre524_null_df_13121"
	if _, err := conn.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create pre-524 schema: %v", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), "RESET search_path")
		_, _ = conn.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
	}()
	if _, err := conn.ExecContext(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	ddl := []string{
		`CREATE TABLE ingestion_scopes (
			scope_id TEXT PRIMARY KEY, scope_kind TEXT NOT NULL, source_system TEXT NOT NULL,
			source_key TEXT NOT NULL, collector_kind TEXT NOT NULL, partition_key TEXT NOT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL, active_generation_id TEXT NULL, payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE scope_generations (
			generation_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			trigger_kind TEXT NOT NULL, observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL, payload JSONB NOT NULL DEFAULT '{}'::jsonb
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
		`CREATE INDEX fact_records_terraform_state_resource_arn_idx
			ON fact_records ((payload->'attributes'->>'arn'))
			WHERE fact_kind = 'terraform_state_resource'
			  AND btrim(COALESCE(payload->'attributes'->>'arn', '')) <> ''`,
	}
	for _, stmt := range ddl {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("pre-524 DDL failed: %v\n%s", err, stmt)
		}
	}

	now := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)
	runSet := func(tag string, domainFamily any) map[string][]string {
		t.Helper()
		awsScope, awsGen := "aws:"+tag, "aws:"+tag+":g1"
		stateScope, stateGen := "state:"+tag, "state:"+tag+":g1"
		arn := "arn:aws:s3:::pre524-" + tag
		exec := func(q string, args ...any) {
			t.Helper()
			if _, err := conn.ExecContext(ctx, q, args...); err != nil {
				t.Fatalf("pre-524 seed (%s): %v", tag, err)
			}
		}
		exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id) VALUES ($1,'aws','aws',$1,'aws',$1,$2,$2,'active',$3)`, awsScope, now, awsGen)
		exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status) VALUES ($1,$2,'sync',$3,$3,'active')`, awsGen, awsScope, now)
		exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id) VALUES ($1,'state_snapshot','terraform_state',$1,'terraform_state',$1,$2,$2,'active',$3)`, stateScope, now, stateGen)
		exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status) VALUES ($1,$2,'sync',$3,$3,'active')`, stateGen, stateScope, now)

		insertFact := func(id, scope, gen, kind string, df any, payload string) {
			exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES ($1,$2,$3,$4,$5,$1,'fixture',$1,$6,$6,$7::jsonb)`,
				id, scope, gen, kind, df, now, payload)
		}
		insertFact("f-aws-"+tag, awsScope, awsGen, "aws_resource", domainFamily, fmt.Sprintf(`{"arn":%q,"resource_type":"aws_s3_bucket"}`, arn))
		insertFact("f-gcp-"+tag, awsScope, awsGen, "gcp_cloud_resource", domainFamily, `{"full_resource_name":"//compute.googleapis.com/projects/p/zones/z/instances/i","asset_type":"compute.googleapis.com/Instance"}`)
		insertFact("f-state-"+tag, stateScope, stateGen, "terraform_state_resource", domainFamily, fmt.Sprintf(`{"address":"aws_s3_bucket.x","mode":"managed","type":"aws_s3_bucket","attributes":{"arn":%q}}`, arn))
		insertFact("f-snap-"+tag, stateScope, stateGen, "terraform_state_snapshot", domainFamily, `{"lineage":"lin-pre524","serial":1}`)
		// Negative control: wrong non-NULL domain_family must be excluded.
		insertFact("f-wrong-df-"+tag, awsScope, awsGen, "aws_resource", "code", `{"arn":"arn:aws:s3:::wrong-partition","resource_type":"aws_s3_bucket"}`)

		encoded, err := json.Marshal([]string{arn})
		if err != nil {
			t.Fatalf("marshal pre-524 arn: %v", err)
		}
		normalize := func(in []string) []string {
			out := make([]string, len(in))
			for i, s := range in {
				out[i] = strings.ReplaceAll(s, tag, "<TAG>")
			}
			return out
		}
		return map[string][]string{
			"cloud_inventory_source": normalize(collectQueryRows13121(t, ctx, conn, cloudevidence.ListCloudInventorySourceFactsForGenerationQuery, awsScope, awsGen)),
			"cloud_inventory_state":  normalize(collectQueryRows13121(t, ctx, conn, cloudevidence.ListActiveTerraformStateMatchesForAWSARNsQuery, string(encoded))),
			"aws_drift_resources":    normalize(collectQueryRows13121(t, ctx, conn, drift.ListAWSCloudRuntimeResourcesForGenerationQuery, awsScope, awsGen)),
			"aws_drift_state":        normalize(collectQueryRows13121(t, ctx, conn, drift.ListActiveStateResourcesForAWSARNsQuery, awsScope, awsGen, string(encoded))),
		}
	}

	populated := runSet("pop", "cloud_infra")
	nullDF := runSet("nul", nil)

	wantCounts := map[string]int{
		"cloud_inventory_source": 2,
		"cloud_inventory_state":  1,
		"aws_drift_resources":    1,
		"aws_drift_state":        1,
	}
	for name, wantCount := range wantCounts {
		if len(populated[name]) != wantCount {
			t.Fatalf("%s populated count = %d, want %d (%v)", name, len(populated[name]), wantCount, populated[name])
		}
		if !reflect.DeepEqual(populated[name], nullDF[name]) {
			t.Fatalf("%s pre-524 NULL domain_family rows differ from populated:\nnull=%v\npop =%v", name, nullDF[name], populated[name])
		}
	}
}

// ---- drift ARN fixture twins ----
//
// The block below twins aws/drift/state_arn_live_helpers_test.go
// (awsDriftStateARNIndexName, awsDriftARNFixture,
// awsDriftARNFixtureGenerations, seedAWSDriftStateARNFixture,
// awsDriftQuoteLiteral), which package postgres cannot import. The #13121
// domain-family proof seeds its drift side with the identical #7666 shape,
// so the copies must stay identical.

// awsDriftStateARNIndexName is the migration 180 partial expression index the
// drift state join must probe (#7666).
const awsDriftStateARNIndexName = "fact_records_terraform_state_resource_arn_idx"

// awsDriftARNFixture is the seeded shape the plan proof shares.
type awsDriftARNFixture struct {
	awsScopeID      string
	awsGenerationID string
	arns            []string
	wantRows        int
}

// awsDriftARNFixtureGenerations is the number of retained generations each
// state scope holds; the third is active.
const awsDriftARNFixtureGenerations = 3

// seedAWSDriftStateARNFixture seeds stateScopes Terraform-state scopes with
// three generations each (the third active), 24 terraform_state_resource rows
// per generation where every fourth row carries an ARN and every
// fourth-plus-two row a whitespace-only ARN, plus one AWS scope whose sealed
// generation holds 120 ARNs: odd k names an ARN some active state generation
// declares, even k names none.
//
// With staleStatistics false it ANALYZEs after the load, so the planner sees
// the fixture's real distribution. With it true it ANALYZEs before the state
// rows land and turns autovacuum off for this schema's fact_records, so the
// planner believes no terraform_state_resource rows exist: the shape a
// production table is in between autovacuum ANALYZE runs after a large state
func seedAWSDriftStateARNFixture(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	stateScopes int,
	staleStatistics bool,
) awsDriftARNFixture {
	t.Helper()
	const awsScope, awsGeneration, awsResources = "aws:7666:us-east-1", "aws:7666:g1", 120
	setup := []string{
		fmt.Sprintf(`INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
   observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'state_snapshot:s3:h' || i, 'state_snapshot', 'terraform_state', 's3://b/' || i, 'terraform_state',
       'p' || i, now(), now(), 'active', 'state:' || i || ':g3', '{}'::jsonb
FROM generate_series(1, %d) AS i`, stateScopes),
		fmt.Sprintf(`INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
   observed_at, ingested_at, status, active_generation_id, payload)
VALUES ('%s', 'aws_account_region', 'aws', 'aws/7666', 'aws', 'p0', now(), now(), 'active', '%s', '{}'::jsonb)`,
			awsScope, awsGeneration),
		fmt.Sprintf(`INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
SELECT 'state:' || i || ':g' || g, 'state_snapshot:s3:h' || i, 'snapshot',
       now() - ((4 - g) || ' hours')::interval, now(),
       CASE WHEN g = 3 THEN 'active' ELSE 'superseded' END, '{}'::jsonb
FROM generate_series(1, %d) AS i, generate_series(1, %d) AS g`, stateScopes, awsDriftARNFixtureGenerations),
		fmt.Sprintf(`INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ('%s', '%s', 'snapshot', now(), now(), 'active', '{}'::jsonb)`, awsGeneration, awsScope),
		fmt.Sprintf(`INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system,
   source_fact_key, observed_at, ingested_at, payload)
SELECT 'aws:' || k, '%s', '%s', 'aws_resource', fact_domain_family('aws_resource'), 'a' || k, 'aws', 'sa' || k, now(), now(),
       jsonb_build_object('arn', CASE WHEN k %% 2 = 1
           THEN 'arn:aws:s3:::b-' || (1 + (k * 7) %% %d) || '-' || (4 * (1 + k %% 6))
           ELSE 'arn:aws:s3:::unmatched-' || k END,
         'resource_type', 'aws_s3_bucket')
FROM generate_series(1, %d) AS k`, awsScope, awsGeneration, stateScopes, awsResources),
	}
	stateRows := fmt.Sprintf(`INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system,
   source_fact_key, observed_at, ingested_at, payload)
SELECT 'tf:' || i || ':' || g || ':' || j, 'state_snapshot:s3:h' || i, 'state:' || i || ':g' || g,
       'terraform_state_resource', fact_domain_family('terraform_state_resource'), 'k' || i || ':' || j, 'terraform_state', 'sk' || i || ':' || j, now(), now(),
       jsonb_build_object(
         'address', 'aws_s3_bucket.r' || j, 'type', 'aws_s3_bucket', 'mode', 'managed',
         'attributes', CASE
           WHEN j %% 4 = 0 THEN jsonb_build_object('arn', 'arn:aws:s3:::b-' || i || '-' || j, 'id', 'b-' || i || '-' || j)
           WHEN j %% 4 = 2 THEN jsonb_build_object('arn', '   ', 'id', 'r-' || i || '-' || j)
           ELSE jsonb_build_object('id', 'r-' || i || '-' || j) END)
FROM generate_series(1, %d) AS i, generate_series(1, %d) AS g, generate_series(1, 24) AS j`,
		stateScopes, awsDriftARNFixtureGenerations)
	analyze := []string{`ANALYZE ingestion_scopes`, `ANALYZE scope_generations`, `ANALYZE fact_records`}

	var statements []string
	if staleStatistics {
		for _, leaf := range []string{"code", "documentation", "cloud_infra", "identity_secrets", "kubernetes_runtime", "supply_chain", "operations", "reducer_derived"} {
			statements = append(statements, `ALTER TABLE fact_records_`+leaf+` SET (autovacuum_enabled = false)`)
		}
		statements = append(statements, setup...)
		statements = append(statements, analyze...)
		statements = append(statements, stateRows)
	} else {
		statements = append(statements, setup...)
		statements = append(statements, stateRows)
		statements = append(statements, analyze...)
	}
	for _, statement := range statements {
		if _, err := database.ExecContext(ctx, statement); err != nil {
			t.Fatalf("seed #7666 drift ARN fixture: %v\n%s", err, statement)
		}
	}

	arnSet := map[string]bool{}
	matched := map[string]bool{}
	for k := 1; k <= awsResources; k++ {
		if k%2 == 1 {
			arn := fmt.Sprintf("arn:aws:s3:::b-%d-%d", 1+(k*7)%stateScopes, 4*(1+k%6))
			arnSet[arn] = true
			matched[arn] = true
			continue
		}
		arnSet[fmt.Sprintf("arn:aws:s3:::unmatched-%d", k)] = true
	}
	arns := make([]string, 0, len(arnSet))
	for arn := range arnSet {
		arns = append(arns, arn)
	}
	sort.Strings(arns)
	// Each matched ARN is declared by exactly one active state generation.
	return awsDriftARNFixture{awsScopeID: awsScope, awsGenerationID: awsGeneration, arns: arns, wantRows: len(matched)}
}

// awsDriftQuoteLiteral renders a test-controlled value as a SQL string
// literal.
func awsDriftQuoteLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}
