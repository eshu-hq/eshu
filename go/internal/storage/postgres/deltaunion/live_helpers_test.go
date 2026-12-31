// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltaunion

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	testdeltaunion "github.com/eshu-hq/eshu/go/internal/testutil/deltaunion"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type SQLDB = pgshared.SQLDB

const deltaUnionLiveSchema = `
CREATE TABLE ingestion_scopes (
    scope_id TEXT PRIMARY KEY,
    active_generation_id TEXT NULL
);
CREATE TABLE scope_generations (
    generation_id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    trigger_kind TEXT NOT NULL,
    source_commit_sha TEXT NULL,
    is_delta BOOLEAN NOT NULL DEFAULT false,
    observed_at TIMESTAMPTZ NOT NULL,
    ingested_at TIMESTAMPTZ NOT NULL,
    status TEXT NOT NULL,
    activated_at TIMESTAMPTZ NULL,
    delta_baseline_commit_sha TEXT NULL,
    delta_union_base_commit_sha TEXT NULL,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb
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
CREATE TABLE generation_retention_events (
    event_id TEXT PRIMARY KEY,
    scope_id_hash TEXT NOT NULL,
    generation_id_hash TEXT NOT NULL,
    scope_class TEXT NOT NULL,
    policy_scope TEXT NOT NULL,
    policy_revision TEXT NOT NULL,
    generation_observed_at TIMESTAMPTZ NULL,
    generation_superseded_at TIMESTAMPTZ NULL,
    reason TEXT NOT NULL,
    row_counts JSONB NOT NULL DEFAULT '{}'::jsonb,
    pruned_at TIMESTAMPTZ NOT NULL
);
`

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

func openDeltaUnionLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()

	if dsn := strings.TrimSpace(os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DSN")); dsn != "" {
		if os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_GENERATION_RETENTION_PROOF_DSN is set without ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE=1")
		}
		t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	}
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live delta-union proof")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)

	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres admin connection: %v", err)
	}
	t.Cleanup(func() { _ = adminDB.Close() })
	postgresproof.InstallTrigramExtension(ctx, t, adminDB)

	schemaName := fmt.Sprintf("delta_union_7797_%d", time.Now().UnixNano())
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+array.QuoteIdentifier(schemaName)); err != nil {
		t.Fatalf("create isolated schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		_, _ = adminDB.ExecContext(cleanupCtx, "DROP SCHEMA "+array.QuoteIdentifier(schemaName)+" CASCADE")
	})

	targetURL, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse ESHU_POSTGRES_TEST_DSN: %v", err)
	}
	query := targetURL.Query()
	searchPath := strings.TrimSpace(query.Get("search_path"))
	if searchPath == "" {
		searchPath = "public"
	}
	query.Set("search_path", schemaName+","+searchPath)
	targetURL.RawQuery = query.Encode()

	database, err := sql.Open("pgx", targetURL.String())
	if err != nil {
		t.Fatalf("open isolated Postgres connection: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.ExecContext(ctx, deltaUnionLiveSchema); err != nil {
		t.Fatalf("create delta-union schema: %v", err)
	}
	return ctx, database
}

