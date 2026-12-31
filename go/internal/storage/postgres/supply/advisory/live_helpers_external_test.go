// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	replaceSetLiveScope      = "scope:6831:replace-set"
	replaceSetLiveGeneration = "generation:6831:replace-set"
	cappedScanScope          = "scan-target:7154:capped"
	cappedScanGeneration     = "generation:7154:scan"
)

var (
	replaceSetLiveNow = time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	keyedFenceTokens  atomic.Int64
	keyedNow          = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
)

func supplyChainImpactLiveDSN(t *testing.T, proof string) string {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	if dsn == "" {
		if os.Getenv("ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF") == "1" {
			t.Fatalf("ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF=1 but ESHU_POSTGRES_TEST_DSN is unset: %s would skip", proof)
		}
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live " + proof)
	}
	return dsn
}

func supplyChainImpactDisposableAdmin(t *testing.T, proof string) (adminDSN, optIn string) {
	t.Helper()
	_ = supplyChainImpactLiveDSN(t, proof)
	adminDSN = os.Getenv("ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN")
	if adminDSN == "" {
		t.Skip("set ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN to run the live " + proof + " on a disposable database")
	}
	return adminDSN, os.Getenv("ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE")
}

func openAdvisorySuppressionIsolatedDB(t *testing.T) *sql.DB {
	t.Helper()
	adminDSN, optIn := supplyChainImpactDisposableAdmin(t, "live #5465 advisory-only proof")
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicWithoutContentSearchIndexes,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: database})
		})
	_, db := postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)
	return db
}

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

func open11943FullBootstrapLiveDB(t *testing.T, prefix string) (context.Context, *sql.DB) {
	t.Helper()
	dsn := supplyChainImpactLiveDSN(t, "#11943 Stage 2A full-bootstrap live proof")
	db := postgresproof.OpenIsolatedSchema(t, dsn, prefix, func(ctx context.Context, database *sql.DB) error {
		if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: database}); err != nil {
			return err
		}
		_, err := database.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS scanner_image_result_fact_associations (finding_fact_id TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS scanner_image_result_fact_classifications (finding_fact_id TEXT PRIMARY KEY, source_class TEXT NOT NULL, lifecycle TEXT NOT NULL);`)
		return err
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return ctx, db
}

func seedScopeAndGen11943(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload) VALUES ($1, 'synthetic', 'synthetic', $1, 'synthetic', $1, NOW(), NOW(), 'active', $2, '{}'::jsonb) ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id, status = 'active'`, scopeID, genID); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload) VALUES ($2, $1, 'synthetic', NOW(), NOW(), 'active', NOW(), '{}'::jsonb) ON CONFLICT (generation_id) DO UPDATE SET status = 'active'`, scopeID, genID); err != nil {
		t.Fatalf("seed gen %s: %v", genID, err)
	}
}

type keyedHarness struct {
	t      *testing.T
	ctx    context.Context
	db     *sql.DB
	store  supplywinners.SupplyChainImpactWinnersStore
	writer supplychaincore.PostgresSupplyChainImpactWriter
}

func newKeyedHarness(t *testing.T, proof string) *keyedHarness {
	t.Helper()
	_ = supplyChainImpactLiveDSN(t, proof)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	db := openAdvisorySuppressionIsolatedDB(t)
	store := supplywinners.NewSupplyChainImpactWinnersStore(postgres.SQLDB{DB: db})
	store.MaxKeyFraction = 1000
	return &keyedHarness{
		t:     t,
		ctx:   ctx,
		db:    db,
		store: store,
		writer: supplychaincore.PostgresSupplyChainImpactWriter{
			DB:  supplywinners.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}},
			Now: func() time.Time { return keyedNow },
		},
	}
}

func (h *keyedHarness) exec(query string, args ...any) {
	h.t.Helper()
	if _, err := h.db.ExecContext(h.ctx, query, args...); err != nil {
		h.t.Fatalf("exec %q: %v", query, err)
	}
}

func (h *keyedHarness) seedScope(scope, generation string) {
	h.t.Helper()
	h.exec(`
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload, active_generation_id)
VALUES ($1, 'vulnerability_intelligence', 'synthetic', $1, 'synthetic', $1, $2, $2, 'active', '{}'::jsonb, NULL)`, scope, keyedNow)
	h.exec(`
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3::timestamptz, $3::timestamptz, 'active', $3::timestamptz, '{}'::jsonb)`,
		generation, scope, keyedNow)
	h.exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scope, generation)
}

func (h *keyedHarness) write(scope, generation string, findings ...supplychaincore.SupplyChainImpactFinding) supplychaincore.SupplyChainImpactWriteResult {
	h.t.Helper()
	result, err := h.writer.WriteSupplyChainImpactFindings(h.ctx, supplychaincore.SupplyChainImpactWrite{
		IntentID: "intent-9805", ScopeID: scope, GenerationID: generation,
		SourceSystem: "vulnerability_intelligence", Cause: "9805 live proof",
		Findings: findings, FencingToken: keyedFenceTokens.Add(1),
	})
	if err != nil {
		h.t.Fatalf("write %s/%s: %v", scope, generation, err)
	}
	return result
}

func (h *keyedHarness) keyed() supplychaincore.SupplyChainImpactWinnersResweep {
	h.t.Helper()
	result, err := h.store.ResweepWinnersKeyed(h.ctx)
	for retry := 0; err == nil && result.Skipped && retry < 100; retry++ {
		time.Sleep(50 * time.Millisecond)
		result, err = h.store.ResweepWinnersKeyed(h.ctx)
	}
	if err != nil || result.Skipped {
		h.t.Fatalf("keyed resweep = %+v, %v", result, err)
	}
	if result.Path != telemetry.SupplyChainImpactWinnersPathKeyed {
		h.t.Fatalf("keyed resweep ran on path %q, want %q (result %+v)", result.Path, telemetry.SupplyChainImpactWinnersPathKeyed, result)
	}
	return result
}

func keyedFinding(cve, pkg string, priority int) supplychaincore.SupplyChainImpactFinding {
	return supplychaincore.SupplyChainImpactFinding{
		CVEID: cve, PackageID: pkg, Ecosystem: "npm", ObservedVersion: "1.0.0",
		MatchReason: "npm_semver_affected_range", Status: supplychaincore.SupplyChainImpactAffectedExact,
		Confidence: "exact", RepositoryID: "repo-9805", PriorityScore: priority, CanonicalWrites: 1,
		EvidenceFactIDs: []string{"cve-evidence"},
	}
}
