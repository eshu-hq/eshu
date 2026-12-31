// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openStage2B1LiveDB(tb testing.TB, prefix string) (context.Context, *sql.DB) {
	tb.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		tb.Skip("set ESHU_POSTGRES_DSN to run #11943 Stage 2B-1 live PG18 proof")
	}
	database := postgresproof.OpenIsolatedSchema(tb, dsn, prefix, func(ctx context.Context, db *sql.DB) error {
		sqldb := postgres.SQLDB{DB: db}
		if err := postgres.ApplyBootstrapWithOptions(ctx, sqldb, postgres.BootstrapOptions{
			DeferContentSearchIndexes: true,
			Logger:                    slog.New(slog.DiscardHandler),
		}); err != nil {
			return fmt.Errorf("apply isolated bootstrap: %w", err)
		}
		// Supports table readiness marker at contract version 1 (already ready on
		// freshly migrated schemas) plus empty scanner authority stubs that the
		// winners query LEFT JOINs.
		_, err := db.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at, updated_at)
VALUES ('supply_chain_impact_finding_supports_v1', 1, NOW(), NOW())
ON CONFLICT (marker_name) DO UPDATE SET completed_at = NOW(), updated_at = NOW();
CREATE TABLE IF NOT EXISTS scanner_image_result_fact_associations (finding_fact_id TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS scanner_image_result_fact_classifications (finding_fact_id TEXT PRIMARY KEY, source_class TEXT NOT NULL, lifecycle TEXT NOT NULL);`)
		return err
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	tb.Cleanup(cancel)
	return ctx, database
}

func seedScopeGen(tb testing.TB, ctx context.Context, db *sql.DB, scopeID, scopeKind, sourceSystem, genID, commitSHA string, isDelta bool, deltaBaselineSHA string, activate bool) {
	tb.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
    observed_at, ingested_at, status, active_generation_id, payload
)
VALUES ($1, $2, $3, $1, $3, 'p0', NOW(), NOW(), 'active', NULL, '{}'::jsonb)
ON CONFLICT (scope_id) DO NOTHING`, scopeID, scopeKind, sourceSystem); err != nil {
		tb.Fatalf("seed scope %s: %v", scopeID, err)
	}
	status := "superseded"
	if activate {
		status = "active"
		if _, err := db.ExecContext(ctx, `
UPDATE scope_generations SET status = 'superseded', superseded_at = NOW()
WHERE scope_id = $1 AND status = 'active' AND generation_id <> $2`, scopeID, genID); err != nil {
			tb.Fatalf("supersede prior generation %s: %v", scopeID, err)
		}
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, status, observed_at, ingested_at, activated_at,
    source_commit_sha, is_delta, delta_baseline_commit_sha, delta_union_base_commit_sha
)
VALUES ($1, $2, 'snapshot', $3, NOW(), NOW(), NOW(), NULLIF($4, ''), $5, NULLIF($6, ''), NULLIF($6, ''))
ON CONFLICT (generation_id) DO UPDATE SET status = EXCLUDED.status, activated_at = NOW()`,
		genID, scopeID, status, commitSHA, isDelta, deltaBaselineSHA); err != nil {
		tb.Fatalf("seed generation %s/%s: %v", scopeID, genID, err)
	}
	if activate {
		if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, genID); err != nil {
			tb.Fatalf("activate generation %s/%s: %v", scopeID, genID, err)
		}
	}
}

func seedFact(tb testing.TB, ctx context.Context, db *sql.DB, scopeID, genID, factID, factKind, sourceSystem string, payload map[string]any, tombstone bool) {
	tb.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		tb.Fatalf("marshal payload %s: %v", factID, err)
	}
	schemaVersion, ok := facts.SchemaVersion(factKind)
	if !ok || strings.TrimSpace(schemaVersion) == "" {
		schemaVersion = "1.0.0"
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
    collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload
)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, $5, $6, 1, 1.0, $6, $1, NOW(), NOW(), $7, $8::jsonb)
ON CONFLICT (domain_family, fact_id) DO UPDATE SET payload = EXCLUDED.payload, is_tombstone = EXCLUDED.is_tombstone`,
		factID, scopeID, genID, factKind, schemaVersion, sourceSystem, tombstone, string(raw)); err != nil {
		tb.Fatalf("seed fact %s (%s): %v", factID, factKind, err)
	}
}

