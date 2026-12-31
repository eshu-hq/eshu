// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/recovery"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/targeted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type (
	targetedDiffPair                 = testfixtures.TargetedDiffPair
	SQLDB                            = postgres.SQLDB
	SQLTx                            = postgres.SQLTx
	IngestionStore                   = pgingestion.IngestionStore
	ClaimPlaneFence                  = pgingestion.ClaimPlaneFence
	DeferredMaintenanceBarrierConfig = pgingestion.DeferredMaintenanceBarrierConfig
)

type memoProofFixture struct {
	scopeID  string
	genID    string
	repoID   string
	repoName string
}

var (
	targetedDiffBase                          = testfixtures.TargetedDiffBase
	targetedDiffArmsAt                        = testfixtures.TargetedDiffArmsAt
	ApplyBootstrap                            = postgres.ApplyBootstrap
	NewIngestionStore                         = pgingestion.NewIngestionStore
	NewRelationshipStore                      = pgrel.NewRelationshipStore
	NewRecoveryStore                          = recovery.NewRecoveryStore
	upsertIngestionScope                      = pgingestion.UpsertIngestionScope
	upsertScopeGeneration                     = pgingestion.UpsertScopeGeneration
	openDeferredPartitionMemoProofDB          = testfixtures.OpenDeferredPartitionMemoProofDB
	listActiveStateSnapshotScopesLimitedQuery = pgingestion.ListActiveStateSnapshotScopesLimitedQuery
	unchangedGenerationCandidateQuery         = pgingestion.UnchangedGenerationCandidateQuery
	successorGuardActiveGenerationQuery       = pgingestion.SuccessorGuardActiveGenerationQuery
)

func seedMemoProofScopesAndFacts(t *testing.T, ctx context.Context, db *sql.DB,
	fixtures []memoProofFixture, crossRefs map[string]string, base time.Time,
) {
	shared := make([]testfixtures.MemoProofFixture, len(fixtures))
	for i, fixture := range fixtures {
		shared[i] = testfixtures.MemoProofFixture{
			ScopeID: fixture.scopeID, GenID: fixture.genID,
			RepoID: fixture.repoID, RepoName: fixture.repoName,
		}
	}
	testfixtures.SeedMemoProofScopesAndFacts(t, ctx, db, shared, crossRefs, base)
}

const (
	targetedGCPScope                    = testfixtures.TargetedGCPScope
	targetedCatalogBaselineQuery        = targeted.CatalogBaselineQuery
	deferredPartitionMemoProofSchemaSQL = testfixtures.DeferredPartitionMemoProofSchemaSQL
)

func openIsolatedBootstrapSchema(t *testing.T, dsn, optIn, prefix string) *sql.DB {
	t.Helper()
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, dsn, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database}); err != nil {
			return fmt.Errorf("apply bootstrap schema: %w", err)
		}
		return nil
	})
	return database
}

func targetedDiffReopenDomains() []string {
	return append([]string{"deployment_mapping", "code_import_repo_edge"}, pgingestion.CrossScopeCorrelationReopenDomains()...)
}

func newTargetedDiffPair(t *testing.T) *targetedDiffPair {
	t.Helper()
	open := func(t *testing.T, dsn, prefix string) *sql.DB {
		return openIsolatedBootstrapSchema(t, dsn, os.Getenv("ESHU_TARGETED_MAINTENANCE_PROOF_DISPOSABLE"), prefix)
	}
	return testfixtures.NewTargetedDiffPair(t, testfixtures.TargetedMaintenanceProofDSN(t),
		open, targetedDiffReopenDomains(),
		func(ctx context.Context, database *sql.DB, at time.Time) error {
			return targetedDiffStore(database, at).BackfillAllRelationshipEvidence(ctx, nil, nil)
		})
}

func targetedDiffStore(database *sql.DB, now time.Time) pgingestion.IngestionStore {
	store := pgingestion.NewIngestionStoreWithMaintenanceConfig(postgres.SQLDB{DB: database}, 0, 1)
	store.Now = func() time.Time { return now }
	return store
}

func workIDs(generationID string, domains ...string) []string {
	if len(domains) == 0 {
		domains = targetedDiffReopenDomains()
	}
	return testfixtures.WorkIDs(generationID, domains)
}

func seedTargetedCorpus(p *targetedDiffPair) {
	p.T.Helper()
	testfixtures.SeedTargetedCorpus(p)
}

func countMemoRows(t *testing.T, ctx context.Context, db *sql.DB) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM deferred_backfill_partition_memo").Scan(&count); err != nil {
		t.Fatalf("count memo rows: %v", err)
	}
	return count
}

func evidenceEdgeSet(t *testing.T, ctx context.Context, db *sql.DB) map[string]bool {
	t.Helper()
	rows, err := db.QueryContext(ctx, "SELECT source_repo_id, target_repo_id FROM relationship_evidence_facts")
	if err != nil {
		t.Fatalf("query evidence edges: %v", err)
	}
	defer func() { _ = rows.Close() }()
	edges := make(map[string]bool)
	for rows.Next() {
		var source, target string
		if err := rows.Scan(&source, &target); err != nil {
			t.Fatalf("scan evidence edge: %v", err)
		}
		edges[source+"->"+target] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate evidence edges: %v", err)
	}
	return edges
}

