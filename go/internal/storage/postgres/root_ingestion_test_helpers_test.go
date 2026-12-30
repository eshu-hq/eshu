// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	factstreaming "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/streaming"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/activation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/reopen"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/phase"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type (
	IngestionStore           = pgingestion.IngestionStore
	ClaimPlaneFence          = pgingestion.ClaimPlaneFence
	OwedPartition            = pgingestion.OwedPartition
	RepoReopenPendingDrainer = pgingestion.RepoReopenPendingDrainer
	SuccessorPrior           = pgingestion.SuccessorPrior
)

type memoProofFixture struct {
	scopeID  string
	genID    string
	repoID   string
	repoName string
}

var (
	NewIngestionStore                       = pgingestion.NewIngestionStore
	NewIngestionStoreWithMaintenanceConfig  = pgingestion.NewIngestionStoreWithMaintenanceConfig
	NewGenerationFreshnessCheck             = pgingestion.NewGenerationFreshnessCheck
	NewPriorGenerationCheck                 = pgingestion.NewPriorGenerationCheck
	NewPriorGenerationID                    = pgingestion.NewPriorGenerationID
	CrossScopeCorrelationReopenDomains      = pgingestion.CrossScopeCorrelationReopenDomains
	newSuccessorObserver                    = pgingestion.NewSuccessorObserver
	upsertIngestionScope                    = pgingestion.UpsertIngestionScope
	upsertIngestionScopeQuery               = pgingestion.UpsertIngestionScopeQuery
	listLatestRelationshipFactRecordsQuery  = pgingestion.ListLatestRelationshipFactRecordsQuery
	reprojectActiveGenerationQuery          = pgingestion.ReprojectActiveGenerationQuery
	uncoveredProjectionWritersQuery         = pgshared.UncoveredProjectionWritersQuery
	fencePrecheckGenerationsQuery           = retirementstore.FencePrecheckGenerationsQuery
	fencePrecheckReducerRowsQuery           = retirementstore.FencePrecheckReducerRowsQuery
	graphProjectionPhaseStateSchemaSQL      = pgshared.GraphProjectionPhaseStateSchemaSQL
	GraphProjectionPhaseStateSchemaSQL      = func() string { return pgshared.GraphProjectionPhaseStateSchemaSQL }
	lookupGraphProjectionPhaseStateBatchSQL = phase.LookupGraphProjectionPhaseStateBatchSQL
	producerEvidenceFactKindsFromFilter     = activation.ProducerEvidenceFactKindsFromFilter
	insertMaintenanceReopenOwedQuery        = reopen.InsertMaintenanceReopenOwedQuery
	unchangedGenerationCandidateQuery       = pgingestion.UnchangedGenerationCandidateQuery
	deferredPartitionProofSchemaSQL         = testfixtures.DeferredPartitionProofSchemaSQL
	openProjectedCommitProof                = func(t *testing.T, scopeID string, generations []proofGeneration) (IngestionStore, *sql.DB) {
		return openProjectedCommitProofHelper(t, scopeID, generations)
	}
)

const (
	columnsPerPackageManifestConsumptionKeyRow     = factkeys.ColumnsPerPackageManifestConsumptionKeyRow
	columnsPerRelationshipReferenceCandidateKeyRow = factkeys.ColumnsPerRelationshipReferenceCandidateKeyRow
	deferredMaintenanceBarrierLockKey              = int64(0x45534855444d42)
	backfillDeferredSpanName                       = "relationship.backfill_deferred"
	fingerprintGateLeaseOwner                      = "fingerprint-gate-proof"
)

var (
	catalogFakeObservedAt           = time.Date(2026, time.June, 22, 11, 0, 0, 0, time.UTC)
	producerEvidenceFactKindPattern = regexp.MustCompile(`fact_kind\s+IN\s*\(([^)]*)\)|fact_kind\s*=\s*'([^']*)'`)
)

func stringSlicesEqual(a, b []string) bool {
	return slices.Equal(a, b)
}

