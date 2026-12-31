// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	liveScopes       = 600
	liveRowsPerKind  = 25
	liveTombstoneMod = 7
)

var liveFamilies = []string{
	"code", "documentation", "cloud_infra", "identity_secrets",
	"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
}

// kindForFamily returns the alphabetically first registered fact_kind of
// family, so live proofs use real registry kinds instead of invented ones.
func kindForFamily(t testing.TB, family string) string {
	t.Helper()
	var kinds []string
	for kind, f := range facts.AllFactKindDomainFamilies() {
		if string(f) == family {
			kinds = append(kinds, kind)
		}
	}
	if len(kinds) == 0 {
		t.Fatalf("no registered fact kind in family %q", family)
	}
	slices.Sort(kinds)
	return kinds[0]
}

func liveDSN(t testing.TB) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13745 fact reader live proof")
	}
	return dsn
}

// openLiveDB bootstraps the real partitioned schema in an isolated schema via
// ApplyBootstrapWithoutContentSearchIndexes and returns the raw handle.
func openLiveDB(t testing.TB) *sql.DB {
	t.Helper()
	return postgresproof.OpenIsolatedSchema(t, liveDSN(t), "factreader", applyLiveSchema)
}

func applyLiveSchema(ctx context.Context, db *sql.DB) error {
	return postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: db})
}

func applyLiveSchemaThrough(ctx context.Context, db *sql.DB, lastSuffix string) error {
	var currentSchema string
	if err := db.QueryRowContext(ctx, "SELECT current_schema()").Scan(&currentSchema); err == nil && currentSchema != "" {
		_, _ = db.ExecContext(ctx, "SET search_path TO "+currentSchema+", public")
	}
	if _, err := db.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;"); err != nil {
		return err
	}
	var applied []migrations.Definition
	for _, def := range migrations.BootstrapDefinitions() {
		if def.PublicOnly {
			continue
		}
		if _, err := db.ExecContext(ctx, def.SQL); err != nil {
			return err
		}
		applied = append(applied, def)
		if strings.HasSuffix(def.Path, lastSuffix) {
			return recordLiveSchemaReceipts(ctx, db, applied)
		}
	}
	return sql.ErrNoRows
}

// recordLiveSchemaReceipts writes the same path/variant/checksum rows
// ApplyBootstrap records, so a later ApplyBootstrap skips already-applied
// files instead of replaying them.
func recordLiveSchemaReceipts(ctx context.Context, db *sql.DB, defs []migrations.Definition) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS eshu_schema_migrations (
		path TEXT NOT NULL,
		variant TEXT NOT NULL,
		checksum_sha256 TEXT NOT NULL,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (path, variant)
	)`); err != nil {
		return fmt.Errorf("create eshu_schema_migrations: %w", err)
	}
	for _, def := range defs {
		if _, err := db.ExecContext(ctx,
			`INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256) VALUES ($1, 'full', $2)
			 ON CONFLICT (path, variant) DO NOTHING`,
			def.Path, migrations.Checksum(def.SQL),
		); err != nil {
			return fmt.Errorf("record schema migration %s: %w", def.Name, err)
		}
	}
	return nil
}

// waitForConcurrentIndexBuild polls until CREATE INDEX CONCURRENTLY is running
// on table in the isolated schema, or fails when ApplyBootstrap finishes first.
func waitForConcurrentIndexBuild(t *testing.T, db *sql.DB, table string, done <-chan error, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("ApplyBootstrap finished before concurrent index build on %s started: %v", table, err)
		default:
		}
		var running bool
		if err := db.QueryRow(`
SELECT EXISTS (
	SELECT 1
	FROM pg_stat_progress_create_index AS progress
	JOIN pg_class AS rel ON rel.oid = progress.relid
	JOIN pg_namespace AS ns ON ns.oid = rel.relnamespace
	WHERE ns.nspname = current_schema()
	  AND rel.relname = $1
	  AND progress.command = 'CREATE INDEX CONCURRENTLY'
)`, table).Scan(&running); err != nil {
			t.Fatalf("poll concurrent index build on %s: %v", table, err)
		}
		if running {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("concurrent index build on %s did not start within %s", table, timeout)
}

func mustExec(t testing.TB, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func mustCount(t testing.TB, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func insertLiveScope(t testing.TB, db *sql.DB, scopeID, activeGenerationID string) {
	t.Helper()
	mustExec(t, db, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		VALUES ($1, 'repository', 'git', $1, 'git', 'p', now(), now(), 'active', $2)`, scopeID, activeGenerationID)
}

