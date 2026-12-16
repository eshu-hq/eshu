// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7553 reshaped proof: the host-bound absolute wall-clock ceilings (#5856) are replaced with runner-local plan and buffer gates (identical whole-tree node-type set plus shared/temp buffer touches within 1 percent across two EXPLAIN (ANALYZE, BUFFERS) runs per path); wall time is reported, never gated; the deterministic direct/materialized differential, 50,000-winner count, aggregate facets, and explain anchor are kept; temp is gated per path per arbiter verdict C (zero where the two zero-temp paths never spill, run-to-run stability where three of five spill at stock 4MB work_mem); bridging its ESHU_SUPPRESSION_PATHS_PROOF_DSN family pair onto ESHU_POSTGRES_TEST_DSN with a disposable-ack fail-closed; local run passed in 34.9s of test time on postgres:18.6-alpine on 2026-10-12; steward linuxdynasty
//eshu:readiness:env ESHU_SUPPRESSION_PATHS_PROOF_DISPOSABLE ESHU_SUPPRESSION_PATHS_PROOF_DSN
//eshu:readiness:helper go/internal/query/supply/chain/impact/suppression_plan_proof_live_test.go

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	suppressionPathsSourceRows   = 100_000
	suppressionPathsCanonical    = 50_000
	suppressionPathsOperatorRows = 500
)