func newEnqueueInstruments(t *testing.T) (*telemetry.Instruments, sdkmetric.Reader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func assertCounterPresentWithLabels(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[string]string) {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				match := true
				for wantKey, wantVal := range want {
					gotVal, ok := dp.Attributes.Value(attribute.Key(wantKey))
					if !ok || gotVal.AsString() != wantVal {
						match = false
						break
					}
				}
				if match {
					return
				}
			}
		}
	}
	t.Fatalf("counter %q absent or missing labels %v in collected metrics", name, want)
}

func counterTotal(rm metricdata.ResourceMetrics, name string) int64 {
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				total += dp.Value
			}
		}
	}
	return total
}

func fakeAcceptedFactIDRows(args []any) [][]any {
	rows := make([][]any, 0, len(args)/factstreaming.ColumnsPerFactRow)
	for off := 0; off < len(args); off += factstreaming.ColumnsPerFactRow {
		rows = append(rows, []any{args[off].(string)})
	}
	return rows
}

func deferredFanInFakeTx(generationID string) *fakeTx {
	return &fakeTx{queryResponses: []queueFakeRows{{rows: [][]any{{generationID, "active"}}}}}
}

func checkFilterDerivationCoversEveryMention(filter string) error {
	matches := producerEvidenceFactKindPattern.FindAllStringIndex(filter, -1)
	if len(matches) == 0 {
		return errors.New("derivation pattern matched nothing in the identity filter")
	}
	covered := func(at int) bool {
		for _, span := range matches {
			if at >= span[0] && at < span[1] {
				return true
			}
		}
		return false
	}
	rest, base := filter, 0
	for {
		at := strings.Index(rest, "fact_kind")
		if at < 0 {
			break
		}
		pos := base + at
		ctx := rest[at:]
		if len(ctx) > 60 {
			ctx = ctx[:60]
		}
		if !covered(pos) {
			return fmt.Errorf("fact_kind mention at offset %d is outside the derivation pattern: %q", pos, ctx)
		}
		after := rest[at+len("fact_kind"):]
		trimmed := strings.TrimLeft(after, " \t\n")
		positive := strings.HasPrefix(trimmed, "=") ||
			(strings.HasPrefix(trimmed, "IN") && len(trimmed) > 2 &&
				(trimmed[2] == '(' || trimmed[2] == ' ' || trimmed[2] == '\t' || trimmed[2] == '\n'))
		if !positive {
			return fmt.Errorf("fact_kind mention at offset %d uses an operator the derivation cannot express positively: %q", pos, ctx)
		}
		rest = rest[at+len("fact_kind"):]
		base += at + len("fact_kind")
	}
	return nil
}

func contentFactRow(factID, scopeID, generationID, factKind string, payload string) []any {
	return []any{
		factID, scopeID, generationID, factKind,
		"stable-" + factID, "v1", "git", int64(1), "high",
		"git", "src-" + factID, "", "", time.Unix(0, 0).UTC(), false, []byte(payload),
	}
}

type guardDecisionKey struct{ kind, rule, outcome string }

func guardDecisions(t *testing.T, reader *sdkmetric.ManualReader) map[guardDecisionKey]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	out := map[guardDecisionKey]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_ingestion_successor_guard_decisions_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("decisions counter data type = %T, want Int64 sum", m.Data)
			}
			for _, point := range sum.DataPoints {
				key := guardDecisionKey{}
				for _, kv := range point.Attributes.ToSlice() {
					switch string(kv.Key) {
					case telemetry.MetricDimensionKind:
						key.kind = kv.Value.AsString()
					case telemetry.MetricDimensionRule:
						key.rule = kv.Value.AsString()
					case telemetry.MetricDimensionOutcome:
						key.outcome = kv.Value.AsString()
					}
				}
				out[key] += point.Value
			}
		}
	}
	return out
}

func findEndedSpan(t *testing.T, ended []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	var match sdktrace.ReadOnlySpan
	for _, span := range ended {
		if span.Name() != name {
			continue
		}
		if match != nil {
			t.Fatalf("found more than one %q span", name)
		}
		match = span
	}
	if match == nil {
		t.Fatalf("no %q span recorded", name)
	}
	return match
}