func newImpactHandler(
	database *sql.DB,
	instruments *telemetry.Instruments,
	backfillEnabled, assetOwned, cutover bool,
) (supplychaincore.SupplyChainImpactHandler, supplychainindex.Store, supplyfanout.SupplyChainImpactFanOutStore) {
	sqldb := postgres.SQLDB{DB: database}
	factStore := factstore.NewFactStore(sqldb)
	fanOut := supplyfanout.SupplyChainImpactFanOutStore{
		DB:          sqldb,
		Beginner:    sqldb,
		LeaseOwner:  "stage2b1-test",
		Instruments: instruments,
	}
	idxStore := supplychainindex.NewStore(sqldb).
		WithInstruments(instruments).
		WithManifestReader(fanOut)
	writer := supplychaincore.PostgresSupplyChainImpactWriter{
		DB:          supplywinners.SupplyChainImpactBeginner{Beginner: sqldb, Instruments: instruments},
		Instruments: instruments,
	}
	handler := supplychaincore.SupplyChainImpactHandler{
		FactLoader:                      factStore,
		AuthorizedEvidenceLoader:        supplyimpact.NewAuthorizedSupplyChainImpactEvidenceLoader(sqldb, factstore.AuthorizedImpactFactStoreSeams()),
		RequireAuthorizedEvidenceLoader: true,
		Writer:                          writer,
		FencingTokenIssuer:              supplywinners.PostgresSupplyChainImpactFencingTokenIssuer{DB: sqldb},
		FanOut:                          fanOut,
		AssetDirtyTriggers:              supplyfanout.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb).WithInstruments(instruments),
		CatalogAssetIndex:               idxStore,
		AssetIndexBackfillEnabled:       backfillEnabled,
		AssetOwnedEvaluationEnabled:     assetOwned,
		VulnIntelCutoverEnabled:         cutover,
		CriteriaExpansionBound:          &supplychaincore.SupplyChainImpactCriteriaExpansionBound{},
		PackageExpansionBound:           &supplychaincore.SupplyChainImpactPackageExpansionBound{},
		Instruments:                     instruments,
		Now:                             func() time.Time { return time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC) },
	}
	return handler, idxStore, fanOut
}

