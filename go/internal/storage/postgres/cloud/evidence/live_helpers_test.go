// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	awsDriftStateARNIndexName     = "fact_records_terraform_state_resource_arn_idx"
	awsDriftARNFixtureGenerations = 3
)

type driftOverlayFile struct {
	factID       string
	stableKey    string
	relativePath string
	tombstone    bool
	payload      string
}

type (
	liveSQLDB = pgshared.SQLDB
	SQLTx     = pgshared.SQLTx
)

func applyLiveBootstrap(ctx context.Context, database *sql.DB) error {
	return applyLiveBootstrapWith(ctx, liveSQLDB{DB: database})
}

func applyLiveBootstrapWith(ctx context.Context, exec db.ExecQueryer) error {
	currentSchema, err := queryLiveBootstrapSchema(ctx, exec)
	if err != nil {
		return err
	}
	for _, def := range migrations.BootstrapDefinitions() {
		if def.PublicOnly && currentSchema != "public" {
			continue
		}
		if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Name, err)
		}
	}
	return nil
}

func queryLiveBootstrapSchema(ctx context.Context, queryer db.Queryer) (string, error) {
	rows, err := queryer.QueryContext(ctx, `SELECT current_schema()`)
	if err != nil {
		return "", fmt.Errorf("query current_schema(): %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("read current_schema(): %w", err)
		}
		return "", fmt.Errorf("query current_schema(): no row returned")
	}
	var currentSchema string
	if err := rows.Scan(&currentSchema); err != nil {
		return "", fmt.Errorf("scan current_schema(): %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("read current_schema(): %w", err)
	}
	return currentSchema, nil
}

func awsDriftQuoteLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func openRepoReopenLiveTestDB(t *testing.T) (context.Context, *sql.DB, string) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN"))
	optIn := ""
	if dsn != "" {
		if os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_REDUCER_FAIRNESS_PROOF_DSN is set without ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE=1")
		}
		optIn = "1"
	} else {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
		optIn = os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	}
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run live cloud inventory tfstate origins proofs")
	}
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database")
	}
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive postgres administrative DSN: %v", err)
	}
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap, func(ctx context.Context, database *sql.DB) error {
			return applyLiveBootstrap(ctx, database)
		})
	_, database := postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	var dbName string
	if err := database.QueryRowContext(ctx, `SELECT current_database()`).Scan(&dbName); err != nil {
		t.Fatalf("read current_database(): %v", err)
	}
	targetDSN, err := postgresproof.WithDatabase(adminDSN, dbName)
	if err != nil {
		t.Fatalf("target live proof database: %v", err)
	}
	return ctx, database, targetDSN
}

func openReducerFairnessClaimerDB(t *testing.T, _ context.Context, targetDSN string) *sql.DB {
	t.Helper()
	database, err := sql.Open("pgx", targetDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func seedLiveRepoScope(t *testing.T, ctx context.Context, database *sql.DB, scopeID, repoID, genID, commitSHA, localPath string, files []driftOverlayFile) {
	t.Helper()
	now := time.Now().UTC()
	exec := func(what, stmt string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	exec("seed repo scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', $4, '{}'::jsonb)
ON CONFLICT (scope_id) DO NOTHING`, scopeID, repoID, now, genID)
	exec("supersede prior active generation", `
UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND status = 'active'`, scopeID)
	exec("seed full generation", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, source_commit_sha, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $4, $4, $4, 'active', '{}'::jsonb)`, genID, scopeID, commitSHA, now)
	exec("point repo active gen", `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, genID)
	exec("seed repository fact", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'repository', fact_domain_family('repository'), $4, 'git', $4, $5, $5, $6::jsonb)`,
		"fact-"+genID+"-repo", scopeID, genID, "repository:"+repoID, now, fmt.Sprintf(`{"repo_id":%q,"local_path":%q}`, repoID, localPath))
	for _, f := range files {
		exec("seed file "+f.factID, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, 'file', fact_domain_family('file'), $4, 'git', $4, $5, $5, $6, $7::jsonb)`,
			f.factID, scopeID, genID, f.stableKey, now, f.tombstone, f.payload)
	}
}

func seedLiveStateScope(t *testing.T, ctx context.Context, database *sql.DB, bucket, key, stateGenID string) (string, string) {
	t.Helper()
	now := time.Now().UTC()
	stateScope, err := scope.NewTerraformStateSnapshotScope("", "s3", "s3://"+bucket+"/"+key, nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope error = %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'state_snapshot', 'terraform-state', $1, 'terraform-state', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		stateScope.ScopeID, now, stateGenID); err != nil {
		t.Fatalf("seed state scope %s: %v", stateScope.ScopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'snapshot', $3, $3, $3, 'active', '{}'::jsonb)`, stateGenID, stateScope.ScopeID, now); err != nil {
		t.Fatalf("seed state generation %s: %v", stateGenID, err)
	}
	intent := runtime.ReducerIntent{
		ScopeID:      stateScope.ScopeID,
		GenerationID: stateGenID,
		Domain:       reducer.DomainConfigStateDrift,
		Reason:       "seed",
		SourceSystem: "test",
	}
	return stateScope.ScopeID, reducerqueue.ReducerWorkItemID(intent)
}