func spanIntAttr(t *testing.T, span sdktrace.ReadOnlySpan, key string) int64 {
	t.Helper()
	for _, attr := range span.Attributes() {
		if string(attr.Key) == key {
			return attr.Value.AsInt64()
		}
	}
	t.Fatalf("span %q missing attribute %q", span.Name(), key)
	return 0
}

func recordingTracer() (*tracetest.SpanRecorder, trace.Tracer) {
	recorder := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)).Tracer("test")
	return recorder, tracer
}

type proofGeneration struct {
	id          string
	isDelta     bool
	status      string
	sha         string
	ingestedAt  time.Time
	activatedAt *time.Time
}

func proofTime(value time.Time) *time.Time { return &value }

func openProjectedCommitProofHelper(t *testing.T, scopeID string, generations []proofGeneration) (IngestionStore, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN to a disposable Postgres database")
	}
	database := openLivenessProofDB(t, dsn)
	provisionLivenessSchema(t, database, `
CREATE INDEX IF NOT EXISTS scope_generations_scope_idx
    ON scope_generations (scope_id, status, ingested_at DESC);
CREATE INDEX IF NOT EXISTS scope_generations_scope_latest_lookup_idx
    ON scope_generations (scope_id, ingested_at DESC, generation_id DESC);
CREATE UNIQUE INDEX IF NOT EXISTS scope_generations_active_scope_idx
    ON scope_generations (scope_id)
    WHERE status = 'active';
`)
	ctx := context.Background()
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES ($1, 'repository', 'git', $1, 'git', $1, now(), now(), 'active')`, scopeID); err != nil {
		t.Fatalf("seed scope: %v", err)
	}
	for _, generation := range generations {
		var activatedAt any
		if generation.activatedAt != nil {
			activatedAt = *generation.activatedAt
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta, status,
    source_commit_sha, observed_at, ingested_at, activated_at
) VALUES ($1, $2, 'snapshot', $3, $4, $5, $6, $6, $7)`,
			generation.id, scopeID, generation.isDelta, generation.status, generation.sha, generation.ingestedAt, activatedAt); err != nil {
			t.Fatalf("seed generation %s: %v", generation.id, err)
		}
		if generation.status == string(scope.GenerationStatusActive) {
			if _, err := database.ExecContext(ctx,
				`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`,
				scopeID, generation.id); err != nil {
				t.Fatalf("activate scope %s: %v", scopeID, err)
			}
		}
	}
	store := NewIngestionStore(SQLDB{DB: database})
	return store, database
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

func ingestionTxLockSplitProofDSN(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #4451 ingestion TX/lock-split live Postgres proof")
	}
	return dsn
}

func openIngestionTxLockSplitProofSchema(t *testing.T, dsn string) (*sql.DB, string) {
	t.Helper()
	schemaName := fmt.Sprintf("ingestion_tx_lock_split_proof_%d", time.Now().UnixNano())
	ctx := context.Background()
	db := openIngestionTxLockSplitProofSchemaConn(t, ctx, dsn, schemaName)
	postgresproof.InstallTrigramExtension(ctx, t, db)
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap schema: %v", err)
	}
	return db, schemaName
}

func openIngestionTxLockSplitProofSchemaConn(t *testing.T, ctx context.Context, dsn, schemaName string) *sql.DB {
	t.Helper()
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse postgres dsn: %v", err)
	}
	config.RuntimeParams["search_path"] = schemaName + ", public"
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping postgres: %v", err)
	}
	return db
}

func openIngestionTxLockSplitProofClaimerDB(t *testing.T, ctx context.Context, dsn, schemaName string) *sql.DB {
	t.Helper()
	return openIngestionTxLockSplitProofSchemaConn(t, ctx, dsn, schemaName)
}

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

func countEvidenceRows(t *testing.T, ctx context.Context, db *sql.DB) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM relationship_evidence_facts").Scan(&count); err != nil {
		t.Fatalf("count evidence rows: %v", err)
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

func workItemStatus(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) string {
	t.Helper()
	var status string
	if err := db.QueryRowContext(ctx,
		"SELECT status FROM fact_work_items WHERE work_item_id = $1", workItemID).Scan(&status); err != nil {
		t.Fatalf("read status for work item %q: %v", workItemID, err)
	}
	return status
}