func openReducerFairnessClaimerDB(t *testing.T, _ context.Context, targetDSN string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", targetDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func openReducerFairnessDBWithSchema(t *testing.T, ctx context.Context, dsn string) (*sql.DB, string) {
	t.Helper()
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget fairness proof DSN: %v", err)
	}
	template := postgresproof.OpenBootstrapTemplate(t, admin,
		reducerFairnessProofOptIn(t, dsn), 5*time.Minute,
		postgresproof.FlavourPublicWithoutContentSearchIndexes,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	_, database := postgresproof.OpenBootstrapTemplateClone(t, admin,
		reducerFairnessProofOptIn(t, dsn), 5*time.Minute, template)
	var dbName string
	if err := database.QueryRowContext(ctx, "SELECT current_database()").Scan(&dbName); err != nil {
		t.Fatalf("read proof database: %v", err)
	}
	target, err := postgresproof.WithDatabase(admin, dbName)
	if err != nil {
		t.Fatalf("target fairness proof database: %v", err)
	}
	return database, target
}

func reducerDomainFairnessDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

func reducerFairnessProofOptIn(t *testing.T, dsn string) string {
	t.Helper()
	if family := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); family != "" && dsn == family {
		if os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_REDUCER_FAIRNESS_PROOF_DSN is set without ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE=1")
		}
		return "1"
	}
	return os.Getenv("ESHU_POSTGRES_DISPOSABLE")
}

func newDeltaUnionTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func listDeployableUnitReopenCandidates(ctx context.Context, queryer db.Queryer, domain string) ([]string, int, error) {
	rows, err := queryer.QueryContext(ctx, backfill.ListDeployableUnitReopenCandidatesQuery, domain)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	return backfill.ScanDeployableUnitReopenCandidates(rows)
}

func seedContainerImageIdentityAckScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES (
    $1, 'repository', 'git', $1, 'reducer', $1,
    clock_timestamp(), clock_timestamp(), 'active'
)`, scopeID); err != nil {
		t.Fatalf("seed ACK attempt fence scope: %v", err)
	}
}

func seedContainerImageIdentityAckGeneration(t *testing.T, ctx context.Context, db *sql.DB, scopeID, generationID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta,
    observed_at, ingested_at, status
) VALUES (
    $2, $1, 'synthetic', FALSE,
    clock_timestamp(), clock_timestamp(), 'active'
)`, scopeID, generationID); err != nil {
		t.Fatalf("seed ACK attempt fence generation %s: %v", generationID, err)
	}
}

func factCrossBatchFencingProofDSN() string {
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

func readFactCrossBatchFencingRow(t *testing.T, ctx context.Context, db *sql.DB, factID string) (int64, string) {
	t.Helper()
	var fencingToken int64
	var payload []byte
	if err := db.QueryRowContext(
		ctx,
		`SELECT fencing_token, payload::text FROM fact_records WHERE fact_id = $1`, factID,
	).Scan(&fencingToken, &payload); err != nil {
		t.Fatalf("read fact row %q: %v", factID, err)
	}
	return fencingToken, string(payload)
}

type claimFenceFakePinner struct {
	mu      sync.Mutex
	calls   int
	results []error
}

func (p *claimFenceFakePinner) PinClaimForCommit(
	_ context.Context, claimID string, _ int64, _, _, _ string, _ time.Time,
) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if len(p.results) > 0 {
		index := min(p.calls-1, len(p.results)-1)
		if err := p.results[index]; err != nil {
			return "", err
		}
	}
	return "commit-" + claimID, nil
}

type claimFenceCodedError struct{ code string }

func (e claimFenceCodedError) Error() string { return "claim-plane pin: " + e.code }

func claimFenceTestCode(err error) string {
	var coded claimFenceCodedError
	if errors.As(err, &coded) {
		return coded.code
	}
	return ""
}

func claimFenceTestScope(id string) scope.IngestionScope {
	return scope.IngestionScope{
		ScopeID: id, SourceSystem: "pagerduty", ScopeKind: scope.KindRepository,
		CollectorKind: scope.CollectorPagerDuty, PartitionKey: id,
	}
}

func claimFenceTestGeneration(scopeID, generationID string, at time.Time) scope.ScopeGeneration {
	return scope.ScopeGeneration{
		GenerationID: generationID, ScopeID: scopeID, ObservedAt: at, IngestedAt: at,
		Status: scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot,
	}
}

func claimFenceTestMutation(scopeID, generationID, claimID string, token int64) workflow.ClaimMutation {
	return workflow.ClaimMutation{
		WorkItemID: "pagerduty:i1:" + generationID, ClaimID: claimID, FencingToken: token,
		OwnerID: "owner", LeaseDuration: time.Minute, ObservedAt: time.Date(2026, time.November, 2, 12, 0, 0, 0, time.UTC),
		ScopeID: scopeID, SourceRunID: generationID, GenerationID: generationID,
	}
}