func seedDeltaUnionLiveScope(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()

	now := time.Now().UTC().Truncate(time.Second)
	statements := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO ingestion_scopes (scope_id, active_generation_id) VALUES ('scope-live-1', 'gen-live-delta')`, nil},
		{`INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, source_commit_sha, is_delta,
			 observed_at, ingested_at, status, activated_at, delta_baseline_commit_sha)
			VALUES ('gen-live-base', 'scope-live-1', 'sync', 'commit-aaa', false,
				$1, $1, 'superseded', $1, NULL)`, []any{now.Add(-time.Hour)}},
		{`INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, source_commit_sha, is_delta,
			 observed_at, ingested_at, status, activated_at, delta_baseline_commit_sha)
			VALUES ('gen-live-delta', 'scope-live-1', 'sync', 'commit-bbb', true,
				$1, $1, 'active', $1, 'commit-aaa')`, []any{now}},
		{`INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, source_commit_sha, is_delta,
			 observed_at, ingested_at, status, activated_at, delta_baseline_commit_sha)
			VALUES ('gen-live-orphan', 'scope-live-1', 'sync', 'commit-ccc', true,
				$1, $1, 'pending', NULL, 'commit-pruned')`, []any{now}},
		{`INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, source_commit_sha, is_delta,
			 observed_at, ingested_at, status, activated_at, delta_baseline_commit_sha)
			VALUES ('gen-live-old', 'scope-live-1', 'sync', 'commit-old', false,
				$1, $1, 'superseded', $1, NULL)`, []any{now.Add(-2 * time.Hour)}},
		{`INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, source_commit_sha, is_delta,
			 observed_at, ingested_at, status, activated_at, delta_baseline_commit_sha)
			VALUES ('gen-live-delta2', 'scope-live-1', 'sync', 'commit-ddd', true,
				$1, $1, 'pending', NULL, 'commit-old')`, []any{now}},
	}
	for _, stmt := range statements {
		if _, err := database.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed generation: %v", err)
		}
	}
	facts := []struct {
		id, generation, kind, key, payload string
	}{
		{"live-base-repo", "gen-live-base", "repository", "repository:repo-1", `{"repo_id":"repo-1","local_path":"/repos/alpha"}`},
		{"live-base-keep", "gen-live-base", "file", "file:repo-1:keep.go", `{"repo_id":"repo-1","relative_path":"keep.go"}`},
		{"live-base-w", "gen-live-base", "file", "file:repo-1:w.go", `{"repo_id":"repo-1","relative_path":"w.go"}`},
		{"live-base-other", "gen-live-base", "file", "file:repo-1:other.go", `{"repo_id":"repo-1","relative_path":"other.go"}`},
		{"live-base-mod", "gen-live-base", "content_entity", "content_entity:mod", `{"repo_id":"repo-1","relative_path":"other.go","entity_type":"Module","entity_name":"M"}`},
		{"live-base-fn", "gen-live-base", "content_entity", "content_entity:fn", `{"repo_id":"repo-1","relative_path":"other.go","entity_type":"function","entity_name":"f"}`},
		{"live-delta-repo", "gen-live-delta", "repository", "repository:repo-1", `{"repo_id":"repo-1","local_path":"/repos/alpha","delta_generation":true,"delta_relative_paths":["keep.go","x.go"],"delta_deleted_relative_paths":["w.go"]}`},
		{"live-delta-keep", "gen-live-delta", "file", "file:repo-1:keep.go", `{"repo_id":"repo-1","relative_path":"keep.go"}`},
		{"live-delta-x", "gen-live-delta", "file", "file:repo-1:x.go", `{"repo_id":"repo-1","relative_path":"x.go"}`},
		{"live-orphan-repo", "gen-live-orphan", "repository", "repository:repo-1", `{"repo_id":"repo-1","local_path":"/repos/alpha","delta_generation":true,"delta_relative_paths":["keep.go"],"delta_deleted_relative_paths":[]}`},
		{"live-old-repo", "gen-live-old", "repository", "repository:repo-1", `{"repo_id":"repo-1","local_path":"/repos/alpha"}`},
		{"live-delta2-repo", "gen-live-delta2", "repository", "repository:repo-1", `{"repo_id":"repo-1","local_path":"/repos/alpha","delta_generation":true,"delta_relative_paths":["keep.go"],"delta_deleted_relative_paths":[]}`},
	}
	for _, fact := range facts {
		if _, err := database.ExecContext(ctx, `
			INSERT INTO fact_records
				(fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
				 source_system, source_fact_key, observed_at, ingested_at, payload)
			VALUES ($1, 'scope-live-1', $2, $3, $4, 'git', $4, $5, $5, $6::jsonb)`,
			fact.id, fact.generation, fact.kind, fact.key, now, fact.payload); err != nil {
			t.Fatalf("seed fact %s: %v", fact.id, err)
		}
	}
}

func assembleDeltaUnionExpectationsForTest(snapshot ActiveSnapshot) []testdeltaunion.Expectation {
	rows := make([]testdeltaunion.ActiveRow, len(snapshot.Rows))
	for i, row := range snapshot.Rows {
		rows[i] = testdeltaunion.ActiveRow(row)
	}
	deltas := make(map[string]testdeltaunion.DeltaPaths, len(snapshot.Deltas))
	for scopeID, paths := range snapshot.Deltas {
		var chain []testdeltaunion.ChainLink
		if len(paths.Chain) > 0 {
			chain = make([]testdeltaunion.ChainLink, len(paths.Chain))
			for i, link := range paths.Chain {
				chain[i] = testdeltaunion.ChainLink(link)
			}
		}
		deltas[scopeID] = testdeltaunion.DeltaPaths{
			BaselineCommit: paths.BaselineCommit,
			Changed:        paths.Changed,
			Deleted:        paths.Deleted,
			Chain:          chain,
		}
	}
	return testdeltaunion.AssembleExpectations(rows, deltas)
}