type countingCatalogDB struct {
	mu                      sync.Mutex
	openTx                  int
	catalogQueries          int
	outerCatalogWhileTxOpen bool
	catalogPayloads         [][]byte
}

func (f *countingCatalogDB) Begin(context.Context) (db.Transaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openTx++
	return &catalogTx{database: f}, nil
}

func (f *countingCatalogDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult{}, nil
}

func (f *countingCatalogDB) catalogRows() db.Rows {
	f.catalogQueries++
	rows := make([][]any, 0, len(f.catalogPayloads))
	for i, payload := range f.catalogPayloads {
		rows = append(rows, []any{payload, catalogFakeObservedAt.Add(-time.Duration(i) * time.Minute)})
	}
	return &queueFakeRows{rows: rows}
}

func (f *countingCatalogDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Contains(query, "fact_kind = 'repository'") {
		if f.openTx > 0 {
			f.outerCatalogWhileTxOpen = true
		}
		return f.catalogRows(), nil
	}
	return &queueFakeRows{}, nil
}

type catalogTx struct {
	database  *countingCatalogDB
	committed bool
}

func (t *catalogTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult{}, nil
}

func (t *catalogTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	t.database.mu.Lock()
	defer t.database.mu.Unlock()
	if strings.Contains(query, "fact_kind = 'repository'") {
		return t.database.catalogRows(), nil
	}
	if strings.Contains(query, "INSERT INTO fact_records") && strings.Contains(query, "RETURNING fact_id") {
		return &queueFakeRows{rows: fakeAcceptedFactIDRows(args)}, nil
	}
	if strings.Contains(query, "WITH gate AS") && strings.Contains(query, "INSERT INTO ingestion_scopes") {
		return &queueFakeRows{rows: [][]any{{sql.NullString{}, sql.NullString{}}}}, nil
	}
	return &queueFakeRows{}, nil
}

func (t *catalogTx) Commit() error {
	t.database.mu.Lock()
	defer t.database.mu.Unlock()
	if !t.committed {
		t.committed = true
		t.database.openTx--
	}
	return nil
}

func (t *catalogTx) Rollback() error {
	t.database.mu.Lock()
	defer t.database.mu.Unlock()
	if !t.committed {
		t.committed = true
		t.database.openTx--
	}
	return nil
}

type fingerprintGateScope struct {
	scopeID string
	genID   string
	repoID  string
}

type fingerprintGateClaim struct {
	workItemID string
	claimedAt  time.Time
}

type fingerprintGateWorld struct {
	a, b, c fingerprintGateScope
	at      time.Time
}

func seedFingerprintGateScope(t *testing.T, ctx context.Context, db *sql.DB, scope fingerprintGateScope) {
	t.Helper()
	seedContainerImageIdentityAckScope(t, ctx, db, scope.scopeID)
	advanceFingerprintGateScopeGeneration(t, ctx, db, scope.scopeID, scope.genID)
}

