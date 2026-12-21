// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/query/admin/retirement"
	adminstore "github.com/eshu-hq/eshu/go/internal/query/admin/store"
	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	querysecurity "github.com/eshu-hq/eshu/go/internal/query/security"
	querycloudtrail "github.com/eshu-hq/eshu/go/internal/query/security/cloudtrail"
	computeposture "github.com/eshu-hq/eshu/go/internal/query/security/compute/posture"
	remediationprogress "github.com/eshu-hq/eshu/go/internal/query/security/progress"
	trustedadvisor "github.com/eshu-hq/eshu/go/internal/query/security/trusted/advisor"
	"github.com/eshu-hq/eshu/go/internal/query/semanticsearch"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/alerts"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	internalruntime "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/searchembedruntime"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
	maintenance "github.com/eshu-hq/eshu/go/internal/storage/postgres/maintenance"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// newCoreCodeHybridRanker builds the optional find_code hybrid re-ranker
// over a process-local deterministic embedder: request snippets never
// egress on the find_code path. Nil when semantic search is disabled.
func newCoreCodeHybridRanker(config searchembedruntime.Config) codemodel.CodeResultReranker {
	if !config.Enabled {
		return nil
	}
	return codemodel.NewCodeHybridRanker(true)
}

// newCoreContentHybridRanker builds the optional content-search hybrid
// re-ranker with the same no-egress guarantee. Nil when disabled.
func newCoreContentHybridRanker(config searchembedruntime.Config) ContentResultReranker {
	if !config.Enabled {
		return nil
	}
	return NewContentHybridRanker(true)
}

// newCoreSemanticSearchScopeResolver builds the instrumented scope resolver
// over the shared read store.
func newCoreSemanticSearchScopeResolver(
	reader db.Queryer,
	instruments *telemetry.Instruments,
) SemanticSearchScopeResolver {
	return NewPostgresSemanticSearchScopeResolver(
		newCoreInstrumentedQueryer(reader, instruments, "semantic_search_scope"))
}

// newCoreInstrumentedQueryer wraps a read queryer with OTEL tracing when
// instruments are wired.
func newCoreInstrumentedQueryer(
	inner db.Queryer,
	instruments *telemetry.Instruments,
	storeName string,
) *pgstatus.InstrumentedQueryer {
	return &pgstatus.InstrumentedQueryer{
		Inner:       inner,
		Instruments: instruments,
		StoreName:   storeName,
	}
}

// newCoreSemanticSearchHybrid builds the persisted local semantic-search
// hybrid over instrumented vector readers. Nil when disabled.
func newCoreSemanticSearchHybrid(
	reader db.Queryer,
	config searchembedruntime.Config,
	instruments *telemetry.Instruments,
) SemanticSearchHybridStore {
	if !config.Enabled {
		return nil
	}
	metadataDB := newCoreInstrumentedQueryer(reader, instruments, "semantic_search_vector_metadata")
	valueDB := newCoreInstrumentedQueryer(reader, instruments, "semantic_search_vector_values")
	snapshotDB := newCoreInstrumentedQueryer(reader, instruments, "semantic_search_snapshot")
	vectorConfig := DefaultPersistedLocalSemanticSearchHybridConfig()
	vectorConfig.ProviderProfileID = config.ProviderProfileID
	vectorConfig.SourceClass = config.SourceClass
	vectorConfig.EmbeddingModelID = config.EmbeddingModelID
	vectorConfig.VectorIndexVersion = config.VectorIndexVersion
	vectorConfig.VectorRetrieval = config.VectorRetrieval
	return NewCachedPersistedLocalSemanticSearchHybrid(
		semanticsearch.NewPostgresSemanticSearchIndexStoreWithReadStore(reader),
		instrumentedSemanticSearchVectorMetadataStore{
			store:    pgstatus.NewEshuSearchVectorMetadataReader(metadataDB),
			database: metadataDB,
		},
		instrumentedSemanticSearchVectorValueStore{
			store:    pgstatus.NewEshuSearchVectorValueReader(valueDB),
			database: valueDB,
		},
		instrumentedSemanticSearchSnapshotStore{
			store:    NewPostgresSemanticSearchSnapshotStore(snapshotDB),
			database: snapshotDB,
		},
		config.Embedder,
		vectorConfig,
	)
}