func TestSupplyChainSuppressionPathsPerformanceLive(t *testing.T) {
	phaseStart := time.Now()
	ctx, db := openSuppressionPathsProofDB(t)
	t.Logf("phase open_and_create_db elapsed=%s", time.Since(phaseStart).Round(time.Millisecond))
	// The suppression queries join the scanner authority chain
	// (classifications, associations, static-advisory revisions, and the
	// advisory registration/approval tables behind them), which lives in
	// the public-only authority layout that refuses isolated schemas.
	// The proof measures join shape on empty authority, so it takes the
	// full public layout in a fresh database; every gate below is either
	// data-anchored or self-comparative across two runs of this same
	// layout, never pinned to the old subset shape.
	var findingIDIndex storagepostgres.Definition
	for _, definition := range storagepostgres.BootstrapDefinitions() {
		if definition.Name == "supply_chain_impact_finding_id_index" {
			findingIDIndex = definition
		}
	}
	if findingIDIndex.Name == "" {
		t.Fatal("supply-chain impact finding-ID index definition missing")
	}
	phaseStart = time.Now()
	if err := storagepostgres.ApplyBootstrap(
		ctx,
		storagepostgres.SQLDB{DB: db},
	); err != nil {
		t.Fatalf("apply Postgres bootstrap schema: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
ALTER TABLE supply_chain_impact_canonical_winners
  ADD COLUMN IF NOT EXISTS suppression_expires_at TIMESTAMPTZ NULL`); err != nil {
		t.Fatalf("ensure suppression expiry column: %v", err)
	}
	t.Logf("phase apply_bootstrap elapsed=%s", time.Since(phaseStart).Round(time.Millisecond))

	phaseStart = time.Now()
	seedSuppressionPathsFacts(t, ctx, db)
	t.Logf("phase seed_facts elapsed=%s", time.Since(phaseStart).Round(time.Millisecond))

	phaseStart = time.Now()
	if err := storagepostgres.ApplyDefinitions(
		ctx,
		storagepostgres.SQLDB{DB: db},
		[]storagepostgres.Definition{findingIDIndex},
	); err != nil {
		t.Fatalf("apply populated finding-ID index migration: %v", err)
	}
	t.Logf("phase apply_finding_id_index elapsed=%s", time.Since(phaseStart).Round(time.Millisecond))

	winners := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: db})
	// The winners build reads the supports table, so fill it with the real
	// backfill before the rebuild; route V reads it too. Analyze supports right
	// after the bulk backfill so the 250-chunk winners rebuild does not race
	// autovacuum's 1-minute naptime on unanalyzed planner statistics.
	phaseStart = time.Now()
	runSupportsBackfillWithChunk(t, ctx, db, 10_000)
	if _, err := db.ExecContext(ctx, `ANALYZE supply_chain_impact_finding_supports`); err != nil {
		t.Fatalf("analyze supports table: %v", err)
	}
	t.Logf("phase supports_backfill elapsed=%s", time.Since(phaseStart).Round(time.Millisecond))

	phaseStart = time.Now()
	if err := winners.RebuildAllWinners(ctx); err != nil {
		t.Fatalf("initial winners rebuild: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE supply_chain_impact_canonical_winners`); err != nil {
		t.Fatalf("analyze canonical winners table: %v", err)
	}
	t.Logf("phase initial_winners_rebuild elapsed=%s", time.Since(phaseStart).Round(time.Millisecond))

	phaseStart = time.Now()
	var winnerCount int
	if err := db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM supply_chain_impact_canonical_winners`,
	).Scan(&winnerCount); err != nil {
		t.Fatalf("count canonical winners: %v", err)
	}
	if winnerCount != suppressionPathsCanonical {
		t.Fatalf("canonical winners = %d, want %d", winnerCount, suppressionPathsCanonical)
	}

	direct := NewPostgresFindingStore(db)
	materialized := NewPostgresFindingStoreWithReadModel(db, true)
	aggregates := NewPostgresAggregateStore(db)
	listFilter := FindingFilter{
		DetectionProfile:  "precise",
		PriorityBucket:    "high",
		IncludeSuppressed: true,
		Limit:             201,
	}
	directRows, err := direct.ListSupplyChainImpactFindings(ctx, listFilter)
	if err != nil {
		t.Fatalf("list direct findings: %v", err)
	}
	materializedRows, err := materialized.ListSupplyChainImpactFindings(ctx, listFilter)
	if err != nil {
		t.Fatalf("list materialized findings: %v", err)
	}
	if !reflect.DeepEqual(directRows, materializedRows) {
		t.Fatal("direct/materialized result differential is non-zero")
	}
	if len(directRows) != 201 {
		t.Fatalf("list page rows = %d, want 201", len(directRows))
	}

	aggregateFilter := AggregateFilter{
		DetectionProfile:  "precise",
		IncludeSuppressed: true,
	}
	count, err := aggregates.CountSupplyChainImpactFindings(ctx, aggregateFilter)
	if err != nil {
		t.Fatalf("count aggregate findings: %v", err)
	}
	if count.TotalFindings != suppressionPathsCanonical {
		t.Fatalf("aggregate findings = %d, want %d", count.TotalFindings, suppressionPathsCanonical)
	}
	if count.ByPriorityBucket["high"] != suppressionPathsCanonical ||
		count.BySeverity["high"] != suppressionPathsCanonical {
		t.Fatalf(
			"aggregate facets priority/severity = %#v/%#v, want high=%d",
			count.ByPriorityBucket,
			count.BySeverity,
			suppressionPathsCanonical,
		)
	}

	explanation, err := direct.ExplainSupplyChainImpact(
		ctx,
		packet.ExplanationFilter{FindingID: "finding:000501"},
	)
	if err != nil {
		t.Fatalf("explain finding: %v", err)
	}
	if explanation.Finding.FindingID != "finding:000501" {
		t.Fatalf("explain finding_id = %q, want finding:000501", explanation.Finding.FindingID)
	}
	t.Logf("phase correctness_differential_and_aggregates elapsed=%s", time.Since(phaseStart).Round(time.Millisecond))

	pathRuns := []struct {
		name string
		run  func() error
	}{
		{"direct_list", func() error {
			_, err := direct.ListSupplyChainImpactFindings(ctx, listFilter)
			return err
		}},
		{"materialized_list", func() error {
			_, err := materialized.ListSupplyChainImpactFindings(ctx, listFilter)
			return err
		}},
		{"aggregate_count_and_facets", func() error {
			_, err := aggregates.CountSupplyChainImpactFindings(ctx, aggregateFilter)
			return err
		}},
		{"explain", func() error {
			_, err := direct.ExplainSupplyChainImpact(ctx, packet.ExplanationFilter{FindingID: "finding:000501"})
			return err
		}},
		{"winner_rebuild", func() error {
			return winners.RebuildAllWinners(ctx)
		}},
	}
	for _, pathRun := range pathRuns {
		phaseStart = time.Now()
		values := measureSuppressionPath(t, pathRun.run)
		t.Logf("phase measure_%s elapsed=%s %s 100k-source/50k-canonical/500-operator median=%.3fms p95=%.3fms (reported, never gated; see #7553)",
			pathRun.name, time.Since(phaseStart).Round(time.Millisecond),
			pathRun.name, suppressionPathMedian(values), suppressionPathP95(values))
	}

	// Vacuum and analyze the winners tables so both EXPLAIN runs observe
	// identical heap state instead of racing autovacuum. Since #9774 an
	// unchanged rebuild writes no winner row, so the winners table carries no
	// rebuild churn here; the watermark row still moves on every rebuild.
	phaseStart = time.Now()
	if _, err := db.ExecContext(ctx, `VACUUM (ANALYZE)
supply_chain_impact_canonical_winners,
supply_chain_impact_winners_materialization`); err != nil {
		t.Fatalf("vacuum winners tables: %v", err)
	}
	t.Logf("phase vacuum_analyze elapsed=%s", time.Since(phaseStart).Round(time.Millisecond))

	phaseStart = time.Now()
	readAt := time.Now().UTC()
	listArgs := suppressionListPlanArgs(listFilter, readAt)
	materializedListQuery, materializedListArgs := BuildListFindingsFromWinnersQuery(listFilter, readAt)
	aggregateArgs := suppressionAggregatePlanArgs(aggregateFilter, readAt)
	planQueries := []struct {
		name  string
		query string
		args  []any
	}{
		{"direct_list", ListFindingsQuery, listArgs},
		{"materialized_list", materializedListQuery, materializedListArgs},
		{"aggregate_count", AggregateCountQuery, aggregateArgs},
		{"aggregate_priority_facet", AggregatePriorityCountQuery, aggregateArgs},
		{"explain", ExplainFindingByPublicIDQuery, suppressionExplainPlanArgs(readAt)},
	}
	for _, planQuery := range planQueries {
		first, firstTypes := explainSuppressionQueryPlanAndTypes(t, ctx, db, planQuery.query, planQuery.args...)
		second, secondTypes := explainSuppressionQueryPlanAndTypes(t, ctx, db, planQuery.query, planQuery.args...)
		assertSuppressionPlanShape(t, planQuery.name, first, second, firstTypes, secondTypes)
	}
	t.Logf("phase explain_plan_gates elapsed=%s", time.Since(phaseStart).Round(time.Millisecond))
}

func openSuppressionPathsProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	// Bridge the live-postgres-readiness runner's family DSN onto the
	// generic variable. Local runs keep using ESHU_POSTGRES_TEST_DSN
	// directly; the runner sets only the family pair, and a family DSN
	// without its disposable acknowledgment fails closed (#7553).
	if dsn := strings.TrimSpace(os.Getenv("ESHU_SUPPRESSION_PATHS_PROOF_DSN")); dsn != "" {
		if os.Getenv("ESHU_SUPPRESSION_PATHS_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_SUPPRESSION_PATHS_PROOF_DSN is set without ESHU_SUPPRESSION_PATHS_PROOF_DISPOSABLE=1")
		}
		t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	}
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live #5465 path performance proof")
	}
	now := time.Now()
	testDeadline, hasTestDeadline := t.Deadline()
	proofDeadline := suppressionPathsProofDeadline(now, testDeadline, hasTestDeadline)
	t.Logf("suppression_paths context_budget=%s has_test_deadline=%t",
		proofDeadline.Sub(now).Round(time.Second), hasTestDeadline)
	ctx, cancel := context.WithDeadline(context.Background(), proofDeadline)
	t.Cleanup(cancel)
	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres admin connection: %v", err)
	}
	t.Cleanup(func() { _ = adminDB.Close() })

	// The proof needs the full public authority layout, so the
	// isolation unit is a fresh database (public schema), not an
	// isolated schema: authority migrations refuse non-public schemas.
	databaseName := fmt.Sprintf("suppression_paths_5465_%d_%d", time.Now().UnixNano(), os.Getpid())
	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE "+array.QuoteIdentifier(databaseName)+" TEMPLATE template0"); err != nil {
		t.Fatalf("create proof database: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		_, _ = adminDB.ExecContext(
			cleanupCtx,
			"DROP DATABASE IF EXISTS "+array.QuoteIdentifier(databaseName)+" WITH (FORCE)",
		)
	})

	targetURL, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse ESHU_POSTGRES_TEST_DSN: %v", err)
	}
	targetURL.Path = "/" + databaseName
	targetURL.RawQuery = targetURL.Query().Encode()
	db, err := sql.Open("pgx", targetURL.String())
	if err != nil {
		t.Fatalf("open proof database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping proof database: %v", err)
	}
	return ctx, db
}

func seedSuppressionPathsFacts(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	for _, scope := range []struct {
		scopeID, generationID string
	}{
		{"scope:5465:path-proof", "generation:5465:path-proof"},
		{"operator:vulnerability_suppressions", "generation:5465:path-proof:operator"},
	} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload
) VALUES ($1, 'synthetic', 'synthetic', $1, 'synthetic', $1, NOW(), NOW(),
          'active', $2, '{}'::jsonb)`,
			scope.scopeID,
			scope.generationID,
		); err != nil {
			t.Fatalf("insert scope %s: %v", scope.scopeID, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', NOW(), NOW(), 'active', NOW(), '{}'::jsonb)`,
			scope.generationID,
			scope.scopeID,
		); err != nil {
			t.Fatalf("insert generation %s: %v", scope.generationID, err)
		}
	}

	// The finding write stop refuses reducer_supply_chain_impact_finding
	// fact_records writes on an armed proof database (#10880 PR-C2 k): plant
	// the frozen source and operator rows inside one scoped window. Setting
	// eshu.supply_chain_impact_supports_writer='supports_v1' matches the
	// supports backfill seed pattern so migration 338's FOR EACH ROW old-writer
	// dirty trigger does not upsert the same scope_id row 100,500 times during
	// fixture setup; runSupportsBackfillWithChunk then sweeps and verifies the
	// full corpus from scratch, and the winners rebuild and every read run armed.
	postgresproof.SeedFindingFacts(t, db, func() {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin seed findings tx: %v", err)
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Rollback()
			}
		}()
		if _, err := tx.ExecContext(ctx, `SELECT set_config('eshu.supply_chain_impact_supports_writer', 'supports_v1', true)`); err != nil {
			t.Fatalf("set supports writer seed setting: %v", err)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence,
  source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT
  'fact:source:' || lpad(n::text, 6, '0'),
  'scope:5465:path-proof',
  'generation:5465:path-proof',
  'reducer_supply_chain_impact_finding',
  'stable:source:' || lpad(n::text, 6, '0'),
  '1.0.0', 'synthetic', 1, 'observed', 'synthetic',
  'source:' || lpad(n::text, 6, '0'), NOW(), NOW(),
  jsonb_build_object(
    'finding_id', 'finding:' || lpad(((n + 1) / 2)::text, 6, '0'),
    'cve_id', 'CVE-2026-' || lpad(((n + 1) / 2)::text, 5, '0'),
    'package_id', 'pkg:npm/example-' || lpad(((n + 1) / 2)::text, 5, '0') || '@1.0.0',
    'repository_id', 'repository:r_' || lpad(((n + 1) / 2)::text, 5, '0'),
    'impact_status', 'affected_exact',
    'detection_profile', 'precise',
    'observed_version', '1.0.0',
    'match_reason', 'npm_semver_affected_range',
    'cvss_score', 8.0,
    'priority_score', '50',
    'priority_bucket', 'high',
    'suppression_state', 'active',
    'suppression', jsonb_build_object('state', 'active'),
    'service_ids', '[]'::jsonb,
    'workload_ids', '[]'::jsonb,
    'environments', '[]'::jsonb,
    'evidence_fact_ids', '[]'::jsonb
  ), fact_domain_family('reducer_supply_chain_impact_finding')
FROM generate_series(1, $1::integer) AS n`,
			suppressionPathsSourceRows,
		); err != nil {
			t.Fatalf("seed source findings: %v", err)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence,
  source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT
  'fact:operator:' || lpad(n::text, 6, '0'),
  'operator:vulnerability_suppressions',
  'generation:5465:path-proof:operator',
  'reducer_supply_chain_impact_finding',
  'stable:operator:' || lpad(n::text, 6, '0'),
  '1.0.0', 'synthetic', 1, 'operator', 'eshu_policy',
  'operator:' || lpad(n::text, 6, '0'), NOW(), NOW(),
  jsonb_build_object(
    'finding_id', 'finding:' || lpad(n::text, 6, '0'),
    'cve_id', 'CVE-2026-' || lpad(n::text, 5, '0'),
    'package_id', 'pkg:npm/example-' || lpad(n::text, 5, '0') || '@1.0.0',
    'repository_id', 'repository:r_' || lpad(n::text, 5, '0'),
    'impact_status', 'affected_exact',
    'detection_profile', 'precise',
    'observed_version', '1.0.0',
    'match_reason', 'npm_semver_affected_range',
    'cvss_score', 8.0,
    'priority_score', '50',
    'priority_bucket', 'high',
    'suppression_state', 'ignored',
    'suppression', jsonb_build_object(
      'state', 'ignored',
      'suppression_id', 'suppression:' || lpad(n::text, 6, '0'),
      'expires_at', '2099-01-01T00:00:00Z',
      'reason', 'synthetic performance proof'
    ),
    'service_ids', '[]'::jsonb,
    'workload_ids', '[]'::jsonb,
    'environments', '[]'::jsonb,
    'evidence_fact_ids', '[]'::jsonb
  ), fact_domain_family('reducer_supply_chain_impact_finding')
FROM generate_series(1, $1::integer) AS n`,
			suppressionPathsOperatorRows,
		); err != nil {
			t.Fatalf("seed operator findings: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit seed findings tx: %v", err)
		}
		committed = true
	})
	if _, err := db.ExecContext(ctx, `
ANALYZE fact_records;
ANALYZE ingestion_scopes;
ANALYZE scope_generations;`); err != nil {
		t.Fatalf("analyze suppression path facts: %v", err)
	}
}