func advanceFingerprintGateScopeGeneration(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
UPDATE scope_generations SET status = 'superseded', superseded_at = clock_timestamp()
WHERE scope_id = $1 AND status = 'active'`, scopeID); err != nil {
		t.Fatalf("supersede active generation of %s: %v", scopeID, err)
	}
	seedContainerImageIdentityAckGeneration(t, ctx, db, scopeID, genID)
	if _, err := db.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, genID); err != nil {
		t.Fatalf("point scope %s at generation %s: %v", scopeID, genID, err)
	}
	if err := pgrel.NewRelationshipStore(SQLDB{DB: db}).ActivateResolutionGeneration(ctx, genID, scopeID); err != nil {
		t.Fatalf("activate relationship generation %s: %v", genID, err)
	}
}

func upsertFingerprintGateDeploysFrom(t *testing.T, ctx context.Context, db *sql.DB, generationID, sourceRepo, targetRepo string) {
	t.Helper()
	_, err := pgrel.NewRelationshipStore(SQLDB{DB: db}).UpsertResolved(ctx, generationID, []relationships.ResolvedRelationship{{
		SourceRepoID:     sourceRepo,
		TargetRepoID:     targetRepo,
		SourceEntityID:   "entity:" + sourceRepo,
		TargetEntityID:   "entity:" + targetRepo,
		RelationshipType: relationships.RelDeploysFrom,
		Confidence:       0.95,
		EvidenceCount:    1,
		Rationale:        "fingerprint gate proof",
		ResolutionSource: relationships.ResolutionSourceInferred,
	}})
	if err != nil {
		t.Fatalf("upsert resolved %s -> %s into %s: %v", sourceRepo, targetRepo, generationID, err)
	}
}

func claimFingerprintGateItem(
	t *testing.T, ctx context.Context, db *sql.DB,
	workItemID, scopeID, genID string, domain reducercontract.Domain, claimedAt time.Time,
) fingerprintGateClaim {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
    lease_owner, claim_until, last_attempt_at, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'reducer', $4, 'running', 1, $5, clock_timestamp() + interval '1 hour', $6, '{}'::jsonb, $6, $6)
ON CONFLICT (work_item_id) DO UPDATE
SET status = 'running', attempt_count = fact_work_items.attempt_count + 1,
    lease_owner = EXCLUDED.lease_owner, claim_until = EXCLUDED.claim_until,
    last_attempt_at = EXCLUDED.last_attempt_at, updated_at = EXCLUDED.updated_at`,
		workItemID, scopeID, genID, string(domain), fingerprintGateLeaseOwner, claimedAt); err != nil {
		t.Fatalf("claim %s: %v", workItemID, err)
	}
	return fingerprintGateClaim{workItemID: workItemID, claimedAt: claimedAt}
}

func readFingerprintGateInput(t *testing.T, ctx context.Context, db *sql.DB, repoIDs []string) reducercontract.ResolvedReadFingerprint {
	t.Helper()
	_, complete, fingerprint, err := pgrel.NewRelationshipStore(SQLDB{DB: db}).
		GetFingerprintedResolvedRelationshipsForReposWithCorpusFence(ctx, repoIDs)
	if err != nil {
		t.Fatalf("fenced resolved read for %v: %v", repoIDs, err)
	}
	if !complete {
		t.Fatalf("fenced resolved read for %v: corpus fence incomplete, fixture must keep it complete", repoIDs)
	}
	return fingerprint
}

func recordFingerprintGateInput(
	ctx context.Context, db *sql.DB, claim fingerprintGateClaim, fingerprint reducercontract.ResolvedReadFingerprint,
) error {
	return pgrel.NewRelationshipStore(SQLDB{DB: db}).
		RecordDeployableUnitReopenFingerprint(ctx, claim.workItemID, claim.claimedAt, fingerprint)
}

func ackFingerprintGateItem(t *testing.T, ctx context.Context, db *sql.DB, workItemID string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'succeeded', lease_owner = NULL, claim_until = NULL, updated_at = $2
WHERE work_item_id = $1`, workItemID, at); err != nil {
		t.Fatalf("ack %s: %v", workItemID, err)
	}
}

func succeedFingerprintGateItem(
	t *testing.T, ctx context.Context, db *sql.DB,
	workItemID string, scope fingerprintGateScope, repoIDs []string, at time.Time,
) {
	t.Helper()
	claim := claimFingerprintGateItem(t, ctx, db, workItemID, scope.scopeID, scope.genID,
		reducer.DomainDeployableUnitCorrelation, at)
	if err := recordFingerprintGateInput(ctx, db, claim, readFingerprintGateInput(t, ctx, db, repoIDs)); err != nil {
		t.Fatalf("record fingerprint for %s: %v", workItemID, err)
	}
	ackFingerprintGateItem(t, ctx, db, workItemID, at)
}

func seedFingerprintGateWorld(t *testing.T, ctx context.Context, db *sql.DB) fingerprintGateWorld {
	t.Helper()
	w := fingerprintGateWorld{
		a:  fingerprintGateScope{scopeID: "git:8283-a", genID: "gen-a-1", repoID: "repo-a"},
		b:  fingerprintGateScope{scopeID: "git:8283-b", genID: "gen-b-1", repoID: "repo-b"},
		c:  fingerprintGateScope{scopeID: "git:8283-c", genID: "gen-c-1", repoID: "repo-c"},
		at: time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour),
	}
	for _, scope := range []fingerprintGateScope{w.a, w.b, w.c} {
		seedFingerprintGateScope(t, ctx, db, scope)
	}
	upsertFingerprintGateDeploysFrom(t, ctx, db, w.b.genID, "repo-b", "repo-a")
	upsertFingerprintGateDeploysFrom(t, ctx, db, w.c.genID, "repo-c", "repo-z")
	succeedFingerprintGateItem(t, ctx, db, "duc-a", w.a, []string{"repo-a"}, w.at)
	succeedFingerprintGateItem(t, ctx, db, "duc-c", w.c, []string{"repo-c"}, w.at)
	return w
}

func listCorpusReopenCandidates(ctx context.Context, queryer db.Queryer, query, domain string) ([]string, int, error) {
	rows, err := queryer.QueryContext(ctx, query, domain)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	return backfill.ScanDeployableUnitReopenCandidates(rows)
}

func fingerprintRowCount(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM deployable_unit_reopen_fingerprints WHERE work_item_id = $1`, workItemID,
	).Scan(&count); err != nil {
		t.Fatalf("count fingerprint rows for %s: %v", workItemID, err)
	}
	return count
}