// instrumentedSemanticSearchVectorMetadataStore carries its queryer for
// per-store telemetry labeling.
type instrumentedSemanticSearchVectorMetadataStore struct {
	store    pgstatus.EshuSearchVectorMetadataReader
	database *pgstatus.InstrumentedQueryer
}

// ListActive delegates to the Postgres vector-metadata reader.
func (s instrumentedSemanticSearchVectorMetadataStore) ListActive(
	ctx context.Context,
	filter pgstatus.EshuSearchVectorMetadataFilter,
) ([]pgstatus.EshuSearchVectorMetadata, error) {
	return s.store.ListActive(ctx, filter)
}

// instrumentedSemanticSearchVectorValueStore carries its queryer for
// per-store telemetry labeling.
type instrumentedSemanticSearchVectorValueStore struct {
	store    pgstatus.EshuSearchVectorValueReader
	database *pgstatus.InstrumentedQueryer
}

// ListActive delegates to the Postgres vector-value reader.
func (s instrumentedSemanticSearchVectorValueStore) ListActive(
	ctx context.Context,
	filter pgstatus.EshuSearchVectorValueFilter,
) ([]pgstatus.EshuSearchVectorValue, error) {
	return s.store.ListActive(ctx, filter)
}

// instrumentedSemanticSearchSnapshotStore carries its queryer for
// per-store telemetry labeling.
type instrumentedSemanticSearchSnapshotStore struct {
	store    PostgresSemanticSearchSnapshotStore
	database *pgstatus.InstrumentedQueryer
}

// Load delegates to the Postgres snapshot reader.
func (s instrumentedSemanticSearchSnapshotStore) Load(
	ctx context.Context,
	request SemanticSearchSnapshotRequest,
) (SemanticSearchSnapshot, error) {
	return s.store.Load(ctx, request)
}

// newCoreSupplyChainHandler builds the supply-chain read handler over its
// full set of Postgres-backed evidence, advisory, impact, container-image,
// and security-alert stores.
func newCoreSupplyChainHandler(
	suppressionAdmission SuppressionAdmission,
	reader db.ReadStore,
	neo4jReader GraphQuery,
	contentReader ContentStore,
	profile QueryProfile,
	readImpactFromWinners bool,
	logger *slog.Logger,
	instruments *telemetry.Instruments,
) *SupplyChainHandler {
	// The probe-failure WARN names the deployment the 503 blames, so a
	// lagging maintainer is distinguishable from an unwired route.
	impactAggregates := impact.NewPostgresAggregateStoreWithReadStore(reader, readImpactFromWinners)
	impactAggregates.Logger = logger
	impactAggregates.Instruments = instruments
	impactFindings := impact.NewPostgresFindingStoreWithReadStore(reader, readImpactFromWinners)
	impactFindings.Instruments = instruments
	impactExplanations := impact.NewPostgresFindingStoreWithReadStore(reader, readImpactFromWinners)
	impactExplanations.Instruments = instruments
	impactGrouped := impact.NewPostgresGroupedInventoryStoreWithReadStore(reader, readImpactFromWinners, logger)
	impactGrouped.Instruments = instruments
	advisoryCatalog := advisory.NewPostgresCatalogStoreWithReadModel(reader, true)
	advisoryCatalog.Instruments = instruments
	return &SupplyChainHandler{
		Neo4j:                        neo4jReader,
		Logger:                       logger,
		Content:                      contentReader,
		SBOMAttachments:              NewPostgresSBOMAttestationAttachmentStoreWithReadStore(reader),
		SBOMAttachmentAggregates:     NewPostgresSBOMAttestationAttachmentAggregateStoreWithReadStore(reader),
		AdvisoryEvidence:             advisory.NewPostgresEvidenceStoreWithReadModel(reader, readImpactFromWinners),
		AdvisoryCatalog:              advisoryCatalog,
		ImpactFindings:               impactFindings,
		ImpactAggregates:             impactAggregates,
		ImpactGroupedInventory:       impactGrouped,
		ImpactExplanations:           impactExplanations,
		ContainerImageIdentities:     NewPostgresContainerImageIdentityStoreWithReadStore(reader),
		ContainerImageAggregates:     NewPostgresContainerImageIdentityAggregateStoreWithReadStore(reader),
		SecurityAlerts:               alerts.NewPostgresStoreWithReadStore(reader),
		SecurityAlertAggregates:      alerts.NewPostgresAggregateStoreWithReadStore(reader),
		Readiness:                    impact.NewPostgresReadinessStoreWithReadStore(reader),
		SuppressionMutations:         suppressionAdmission,
		CloudResourceInventory:       NewPostgresCloudResourceListStoreWithReadStore(reader),
		KubernetesWorkloadInventory:  kubernetes.NewPostgresRuntimeWorkloadStoreWithReadStore(reader),
		CollectorReadiness:           NewPostgresCollectorListReadinessStoreWithReadStore(reader),
		SecurityAlertCollectionState: NewPostgresSecurityAlertCollectionStateStoreWithReadStore(reader),
		PacketResponder:              NewSupplyChainImpactPacketResponder(),
		Profile:                      profile,
		Instruments:                  instruments,
	}
}

