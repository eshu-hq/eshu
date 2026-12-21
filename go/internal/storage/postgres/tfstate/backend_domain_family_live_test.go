// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

// Live PostgreSQL proof (#13038) on a post-524-shaped LIST-partitioned
// fact_records: the canonical terraform-backends read prunes to
// fact_records_code only, seeks the migration-273 and migration-276 partial
// indexes, ignores non-git collector scopes, and returns the same rows with
// decoy scopes present. Gated on ESHU_POSTGRES_DSN like the other
// integration tests in this package.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

var df13038Partitions = []string{
	"code", "documentation", "cloud_infra", "identity_secrets",
	"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
}

// openDF13038PartitionedSchema builds an isolated schema whose fact_records
// matches the post-524 shape (LIST (domain_family), NOT NULL, composite PK,
// eight children) because this package cannot import the parent postgres
// package's ApplyBootstrap (import cycle). Indexes come from the shipped
// migration 273/276 bytes.
func openDF13038PartitionedSchema(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()
	schemaName := fmt.Sprintf("tf13038_df_%d", time.Now().UnixNano())
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	if _, err := sqlDB.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = sqlDB.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	if _, err := sqlDB.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	for _, defName := range []string{"ingestion_scopes", "scope_generations"} {
		if _, err := sqlDB.ExecContext(ctx, tfstateMigrationSQL(t, defName)); err != nil {
			t.Fatalf("apply migration %q: %v", defName, err)
		}
	}
	ddl := []string{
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
	}
	for _, family := range df13038Partitions {
		ddl = append(ddl, fmt.Sprintf(
			`CREATE TABLE fact_records_%s PARTITION OF fact_records FOR VALUES IN ('%s')`, family, family))
	}
	for _, defName := range []string{
		"fact_records_terraform_backends_active_idx",
		"fact_records_terraform_backends_outer_leg_idx",
	} {
		ddl = append(ddl, strings.ReplaceAll(
			tfstateMigrationSQL(t, defName), "CREATE INDEX CONCURRENTLY ", "CREATE INDEX "))
	}
	for _, stmt := range ddl {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply partitioned DDL: %v\n%s", err, stmt)
		}
	}
	return sqlDB
}