func runStage2B1BackfillAndDrain(tb testing.TB, ctx context.Context, database *sql.DB, idxStore supplychainindex.Store, chunkSize int) {
	tb.Helper()
	sqldb := postgres.SQLDB{DB: database}
	ownerV2 := supplyevidence.SupplyChainImpactOwnerScopeFill{
		DB:         sqldb,
		MarkerName: supplyevidence.SupplyChainImpactOwnerScopeFillV2Marker,
	}
	triggerStore := supplyfanout.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb)
	fanOut := supplyfanout.SupplyChainImpactFanOutStore{DB: sqldb, Beginner: sqldb, LeaseOwner: "stage2b1-backfill-drain"}
	consumer := supplyfanout.SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       triggerStore,
		Reopener:                    fanOut,
		BatchSize:                   50,
		LeaseDuration:               30 * time.Second,
		AssetOwnedEvaluationEnabled: true,
	}
	runner := supplychainindex.BackfillRunner{
		Store:                       idxStore,
		ChunkSize:                   chunkSize,
		AssetOwnedEvaluationEnabled: true,
		ExtractVulnCatalogKeys:      supplychaincore.ExtractVulnCatalogKeys,
		ExtractAssetKeys:            supplychaincore.ExtractAssetKeys,
		OwnerScopeV2Fn: func(stepCtx context.Context) (bool, int64, error) {
			rep, err := ownerV2.RunStep(stepCtx)
			return rep.Complete, rep.Filled, err
		},
	}
	for i := 0; i < 60; i++ {
		rep, err := runner.RunStep(ctx)
		if err != nil {
			tb.Fatalf("BackfillRunner.RunStep(%d) error = %v", i, err)
		}
		for d := 0; d < 20; d++ {
			b, err := consumer.ProcessBatch(ctx, fmt.Sprintf("drain-%d-%d", i, d))
			if err != nil {
				tb.Fatalf("consumer.ProcessBatch(%d,%d) error = %v", i, d, err)
			}
			if b.Claimed == 0 {
				break
			}
		}
		if _, err := database.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'succeeded',
    lease_owner = NULL,
    claim_until = NULL,
    payload = payload - 'stage2b1_backfill',
    updated_at = NOW()
WHERE stage = 'reducer'
  AND domain = 'supply_chain_impact'
  AND status IN ('pending', 'claimed', 'running', 'retrying')
  AND payload->>'stage2b1_backfill' = 'true'`); err != nil {
			tb.Fatalf("complete stage2b1 backfill work items: %v", err)
		}
		if rep.Complete {
			return
		}
	}
	tb.Fatal("runStage2B1BackfillAndDrain did not reach completion")
}

func seedClaimedWorkItem(tb testing.TB, ctx context.Context, db *sql.DB, workItemID, scopeID, genID string) time.Time {
	tb.Helper()
	claimedAt := time.Date(2026, 12, 5, 11, 59, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'succeeded', lease_owner = NULL, claim_until = NULL, updated_at = NOW()
WHERE scope_id = $1 AND stage = 'reducer' AND domain = 'supply_chain_impact'
  AND status IN ('claimed', 'running') AND work_item_id <> $2`, scopeID, workItemID); err != nil {
		tb.Fatalf("retire prior claimed work item %s: %v", workItemID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
    lease_owner, claim_until, last_attempt_at, visible_at, created_at, updated_at, payload
)
VALUES ($1, $2, $3, 'reducer', 'supply_chain_impact', 'running', 1, 'stage2b1-test', NOW() + INTERVAL '5 minutes', $4, NOW(), NOW(), NOW(), '{}'::jsonb)
ON CONFLICT (work_item_id) DO UPDATE
SET status = 'running',
    lease_owner = 'stage2b1-test',
    claim_until = NOW() + INTERVAL '5 minutes',
    last_attempt_at = $4,
    updated_at = NOW()`, workItemID, scopeID, genID, claimedAt); err != nil {
		tb.Fatalf("seed claimed work item %s: %v", workItemID, err)
	}
	return claimedAt
}

func runImpactIntent(tb testing.TB, ctx context.Context, db *sql.DB, h supplychaincore.SupplyChainImpactHandler, scopeID, genID string, payload map[string]any) reducercontract.Result {
	tb.Helper()
	intentID := "intent:" + scopeID + ":" + genID
	claimedAt := seedClaimedWorkItem(tb, ctx, db, intentID, scopeID, genID)
	res, err := h.Handle(ctx, reducercontract.Intent{
		IntentID:     intentID,
		Domain:       reducercontract.DomainSupplyChainImpact,
		ScopeID:      scopeID,
		GenerationID: genID,
		SourceSystem: "test",
		ClaimedAt:    &claimedAt,
		Payload:      payload,
	})
	if err != nil {
		tb.Fatalf("Handle(%s/%s) error = %v", scopeID, genID, err)
	}
	return res
}

func rebuildWinners(tb testing.TB, ctx context.Context, database *sql.DB) {
	tb.Helper()
	store := supplywinners.SupplyChainImpactWinnersStore{DB: postgres.SQLDB{DB: database}}
	if _, err := store.ResweepWinners(ctx); err != nil {
		tb.Fatalf("ResweepWinners() error = %v", err)
	}
}

func explainAnalyze(tb testing.TB, ctx context.Context, database *sql.DB, query string, args ...any) string {
	tb.Helper()
	rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		tb.Fatalf("EXPLAIN (ANALYZE, BUFFERS): %v\nSQL:\n%s", err, query)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			tb.Fatalf("scan explain line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		tb.Fatalf("explain rows err: %v", err)
	}
	return strings.Join(lines, "\n")
}

// suppress unused import if facts isn't referenced directly in helpers.
var _ = facts.Envelope{}