// newCoreFreshnessHandler builds the freshness read handler. The readers
// are backed by the Postgres status store; all remain nil when db is nil.
// The changed-since leg honors the PR-3c ledger-read switch (off by
// default: no ledger SQL when the flag is unset).
func newCoreFreshnessHandler(reader db.ReadStore, profile QueryProfile, getenv func(string) string) *FreshnessHandler {
	var generations GenerationLifecycleReader
	var changedSince ChangedSinceReader
	var serviceChangedSince ServiceChangedSinceReader
	if reader != nil {
		generations = pgstatus.NewStatusStore(reader)
		ledgerStore := pgstatus.NewStatusStore(reader)
		ledgerStore.LedgerReadEnabled = linksfreshnessstore.ReadEnabled(getenvOrFunc(getenv))
		changedSince = ledgerStore
		serviceChangedSince = pgstatus.NewStatusStore(reader)
	}
	return &FreshnessHandler{
		Generations:         generations,
		ChangedSince:        changedSince,
		ServiceChangedSince: serviceChangedSince,
		Profile:             profile,
	}
}

// newCoreAdminReadStore builds the admin read port over the shared read
// store.
func newCoreAdminReadStore(reader db.ReadStore) AdminReadStore {
	return adminstore.NewReadStore(reader)
}

// coreReindexProgressSource fans the reindex progress endpoint's read-only
// inputs out to the stores that own them.
type coreReindexProgressSource struct {
	state   maintenance.StatusRequestStore
	perRepo maintenance.RepositoryReindexStore
	scopes  pgstatus.IngestionStore
}

// GetReindexState returns the fleet watermark state.
func (s coreReindexProgressSource) GetReindexState(ctx context.Context, ingester string) (internalruntime.ReindexRequest, error) {
	return s.state.GetReindexState(ctx, ingester)
}

// RepositoryReindexRequestedAt returns per-repository watermarks.
func (s coreReindexProgressSource) RepositoryReindexRequestedAt(
	ctx context.Context,
	scopeIDs []string,
) (map[string]time.Time, error) {
	return s.perRepo.RepositoryReindexRequestedAt(ctx, scopeIDs)
}

// FullReconcileState returns the reconciliation-sweep view of scopeID.
func (s coreReindexProgressSource) FullReconcileState(
	ctx context.Context,
	scopeID string,
) (scope.FullReconcileState, error) {
	return s.scopes.FullReconcileState(ctx, scopeID)
}

// wireCoreAdminRecovery binds the core-owned recovery, reindex, retirement,
// and terminal-failure admissions. Pure read wiring (writer nil) skips this
// block: the versioned #8872 admission contracts need the writer handle.
func wireCoreAdminRecovery(
	router *APIRouter,
	stores *coreRouterStores,
) error {
	writer := stores.writer
	contentReader := stores.content
	instruments := stores.instruments
	audit := coreRecoveryAuditAppender(stores.governanceAudit)
	// Always mount: unwired handlers serve explicit 503s (fail closed),
	// never a misleading 404 for a frozen row.
	router.AdminRetirement = NewCoreAdminRetirementHandler(writer, contentReader, audit, instruments)
	router.AdminScopeRetirement = NewCoreAdminScopeRetirementHandler(writer, stores.graph, audit)
	router.AdminTerminalFailure = NewCoreAdminTerminalFailureHandler(writer, audit, instruments)
	if writer == nil {
		return nil
	}
	writerHandle := pgstatus.SQLDB{DB: writer}

	recoveryPort, err := NewCoreAdminRecovery(writer, instruments)
	if err != nil {
		return err
	}
	reindexer, err := NewCoreAdminReindexer(writer)
	if err != nil {
		return err
	}
	router.Admin.Recovery = recoveryPort
	router.Admin.Reindexer = reindexer
	router.Admin.Repositories = contentReader
	router.Admin.RepositoryReindexer = NewCoreAdminRepositoryReindexer(writer)
	router.Admin.ReindexProgress = coreReindexProgressSource{
		state:   maintenance.NewStatusRequestStore(writerHandle),
		perRepo: maintenance.NewRepositoryReindexStore(writerHandle),
		scopes:  pgstatus.NewIngestionStore(writerHandle),
	}
	return nil
}