func seedDF13038Scope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, repoID, collector string, now time.Time) {
	t.Helper()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed %s: %v", scopeID, err)
		}
	}
	exec(`INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
		 observed_at, ingested_at, status, active_generation_id)
		VALUES ($1, 'repo_snapshot', 'git', $2, $3, $2, $4, $4, 'active', $5)`,
		scopeID, repoID, collector, now, genID)
	exec(`INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		VALUES ($1, $2, 'commit', $3, $3, 'active', $3)`, genID, scopeID, now)
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system,
		 source_fact_key, observed_at, ingested_at, payload)
		VALUES ($1, $2, $3, 'repository', 'code', $1, 'git', $1, $4, $4, $5::jsonb)`,
		"fact:"+repoID+":repo", scopeID, genID, now,
		fmt.Sprintf(`{"repo_id":%q,"local_path":"/repos/%s"}`, repoID, repoID))
	exec(`INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system,
		 source_fact_key, observed_at, ingested_at, payload)
		VALUES ($1, $2, $3, 'file', 'code', $1, 'git', $1, $4, $4, $5::jsonb)`,
		"fact:"+repoID+":main", scopeID, genID, now,
		fmt.Sprintf(`{"repo_id":%q,"relative_path":"main.tf","parsed_file_data":{"terraform_backends":[{"backend_kind":"s3","bucket":"b-%s","key":"k.tfstate"}],"terraform_variables":[],"terraform_locals":[]}}`, repoID, repoID))
}

// TestTF13038CanonicalPrunesToCodePartitionLive is the #13038 proof:
// (a) EXPLAIN (ANALYZE, BUFFERS) of the shipped canonical query references
// fact_records_code only (none of the other seven partitions) and seeks both
// partial indexes; (b) a decoy scope whose collector_kind is not 'git' (but
// whose facts carry source_system = 'git' and a backend) changes nothing;
// (c) the overlay texts keep the deriveDeltaOverlayBaseQuery shape contract
// (the parent package's TestTFStateOverlayTextsDerive calls the real helper).
func TestTF13038CanonicalPrunesToCodePartitionLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13038 partitioned pruning live proof")
	}
	ctx := context.Background()
	db := openDF13038PartitionedSchema(t, ctx, dsn)
	now := time.Date(2026, time.December, 19, 12, 0, 0, 0, time.UTC)

	seedDF13038Scope(t, ctx, db, "repo_snapshot:df13038-git", "gen:df13038-git", "df13038-git", "git", now)
	// Decoy bulk in the git generation so the planner faces a selectivity
	// choice, plus one row in another partition.
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system,
     source_fact_key, observed_at, ingested_at, payload)
SELECT 'fact:df13038-git:decoy:' || g, 'repo_snapshot:df13038-git', 'gen:df13038-git',
       'file', 'code', 'fact:df13038-git:decoy:' || g, 'git',
       'fact:df13038-git:decoy:' || g, $1, $1,
       '{"repo_id":"df13038-git","relative_path":"decoy.tf","parsed_file_data":{"terraform_backends":[],"terraform_variables":[],"terraform_locals":[]}}'::jsonb
FROM generate_series(1, 3000) AS g`, now); err != nil {
		t.Fatalf("seed decoy bulk: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system,
     source_fact_key, observed_at, ingested_at, payload)
VALUES ('fact:df13038:snapshot', 'repo_snapshot:df13038-git', 'gen:df13038-git',
        'terraform_state_snapshot', 'cloud_infra', 'fact:df13038:snapshot', 'terraform-state',
        'fact:df13038:snapshot', $1, $1, '{"locator_hash":"x"}'::jsonb)`, now); err != nil {
		t.Fatalf("seed cloud_infra row: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze: %v", err)
	}

	before := scanCanonicalBackendDifferentialRows(t, ctx, db, listTerraformBackendCanonicalRowsQuery)
	if len(before) != 1 || before[0].repoID != "df13038-git" {
		t.Fatalf("canonical rows before decoy scope = %+v, want one df13038-git row", before)
	}

	seedDF13038Scope(t, ctx, db, "repo_snapshot:df13038-aws", "gen:df13038-aws", "df13038-aws", "aws", now)
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze after decoy scope: %v", err)
	}
	after := scanCanonicalBackendDifferentialRows(t, ctx, db, listTerraformBackendCanonicalRowsQuery)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("canonical rows changed with non-git decoy scope present:\nbefore=%+v\nafter=%+v", before, after)
	}

	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+listTerraformBackendCanonicalRowsQuery)
	if err != nil {
		t.Fatalf("EXPLAIN canonical: %v", err)
	}
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan.WriteString(line + "\n")
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	planText := plan.String()
	if !strings.Contains(planText, "fact_records_code") {
		t.Fatalf("plan does not reference fact_records_code:\n%s", planText)
	}
	for _, family := range df13038Partitions {
		if family == "code" {
			continue
		}
		if strings.Contains(planText, "fact_records_"+family) {
			t.Fatalf("plan references non-code partition fact_records_%s (no pruning):\n%s", family, planText)
		}
	}
	// Partitioned indexes appear in plans under their generated child
	// names, so resolve each parent index's fact_records_code child
	// through pg_inherits and require that exact child in the plan.
	childRows, err := db.QueryContext(ctx, `
SELECT parent.relname, child.relname
FROM pg_inherits
JOIN pg_class AS parent ON parent.oid = pg_inherits.inhparent
JOIN pg_class AS child ON child.oid = pg_inherits.inhrelid
JOIN pg_index AS idx ON idx.indexrelid = child.oid
JOIN pg_class AS tbl ON tbl.oid = idx.indrelid
WHERE parent.relname IN (
    'fact_records_terraform_backends_active_idx',
    'fact_records_terraform_backends_outer_leg_idx')
  AND tbl.relname = 'fact_records_code'`)
	if err != nil {
		t.Fatalf("resolve partitioned index children: %v", err)
	}
	children := map[string]string{}
	for childRows.Next() {
		var parent, child string
		if err := childRows.Scan(&parent, &child); err != nil {
			t.Fatalf("scan index child: %v", err)
		}
		children[parent] = child
	}
	_ = childRows.Close()
	if err := childRows.Err(); err != nil {
		t.Fatalf("index child rows: %v", err)
	}
	for _, parent := range []string{
		"fact_records_terraform_backends_active_idx",
		"fact_records_terraform_backends_outer_leg_idx",
	} {
		child := children[parent]
		if child == "" {
			t.Fatalf("no fact_records_code child index for %s", parent)
		}
		if !strings.Contains(planText, child) {
			t.Fatalf("plan does not seek %s (code child %s):\n%s", parent, child, planText)
		}
	}
	if !strings.Contains(listTerraformBackendCanonicalRowsQuery, "scope.collector_kind = 'git'") {
		t.Fatal("canonical query lost scope.collector_kind = 'git'")
	}
}

// TestTF13119CrossStackDriftPrunesToPartitionsLive is the #13119 proof:
// on a post-524 LIST-partitioned fact_records (NOT NULL, 8 leaves) the
// cross-stack and drift-evidence reads prune to a single partition and seek
// the real partial indexes (migrations 180, 454+455, 456, 457).
func TestTF13119CrossStackDriftPrunesToPartitionsLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13119 partitioned pruning live proof")
	}
	ctx := context.Background()
	db := openDF13038PartitionedSchema(t, ctx, dsn)
	for _, defName := range []string{
		"fact_records_terraform_state_resource_arn_idx",
		"eshu_tfstate_resource_anchor_keys_v1",
		"fact_records_tfstate_resource_anchor_keys_v1_idx",
		"fact_records_terraform_state_managed_type_idx",
		"fact_records_tfstate_tag_observation_keyset_idx",
	} {
		stmt := strings.ReplaceAll(tfstateMigrationSQL(t, defName), "CREATE INDEX CONCURRENTLY ", "CREATE INDEX ")
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply %q: %v", defName, err)
		}
	}
	now := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)
	seedDF13038Scope(t, ctx, db, "repo_snapshot:df13119-git", "gen:df13119-git", "df13119-git", "git", now)
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	stateScope := "state_snapshot:s3:df13119-state"
	stateGen := "gen:df13119-state"
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id) VALUES ($1,'state_snapshot','terraform-state','df13119-state','terraform-state','df13119-state',$2,$2,'active',$3)`, stateScope, now, stateGen)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES ($1,$2,'sync',$3,$3,'active',$3)`, stateGen, stateScope, now)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES ('fact:df13119:snap',$1,$2,'terraform_state_snapshot','cloud_infra','fact:df13119:snap','terraform-state','fact:df13119:snap',$3,$3,'{"lineage":"lin-13119","serial":7}'::jsonb)`, stateScope, stateGen, now)
	arn := "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/df13119/1"
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES ('fact:df13119:arn',$1,$2,'terraform_state_resource','cloud_infra','fact:df13119:arn','terraform-state','fact:df13119:arn',$3,$3,$4::jsonb)`, stateScope, stateGen, now, `{"address":"data.aws_lb_target_group.shared","mode":"data","type":"aws_lb_target_group","attributes":{"id":"tg-13119","arn":"`+arn+`"}}`)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES ('fact:df13119:asg',$1,$2,'terraform_state_resource','cloud_infra','fact:df13119:asg','terraform-state','fact:df13119:asg',$3,$3,'{"address":"module.app.aws_autoscaling_group.this","mode":"managed","type":"aws_autoscaling_group","attributes":{"id":"asg-13119","name":"asg-13119"}}'::jsonb)`, stateScope, stateGen, now)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES ('fact:df13119:s3',$1,$2,'terraform_state_resource','cloud_infra','fact:df13119:s3','terraform-state','fact:df13119:s3',$3,$3,'{"address":"aws_s3_bucket.tagged","mode":"managed","type":"aws_s3_bucket","attributes":{"id":"bkt-13119"}}'::jsonb)`, stateScope, stateGen, now)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES ('fact:df13119:obs',$1,$2,'terraform_state_tag_observation','cloud_infra','fact:df13119:obs','terraform-state','fact:df13119:obs',$3,$3,'{"resource_address":"aws_s3_bucket.tagged","tag_key":"Team","tag_value":"x"}'::jsonb)`, stateScope, stateGen, now)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES ('fact:df13119:rs',$1,$2,'terraform_state_resource','cloud_infra','fact:df13119:rs','terraform-state','fact:df13119:rs',$3,$3,'{"address":"data.terraform_remote_state.net","mode":"data","type":"terraform_remote_state"}'::jsonb)`, stateScope, stateGen, now)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES ('fact:df13119:cfg','repo_snapshot:df13119-git','gen:df13119-git','file','code','fact:df13119:cfg','git','fact:df13119:cfg',$1,$1,'{"repo_id":"df13119-git","relative_path":"main.tf","parsed_file_data":{"terraform_resources":[{"resource_type":"aws_s3_bucket","resource_name":"b","path":"main.tf"}],"terraform_modules":[{"name":"net","source":"./net","path":"main.tf"}],"terraform_data_sources":[{"data_type":"terraform_remote_state","data_name":"net","path":"main.tf"}]}}'::jsonb)`, now)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status) VALUES ('gen:df13119-prior','repo_snapshot:df13119-git','sync',$1,$1,'superseded')`, now)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) VALUES ('fact:df13119:prior','repo_snapshot:df13119-git','gen:df13119-prior','file','code','fact:df13119:prior','git','fact:df13119:prior',$1,$1,'{"repo_id":"df13119-git","relative_path":"main.tf","parsed_file_data":{"terraform_resources":[{"resource_type":"aws_s3_bucket","resource_name":"b","path":"main.tf"}]}}'::jsonb)`, now)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) SELECT 'fact:df13119:decoy:'||g, $2, $3, 'terraform_state_resource','cloud_infra','fact:df13119:decoy:'||g,'terraform-state','fact:df13119:decoy:'||g,$1,$1,('{"address":"aws_iam_role.decoy'||g||'","mode":"managed","type":"aws_iam_role","attributes":{"id":"decoy-id-'||g||'","name":"decoy-name-'||g||'","arn":"arn:aws:iam::111122223333:role/decoy-'||g||'"}}')::jsonb FROM generate_series(1,3000) AS g`, now, stateScope, stateGen)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload) SELECT 'fact:df13119:obs-decoy:'||g, $2, $3, 'terraform_state_tag_observation','cloud_infra','fact:df13119:obs-decoy:'||g,'terraform-state','fact:df13119:obs-decoy:'||g,$1,$1,('{"resource_address":"aws_iam_role.decoy'||g||'","tag_key":"Team","tag_value":"d'||g||'"}')::jsonb FROM generate_series(1,2000) AS g`, now, stateScope, stateGen)
	exec(`ANALYZE fact_records`)
	assertPrunes := func(name, query string, wantPartition string, wantIndexes []string, args ...any) {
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
		plan := b.String()
		if !strings.Contains(plan, "fact_records_"+wantPartition) {
			t.Fatalf("%s plan missing fact_records_%s:\n%s", name, wantPartition, plan)
		}
		for _, fam := range df13038Partitions {
			if fam == wantPartition {
				continue
			}
			if strings.Contains(plan, "fact_records_"+fam) {
				t.Fatalf("%s plan references non-target partition fact_records_%s:\n%s", name, fam, plan)
			}
		}
		for _, idx := range wantIndexes {
			childRows, err := db.QueryContext(ctx, `SELECT child.relname FROM pg_inherits JOIN pg_class AS parent ON parent.oid = pg_inherits.inhparent JOIN pg_class AS child ON child.oid = pg_inherits.inhrelid JOIN pg_index AS idx ON idx.indexrelid = child.oid JOIN pg_class AS tbl ON tbl.oid = idx.indrelid WHERE parent.relname = $1 AND tbl.relname = $2`, idx, "fact_records_"+wantPartition)
			if err != nil {
				t.Fatalf("resolve %s: %v", idx, err)
			}
			var child string
			for childRows.Next() {
				var c string
				if err := childRows.Scan(&c); err != nil {
					t.Fatalf("scan child %s: %v", idx, err)
				}
				child = c
			}
			_ = childRows.Close()
			if child == "" {
				t.Fatalf("no %s child index for %s", wantPartition, idx)
			}
			if !strings.Contains(plan, child) {
				t.Fatalf("%s plan does not seek %s (child %s):\n%s", name, idx, child, plan)
			}
		}
	}
	assertPrunes("arn", crossStackARNProbeSQL, "cloud_infra", []string{"fact_records_terraform_state_resource_arn_idx"}, "{"+arn+"}", 50, "", "")
	assertPrunes("anchor", crossStackIDAndAnchorSQL, "cloud_infra", []string{"fact_records_tfstate_resource_anchor_keys_v1_idx"}, "{asg-13119}", "{}", 50, "", "")
	assertPrunes("tag-resources", crossStackTagStateResourcesSQL, "cloud_infra", []string{"fact_records_terraform_state_managed_type_idx"}, "{aws_s3_bucket}", 50, "", "")
	assertPrunes("tag-obs", crossStackTagObservationsSQL, "cloud_infra", []string{"fact_records_tfstate_tag_observation_keyset_idx"}, "{"+stateScope+"}", "{"+stateGen+"}", "{aws_s3_bucket.tagged}", 50, "", "")
	assertPrunes("remote-state", crossStackRemoteStateSQL, "cloud_infra", nil, "{"+stateScope+"}", 50, "", "")
	assertPrunes("remote-state-data-sources", listRemoteStateDataSourcesForCommitQuery, "code", nil, "repo_snapshot:df13119-git", "gen:df13119-git")
	assertPrunes("module-calls", listModuleCallsForCommitQuery, "code", nil, "repo_snapshot:df13119-git", "gen:df13119-git")
	assertPrunes("config-resources", listConfigResourcesForCommitQuery, "code", nil, "repo_snapshot:df13119-git", "gen:df13119-git")
	assertPrunes("prior-config", listPriorConfigAddressesQuery, "code", nil, "repo_snapshot:df13119-git", "gen:df13119-git", 10)
	assertPrunes("active-snapshot", activeStateSnapshotMetadataQuery, "cloud_infra", nil, stateScope)
	assertPrunes("prior-snapshot", priorStateSnapshotMetadataQuery, "cloud_infra", nil, stateScope, int64(7))
	assertPrunes("state-resources", listStateResourcesForGenerationQuery, "cloud_infra", nil, stateScope, stateGen)
}

// TestTF13038OverlayTextsKeepDeriveShape pins the exact fail-closed
// conditions deriveDeltaOverlayBaseQuery enforces in the parent package:
// one active scope join and one active generation predicate per fact
// branch, no active_delta alias, and the scope placeholder left unbound.
func TestTF13038OverlayTextsKeepDeriveShape(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		text       string
		scopeParam string
	}{
		{"canonical", ActiveTerraformBackendCanonicalQuery, "$1"},
		{"backend facts", ActiveTerraformBackendFactsQuery, "$2"},
		{"repo config", ActiveRepoTerraformConfigForOverlayQuery, "$2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if strings.Contains(tc.text, "active_delta") {
				t.Fatal("active text uses the active_delta alias")
			}
			if got := strings.Count(tc.text, "AND scope.active_generation_id = fact.generation_id"); got != 1 {
				t.Fatalf("active scope joins = %d, want 1", got)
			}
			if got := strings.Count(tc.text, "AND generation.status = 'active'"); got != 1 {
				t.Fatalf("active generation predicates = %d, want 1", got)
			}
			if strings.Contains(tc.text, tc.scopeParam) {
				t.Fatalf("%s text binds %s, want it left for the derived base query", tc.name, tc.scopeParam)
			}
		})
	}
}
