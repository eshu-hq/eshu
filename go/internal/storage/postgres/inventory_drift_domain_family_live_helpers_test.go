// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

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
	database, ctx := openAWSDriftARNProofDB(t, "aws_drift_df_13121",
		"set ESHU_AWS_DRIFT_ARN_PROOF_DSN (or ESHU_POSTGRES_DSN) to run the #13121 domain_family partition pruning live proof")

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
		seedAWSCloudRuntimeDriftScope(t, ctx, database, invScope, "cloud", invGen, now)
		seedAWSCloudRuntimeDriftGeneration(t, ctx, database, invGen, invScope, "active", now)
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
		seedAWSCloudRuntimeDriftScope(t, ctx, database, decoyScope, "decoy", decoyGen, now)
		seedAWSCloudRuntimeDriftGeneration(t, ctx, database, decoyGen, decoyScope, "active", now)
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
		assertPruned("listCloudInventorySourceFactsForGenerationQuery", listCloudInventorySourceFactsForGenerationQuery, false, invScope, invGen)
		assertPruned("listActiveTerraformStateMatchesForAWSARNsQuery", listActiveTerraformStateMatchesForAWSARNsQuery, true, string(encodedARNs))
		assertPruned("listAWSCloudRuntimeResourcesForGenerationQuery", listAWSCloudRuntimeResourcesForGenerationQuery, false, fixture.awsScopeID, fixture.awsGenerationID)
		assertPruned("listActiveStateResourcesForAWSARNsQuery", listActiveStateResourcesForAWSARNsQuery, true, fixture.awsScopeID, fixture.awsGenerationID, string(encodedARNs))

		// Also prove generic plans (pgx prepared statement cache) prune exclusively
		// to fact_records_cloud_infra and seek the ARN index.
		assertGenericPruned13121(t, ctx, database, "df13121_ci_arn", "(jsonb)", listActiveTerraformStateMatchesForAWSARNsQuery, arnIndexOnCloudInfra,
			awsDriftQuoteLiteral(string(encodedARNs)))
		assertGenericPruned13121(t, ctx, database, "df13121_drift_arn", "(text, text, jsonb)", listActiveStateResourcesForAWSARNsQuery, arnIndexOnCloudInfra,
			awsDriftQuoteLiteral(fixture.awsScopeID)+", "+awsDriftQuoteLiteral(fixture.awsGenerationID)+", "+awsDriftQuoteLiteral(string(encodedARNs)))

		// Confirm functional outputs on the post-524 partitioned table.
		invRows := collectQueryRows13121(t, ctx, database, listCloudInventorySourceFactsForGenerationQuery, invScope, invGen)
		if len(invRows) != 4 {
			t.Fatalf("listCloudInventorySourceFactsForGenerationQuery returned %d rows, want 4", len(invRows))
		}
		ciStateRows := collectQueryRows13121(t, ctx, database, listActiveTerraformStateMatchesForAWSARNsQuery, string(encodedARNs))
		if len(ciStateRows) != fixture.wantRows {
			t.Fatalf("listActiveTerraformStateMatchesForAWSARNsQuery returned %d rows, want %d", len(ciStateRows), fixture.wantRows)
		}
		for _, row := range ciStateRows {
			if !strings.Contains(row, "|lin-") {
				t.Fatalf("listActiveTerraformStateMatchesForAWSARNsQuery row missing snapshot lineage: %s", row)
			}
		}
		awsRows := collectQueryRows13121(t, ctx, database, listAWSCloudRuntimeResourcesForGenerationQuery, fixture.awsScopeID, fixture.awsGenerationID)
		if len(awsRows) != 120 {
			t.Fatalf("listAWSCloudRuntimeResourcesForGenerationQuery returned %d rows, want 120", len(awsRows))
		}
		driftStateRows := collectQueryRows13121(t, ctx, database, listActiveStateResourcesForAWSARNsQuery, fixture.awsScopeID, fixture.awsGenerationID, string(encodedARNs))
		if len(driftStateRows) != fixture.wantRows {
			t.Fatalf("listActiveStateResourcesForAWSARNsQuery returned %d rows, want %d", len(driftStateRows), fixture.wantRows)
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
			"cloud_inventory_source": normalize(collectQueryRows13121(t, ctx, conn, listCloudInventorySourceFactsForGenerationQuery, awsScope, awsGen)),
			"cloud_inventory_state":  normalize(collectQueryRows13121(t, ctx, conn, listActiveTerraformStateMatchesForAWSARNsQuery, string(encoded))),
			"aws_drift_resources":    normalize(collectQueryRows13121(t, ctx, conn, listAWSCloudRuntimeResourcesForGenerationQuery, awsScope, awsGen)),
			"aws_drift_state":        normalize(collectQueryRows13121(t, ctx, conn, listActiveStateResourcesForAWSARNsQuery, awsScope, awsGen, string(encoded))),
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
