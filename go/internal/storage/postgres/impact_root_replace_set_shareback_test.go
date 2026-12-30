// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

const (
	replaceSetLiveScope      = "scope:6831:replace-set"
	replaceSetLiveGeneration = "generation:6831:replace-set"
	cappedScanScope          = "scan-target:7154:capped"
	cappedScanGeneration     = "generation:7154:scan"
)

var replaceSetLiveNow = time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)

func replaceSetSeedScope(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'vulnerability_intelligence', 'synthetic', $1, 'synthetic',
          $1, $2, $2, 'active', '{}'::jsonb)`,
		replaceSetLiveScope, replaceSetLiveNow,
	); err != nil {
		t.Fatalf("insert scope: %v", err)
	}
	for _, generation := range []struct{ id, status string }{
		{replaceSetLiveGeneration + ":prior", "superseded"},
		{replaceSetLiveGeneration, "active"},
	} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', $3, $3, $4, $3, '{}'::jsonb)`,
			generation.id, replaceSetLiveScope, replaceSetLiveNow, generation.status,
		); err != nil {
			t.Fatalf("insert generation %s: %v", generation.id, err)
		}
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		replaceSetLiveGeneration, replaceSetLiveScope,
	); err != nil {
		t.Fatalf("activate generation: %v", err)
	}
}

func openReplaceSetLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	_ = supplyChainImpactLiveDSN(t, "#6831 replace-set proof")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	db := openAdvisorySuppressionIsolatedDB(t)
	t.Cleanup(func() { _ = db.Close() })
	replaceSetSeedScope(t, ctx, db)
	return ctx, db
}

func openCappedScopeLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	db := openCappedScopeSchema(ctx, t)
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap schema: %v", err)
	}
	replaceSetSeedScope(t, ctx, db)
	return ctx, db
}

func openCappedScopeSchema(ctx context.Context, t *testing.T) *sql.DB {
	t.Helper()
	dsn := supplyChainImpactLiveDSN(t, "#7154 capped-scope proof")
	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres admin connection: %v", err)
	}
	t.Cleanup(func() { _ = adminDB.Close() })
	if _, err := adminDB.ExecContext(ctx, "CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public"); err != nil {
		t.Fatalf("install pg_trgm in public: %v", err)
	}
	schema := fmt.Sprintf("capped_7154_%d", time.Now().UnixNano())
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+array.QuoteIdentifier(schema)); err != nil {
		t.Fatalf("create isolated schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = adminDB.ExecContext(cleanupCtx, "DROP SCHEMA "+array.QuoteIdentifier(schema)+" CASCADE")
	})
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse ESHU_POSTGRES_TEST_DSN: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schema+",public")
	parsed.RawQuery = query.Encode()
	db, err := sql.Open("pgx", parsed.String())
	if err != nil {
		t.Fatalf("open isolated schema: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping isolated schema: %v", err)
	}
	return db
}

func seedCappedScanScope(t *testing.T, ctx context.Context, db *sql.DB, count int) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'container_image', 'synthetic', $1, 'synthetic',
          $1, $2, $2, 'active', '{}'::jsonb)`,
		cappedScanScope, replaceSetLiveNow,
	); err != nil {
		t.Fatalf("insert scan scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`,
		cappedScanGeneration, cappedScanScope, replaceSetLiveNow,
	); err != nil {
		t.Fatalf("insert scan generation: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
		cappedScanGeneration, cappedScanScope,
	); err != nil {
		t.Fatalf("activate scan generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone,
  payload, fencing_token
)
SELECT
  'os-package:7154:' || lpad(n::text, 6, '0'), $1, $2, 'vulnerability.os_package',
  fact_domain_family('vulnerability.os_package'),
  'os-package:7154:' || lpad(n::text, 6, '0'), 'synthetic',
  'os-package:7154:' || lpad(n::text, 6, '0'), $3::timestamptz, $3::timestamptz, FALSE,
  jsonb_build_object(
    'distro', 'debian', 'distro_version', '12', 'package_manager', 'dpkg',
    'name', 'pkg-' || lpad(n::text, 4, '0'), 'arch', 'amd64',
    'repository_class', 'vendor', 'vendor_advisory_source', 'debian',
    'installed_version_raw', '1.0-1',
    'purl', 'pkg:deb/debian/pkg-' || lpad(n::text, 4, '0') || '@1.0-1?arch=amd64'),
  0
FROM generate_series(0, $4::integer - 1) AS n`,
		cappedScanScope, cappedScanGeneration, replaceSetLiveNow, count,
	); err != nil {
		t.Fatalf("seed os_package facts: %v", err)
	}
}