func fullReconcileStatesEqual(got, want scope.FullReconcileState) bool {
	if got.HasProjectedFull != want.HasProjectedFull ||
		!got.LastProjectedFullAt.Equal(want.LastProjectedFullAt) ||
		got.LastProjectedFullCommitSHA != want.LastProjectedFullCommitSHA ||
		!got.LastStoredFullAt.Equal(want.LastStoredFullAt) ||
		got.HasLatestFull != want.HasLatestFull ||
		!got.LatestFullAt.Equal(want.LatestFullAt) ||
		got.LatestFullStatus != want.LatestFullStatus ||
		got.LatestFullProjected != want.LatestFullProjected ||
		got.LatestFullSourceCommitSHA != want.LatestFullSourceCommitSHA ||
		got.LatestFullWorkLive != want.LatestFullWorkLive ||
		got.ActiveGenerationID != want.ActiveGenerationID ||
		got.ActiveCommitSHA != want.ActiveCommitSHA ||
		got.ActivePreparseIdentity != want.ActivePreparseIdentity ||
		got.ActivePreparseSkips != want.ActivePreparseSkips {
		return false
	}
	return slices.Equal(got.ActiveStreamDroppedPaths, want.ActiveStreamDroppedPaths)
}

var (
	securityAlertReconciliationKeyRows         = factkeys.SecurityAlertReconciliationKeyRows
	refreshSecurityAlertReconciliationKeys     = factkeys.RefreshSecurityAlertReconciliationKeys
	deltaUnionCommitsFor                       = deltachain.CommitsFor
	newFactIDOwnerConflictError                = factstreaming.NewFactIDOwnerConflictError
	recordFactIDOwnerConflict                  = factstreaming.RecordFactIDOwnerConflict
	domainFamilyListLiteral                    = pgshared.DomainFamilyListLiteral
	upsertFactBatchReturningAccepted           = factstreaming.UpsertFactBatchReturningAccepted
	upsertFactBatchClassified                  = factstreaming.UpsertFactBatchClassified
	upsertStreamingFacts                       = factstreaming.UpsertStreamingFacts
	packageManifestConsumptionKeyRows          = factkeys.PackageManifestConsumptionKeyRows
	IsCentralVersionDeclaration                = factkeys.IsCentralVersionDeclaration
	writePackageManifestConsumptionKeys        = factkeys.WritePackageManifestConsumptionKeys
	recordPackageManifestNonASCIINames         = factkeys.RecordPackageManifestNonASCIINames
	packageRegistryIdentityKeyRows             = factkeys.PackageRegistryIdentityKeyRows
	relationshipReferenceCandidateKeyRows      = factkeys.RelationshipReferenceCandidateKeyRows
	deriveRelationshipReferenceCandidateKeyRow = factkeys.DeriveRelationshipReferenceCandidateKeyRow
	refreshRelationshipReferenceCandidateKeys  = factkeys.RefreshRelationshipReferenceCandidateKeys
	guardedFactValuesFor                       = factstreaming.GuardedFactValuesFor
)