func insertLiveGeneration(t testing.TB, db *sql.DB, generationID, scopeID, status string, isDelta bool, sourceCommit, baseline string) {
	t.Helper()
	mustExec(t, db, `INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, delta_baseline_commit_sha, observed_at, ingested_at, status, activated_at)
		VALUES ($1, $2, 'snapshot', $3, NULLIF($4, ''), NULLIF($5, ''), now(), now(), $6, now())`,
		generationID, scopeID, isDelta, sourceCommit, baseline, status)
}

func insertLiveFact(t testing.TB, db *sql.DB, factID, scopeID, generationID, kind, key string, tombstone bool, payload string) {
	t.Helper()
	mustExec(t, db, `INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
		VALUES ($1, $2, $3, $4, fact_domain_family($4), $5, 'git', $5, now(), now(), $6, $7::jsonb)`,
		factID, scopeID, generationID, kind, key, tombstone, payload)
}

// seedBulk loads liveScopes scopes, each with a superseded generation 1 and an
// active generation 2, and liveRowsPerKind rows per kind per generation. Every
// liveTombstoneMod-th row is a tombstone, and observed_at repeats within a
// scope so keyset pages must break ties on fact_id.
func seedBulk(t testing.TB, db *sql.DB, kinds []string) {
	t.Helper()
	mustExec(t, db, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		SELECT 'scope-' || lpad(s::text, 5, '0'), 'repository', 'git', 'scope-' || lpad(s::text, 5, '0'), 'git', 'p', now(), now(), 'active',
		       'gen-' || lpad(s::text, 5, '0') || '-2'
		FROM generate_series(1, $1) s`, liveScopes)
	mustExec(t, db, `INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		SELECT 'gen-' || lpad(s::text, 5, '0') || '-' || g, 'scope-' || lpad(s::text, 5, '0'), 'snapshot', now(), now(),
		       CASE WHEN g = 2 THEN 'active' ELSE 'superseded' END, now()
		FROM generate_series(1, $1) s, generate_series(1, 2) g`, liveScopes)
	for _, kind := range kinds {
		mustExec(t, db, `INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone)
			SELECT $1 || '/' || lpad(s::text, 5, '0') || '/' || g || '/' || lpad(i::text, 3, '0'),
			       'scope-' || lpad(s::text, 5, '0'), 'gen-' || lpad(s::text, 5, '0') || '-' || g,
			       $1, fact_domain_family($1), $1 || '/' || i, 'git', $1 || '/' || i,
			       timestamptz '2026-01-01 00:00:00+00' + ((i % 5) || ' minutes')::interval, now(),
			       (i % $2 = 0)
			FROM generate_series(1, $3) s, generate_series(1, 2) g, generate_series(1, $4) i`,
			kind, liveTombstoneMod, liveScopes, liveRowsPerKind)
	}
	mustExec(t, db, `ANALYZE ingestion_scopes`)
	mustExec(t, db, `ANALYZE scope_generations`)
	mustExec(t, db, `ANALYZE fact_records`)
}

// expectedActiveLive counts live rows of kind in the active generation of
// every scope, from the seeding arithmetic and cross-checked against the
// table: it does not run the reader's SQL.
func expectedActiveLive(t testing.TB, db *sql.DB, kind string) int {
	t.Helper()
	perScope := liveRowsPerKind - liveRowsPerKind/liveTombstoneMod
	want := liveScopes * perScope
	got := mustCount(t, db, `SELECT count(*) FROM fact_records WHERE fact_kind = $1 AND is_tombstone = FALSE AND generation_id LIKE '%-2'`, kind)
	if got != want {
		t.Fatalf("seed arithmetic = %d live active rows for %s, table holds %d", want, kind, got)
	}
	return want
}

func newLiveReader(db *sql.DB, pageSize int) *Reader {
	return New(Env{DB: postgres.SQLDB{DB: db}, PageSize: pageSize})
}