// NewCoreAdminRecovery builds the core recovery port behind the refinalize,
// replay, and recover-generations admin routes: a recovery.Handler over the
// instrumented Postgres recovery store on db. It is exported so an external
// host wires the same admission core mounts. A nil db returns a literal nil
// interface and no error, so admin.Handler answers its configured 503; it
// never returns a typed nil pointer. Building performs no connect.
func NewCoreAdminRecovery(db *sql.DB, instruments *telemetry.Instruments) (RecoveryService, error) {
	if db == nil {
		return nil, nil
	}
	handler, err := recovery.NewHandler(
		pgstatus.NewRecoveryStore(pgstatus.SQLDB{DB: db}, pgstatus.WithRecoveryInstruments(instruments)),
	)
	if err != nil {
		return nil, fmt.Errorf("new recovery handler: %w", err)
	}
	return handler, nil
}

// NewCoreAdminReindexer builds the fleet reindex port behind
// POST /api/v0/admin/reindex: a runtime.StatusRequestHandler over the
// Postgres status-request store on db. A nil db returns a literal nil
// interface and no error, so the route answers its configured 503; it never
// returns a typed nil pointer. Building performs no connect.
func NewCoreAdminReindexer(db *sql.DB) (ReindexRequester, error) {
	if db == nil {
		return nil, nil
	}
	reindexer, err := internalruntime.NewStatusRequestHandler(
		maintenance.NewStatusRequestStore(pgstatus.SQLDB{DB: db}))
	if err != nil {
		return nil, fmt.Errorf("new status request handler: %w", err)
	}
	return reindexer, nil
}

// NewCoreAdminRepositoryReindexer builds the per-repository reindex port
// behind POST /api/v0/admin/reindex with scope=repository. A nil db returns
// a literal nil interface, so the route answers its configured 503.
func NewCoreAdminRepositoryReindexer(db *sql.DB) admin.RepositoryReindexRequester {
	if db == nil {
		return nil
	}
	return maintenance.NewRepositoryReindexStore(pgstatus.SQLDB{DB: db})
}

// NewCoreAdminRetirementHandler builds the repository retirement handler
// core mounts for POST /api/v0/admin/repository-retirements: the passed
// catalog and audit appender, and a retirement.Trigger whose mark, fence,
// and purge ports run on db. A nil db returns the empty handler, which
// answers its configured 503. The handler's 503 check compares Catalog with
// nil, so pass a literal nil catalog, never a typed nil pointer: a typed nil
// defeats that check. A nil audit appender disables audit recording.
func NewCoreAdminRetirementHandler(
	db *sql.DB,
	catalog retirement.Catalog,
	audit GovernanceAuditAppender,
	instruments *telemetry.Instruments,
) *AdminRetirementHandler {
	if db == nil {
		return &AdminRetirementHandler{}
	}
	writerHandle := pgstatus.SQLDB{DB: db}
	return &AdminRetirementHandler{
		Catalog: catalog,
		Triggerer: &retirement.Trigger{
			Marker:      pgstatus.NewRetirementStore(writerHandle),
			Fencer:      pgstatus.NewRetirementFencer(writerHandle, writerHandle).WithGoEvidenceFencer(newGoEvidenceFencer(writerHandle, instruments)),
			Purger:      pgstatus.NewRetirementPurger(writerHandle, writerHandle),
			Instruments: instruments,
			Audit:       audit,
		},
		Audit: audit,
	}
}