func (s FactStore) resolveDeltaBaseAtCommit(ctx context.Context, scopeID, generationID string, commits deltachain.Commits) (string, error) {
	resolved, err := s.resolveDeltaBases(ctx, []deltaBaseRequest{{ScopeID: scopeID, GenerationID: generationID, Commits: commits}})
	if err != nil {
		return "", err
	}
	resolution := resolved[scopeID]
	if resolution.Refused != nil {
		return "", resolution.Refused
	}
	return resolution.BaseID, nil
}

func (s FactStore) resolveDeltaBases(ctx context.Context, requests []deltaBaseRequest) (map[string]deltaBaseResolution, error) {
	overlayReqs := make([]factoverlay.LegacyBaseRequest, len(requests))
	for i, request := range requests {
		overlayReqs[i] = factoverlay.LegacyBaseRequest{
			ScopeID:      request.ScopeID,
			GenerationID: request.GenerationID,
			Commits:      request.Commits,
		}
	}
	resolved, err := factoverlay.ResolveLegacyBases(ctx, s.overlayEnv(), overlayReqs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]deltaBaseResolution, len(resolved))
	for scopeID, resolution := range resolved {
		out[scopeID] = deltaBaseResolution{
			BaseID:   resolution.BaseID,
			Refused:  resolution.Refused,
			ProbeErr: resolution.ProbeErr,
		}
	}
	return out, nil
}

func (s FactStore) countGuardFacts(ctx context.Context, scopeID, generationID string) (pgshared.GuardFactCounts, bool, error) {
	return pgshared.CountGuardFacts(ctx, s.database, s.logger, scopeID, generationID)
}

var lockOrderPattern = regexp.MustCompile(`(?s)ORDER BY ([^\n]+)\n\s*(?:LIMIT [^\n]+\n\s*)?FOR (?:NO KEY )?UPDATE`)

func openNarrowFenceDB(t *testing.T, ctx context.Context) (*sql.DB, string) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #10877 narrowed fence proofs")
	}
	return openReducerFairnessDBWithSchema(t, ctx, dsn)
}

func newWakeMetrics(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("wake"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return instruments, reader
}

type evidenceRecord struct {
	generationID   string
	evidenceKind   string
	relType        string
	sourceRepoID   string
	targetRepoID   string
	sourceEntityID string
	targetEntityID string
	confidence     float64
	rationale      string
	details        map[string]any
}

func nullableToString(v any) string {
	if v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

func parseJSONBytes(v any) map[string]any {
	b, ok := v.([]byte)
	if !ok {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil
	}
	return m
}

type relationshipRows struct {
	data [][]any
	idx  int
}

func newRelationshipRows(data [][]any) *relationshipRows {
	return &relationshipRows{data: data, idx: -1}
}

func (r *relationshipRows) Next() bool {
	r.idx++
	return r.idx < len(r.data)
}

func (r *relationshipRows) Scan(dest ...any) error {
	if r.idx < 0 || r.idx >= len(r.data) {
		return fmt.Errorf("scan out of range")
	}
	row := r.data[r.idx]
	if len(dest) != len(row) {
		return fmt.Errorf("scan: got %d dest, have %d cols", len(dest), len(row))
	}
	for i, val := range row {
		switch d := dest[i].(type) {
		case *string:
			if val == nil {
				*d = ""
			} else {
				*d = val.(string)
			}
		case *int:
			*d = val.(int)
		case *float64:
			*d = val.(float64)
		case *[]byte:
			if b, ok := val.([]byte); ok {
				*d = b
			}
		case *bool:
			*d = val.(bool)
		case *time.Time:
			*d = val.(time.Time)
		case *sql.NullString:
			if val == nil {
				d.Valid = false
			} else {
				d.String = val.(string)
				d.Valid = true
			}
		default:
			return fmt.Errorf("unsupported scan dest type %T", dest[i])
		}
	}
	return nil
}

func (r *relationshipRows) Err() error   { return nil }
func (r *relationshipRows) Close() error { return nil }
