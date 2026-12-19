// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12701 live PostgreSQL proof for listActiveTerraformRemoteStateReadersQuery: returns only active, non-tombstoned terraform_remote_state reader files, and EXPLAIN shows the plan reads fact_records through the migration-496 partial index fact_records_terraform_remote_state_readers_idx instead of scanning every file fact
//eshu:readiness:env ESHU_POSTGRES_DSN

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

func openRemoteStateReadersSchema(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()
	schemaName := fmt.Sprintf("tf12701_readers_%d", time.Now().UnixNano())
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
	for _, name := range []string{
		"ingestion_scopes",
		"scope_generations",
		"fact_records",
		"fact_records_domain_family_additive",
		"fact_records_terraform_remote_state_readers_idx",
	} {
		stmt := strings.ReplaceAll(tfstateMigrationSQL(t, name), "CREATE INDEX CONCURRENTLY ", "CREATE INDEX ")
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply migration %q: %v", name, err)
		}
	}
	return sqlDB
}

// TestRemoteStateReadersQueryUsesPartialIndexLive seeds many ordinary file
// facts next to a few reader files (one superseded, one tombstoned), checks
// the shipped reader query returns only the live reader, and checks the plan
// uses the partial index.
func TestRemoteStateReadersQueryUsesPartialIndexLive(t *testing.T) {
	dsn := os.Getenv(driftJSONBNullDSNEnv)
	if dsn == "" {
		t.Skipf("%s is not set; skipping live PostgreSQL reader-index proof", driftJSONBNullDSNEnv)
	}
	ctx := context.Background()
	db := openRemoteStateReadersSchema(t, ctx, dsn)
	at := time.Date(2026, time.December, 12, 0, 0, 0, 0, time.UTC)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", strings.SplitN(strings.TrimSpace(query), "\n", 2)[0], err)
		}
	}
	reader := func(repoID string) string {
		return fmt.Sprintf(`{"repo_id":%q,"relative_path":"data.tf","parsed_file_data":{"terraform_data_sources":[
{"data_type":"terraform_remote_state","data_name":"network","backend":"s3",
 "remote_state_locator":{"bucket":"tfstate-shared","bucket_is_literal":true,"key":"network/terraform.tfstate","key_is_literal":true}}]}}`, repoID)
	}

	const scopes = 200
	for i := 0; i < scopes; i++ {
		scopeID := fmt.Sprintf("git:repo-%03d", i)
		exec(`INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', $3)`, scopeID, at, "gen-"+scopeID)
		exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'poll', $3, $3, 'active', $3)`, "gen-"+scopeID, scopeID, at)
		exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'poll', $3, $3, 'superseded', $3)`, "old-"+scopeID, scopeID, at.Add(-time.Hour))
		exec(`INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
SELECT $1 || '-' || n, $1, $2, 'file', $1 || '-' || n, 'git', $1 || '-' || n, $3, $3,
       jsonb_build_object('repo_id', $1::text, 'relative_path', 'main-' || n || '.tf',
         'parsed_file_data', jsonb_build_object('terraform_data_sources',
           jsonb_build_array(jsonb_build_object('data_type', 'aws_caller_identity', 'data_name', 'current'))))
FROM generate_series(1, 50) AS n`, scopeID, "gen-"+scopeID, at)
	}
	readerFact := func(factID, scopeID, generationID string, tombstone bool) {
		exec(`INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, is_tombstone)
VALUES ($1, $2, $3, 'file', $1, 'git', $1, $4, $4, $5::jsonb, $6)`,
			factID, scopeID, generationID, at, reader(strings.TrimPrefix(scopeID, "git:")), tombstone)
	}
	readerFact("reader-live", "git:repo-007", "gen-git:repo-007", false)
	readerFact("reader-superseded", "git:repo-008", "old-git:repo-008", false)
	readerFact("reader-tombstoned", "git:repo-009", "gen-git:repo-009", true)
	exec("ANALYZE fact_records")
	exec("ANALYZE ingestion_scopes")
	exec("ANALYZE scope_generations")

	rows, err := db.QueryContext(ctx, listActiveTerraformRemoteStateReadersQuery)
	if err != nil {
		t.Fatalf("reader query: %v", err)
	}
	var got []string
	for rows.Next() {
		var repoID, scopeID, generationID, path string
		var dataSources []byte
		if err := rows.Scan(&repoID, &scopeID, &generationID, &path, &dataSources); err != nil {
			t.Fatalf("scan reader row: %v", err)
		}
		got = append(got, repoID+"/"+path+"@"+scopeID+"/"+generationID)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("reader rows: %v", err)
	}
	_ = rows.Close()
	if want := []string{"repo-007/data.tf@git:repo-007/gen-git:repo-007"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("readers = %v, want %v (superseded and tombstoned readers excluded)", got, want)
	}

	planRows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+listActiveTerraformRemoteStateReadersQuery)
	if err != nil {
		t.Fatalf("EXPLAIN reader query: %v", err)
	}
	var plan strings.Builder
	for planRows.Next() {
		var line string
		if err := planRows.Scan(&line); err != nil {
			t.Fatalf("scan plan line: %v", err)
		}
		plan.WriteString(line + "\n")
	}
	_ = planRows.Close()
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) listActiveTerraformRemoteStateReadersQuery:\n%s", plan.String())
	if !strings.Contains(plan.String(), "fact_records_terraform_remote_state_readers_idx") {
		t.Fatalf("reader query plan does not use fact_records_terraform_remote_state_readers_idx:\n%s", plan.String())
	}
}