// NewCoreAdminScopeRetirementHandler builds the standalone collector scope
// retirement handler (#12770) for POST /api/v0/admin/scope-retirements and
// GET /api/v0/admin/scope-retirements/{id}. Nil db returns an empty handler
// answering 503. Graph is strictly read-only for dry-run previews (nil yields
// Postgres-only preview counts).
func NewCoreAdminScopeRetirementHandler(
	db *sql.DB,
	graph GraphQuery,
	audit GovernanceAuditAppender,
) *AdminScopeRetirementHandler {
	if db == nil {
		return &AdminScopeRetirementHandler{}
	}
	h := pgstatus.SQLDB{DB: db}
	return &AdminScopeRetirementHandler{
		Store: pgstatus.NewScopeRetirementStore(h, h),
		Graph: graph,
		Audit: audit,
	}
}

// NewCoreAdminTerminalFailureHandler builds the collector terminal-failure
// acknowledgement handler core mounts: the Postgres acknowledgement store
// and the shared replay idempotency ledger on db, plus the passed audit
// appender and instruments. A nil db returns the empty handler, which
// answers its configured 503. A nil audit appender disables audit
// recording.
func NewCoreAdminTerminalFailureHandler(
	db *sql.DB,
	audit GovernanceAuditAppender,
	instruments *telemetry.Instruments,
) *AdminTerminalFailureHandler {
	if db == nil {
		return &AdminTerminalFailureHandler{}
	}
	writerHandle := pgstatus.SQLDB{DB: db}
	return &AdminTerminalFailureHandler{
		Acknowledger: pgstatus.NewTerminalFailureAckStore(writerHandle, writerHandle),
		Ledger:       NewPostgresAdminStore(db, instruments),
		Audit:        audit,
		Instruments:  instruments,
	}
}

func newCoreSecurityHandler(
	reader db.ReadStore,
	graphReader GraphQuery,
	contentReader ContentStore,
	supplyChain *SupplyChainHandler,
	profile QueryProfile,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	getenv func(string) string,
) *querysecurity.Handler {
	return &querysecurity.Handler{
		Neo4j:                    graphReader,
		Content:                  contentReader,
		AdvisoryEvidence:         supplyChain.AdvisoryEvidence,
		ImpactFindings:           supplyChain.ImpactFindings,
		ImpactAggregates:         supplyChain.ImpactAggregates,
		SecurityAlerts:           supplyChain.SecurityAlerts,
		SecurityAlertAggregates:  supplyChain.SecurityAlertAggregates,
		ContainerImageIdentities: supplyChain.ContainerImageIdentities,
		ContainerImageAggregates: supplyChain.ContainerImageAggregates,
		SBOMAttachments:          supplyChain.SBOMAttachments,
		SBOMAttachmentAggregates: supplyChain.SBOMAttachmentAggregates,
		CollectorReadiness:       querysecurity.NewPostgresCollectorReadinessSummaryStoreWithReadStore(reader),
		FindingsCoverage:         querysecurity.NewPostgresFindingsCoverageStoreWithReadStore(reader),
		CloudTrailActivity:       querycloudtrail.NewPostgresStoreWithReadStore(reader),
		PostureTimeout:           querysecurity.ResolvePostureTimeout(getenv, logger),
		Profile:                  profile,
		Instruments:              instruments,
		Logger:                   logger,
	}
}

func wireCoreCloudPostureSecurityHandlers(
	router *APIRouter,
	reader db.ReadStore,
	graphReader GraphQuery,
	profile QueryProfile,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) {
	router.ComputePosture = &computeposture.Handler{
		Posture:       cloudposture.NewPostureReader(reader),
		Accounts:      cloudposture.NewAccountMetadataReader(reader),
		ECRReferences: computeposture.NewGraphECRRuntimeReferenceReader(graphReader, logger),
		Profile:       profile,
		Instruments:   instruments,
		Logger:        logger,
	}
	router.RemediationProgress = &remediationprogress.Handler{
		Service:     remediationprogress.NewPostgresEvaluator(reader, logger),
		Profile:     profile,
		Instruments: instruments,
		Logger:      logger,
	}
	router.TrustedAdvisor = &trustedadvisor.Handler{
		Store:       cloudposture.NewTrustedAdvisorReader(reader),
		Profile:     profile,
		Instruments: instruments,
		Logger:      logger,
	}
}
