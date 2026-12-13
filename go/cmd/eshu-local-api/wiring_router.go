// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/query/admin/retirement"
	adminstore "github.com/eshu-hq/eshu/go/internal/query/admin/store"
	"github.com/eshu-hq/eshu/go/internal/query/capability"
	"github.com/eshu-hq/eshu/go/internal/query/cicd"
	queryclouddns "github.com/eshu-hq/eshu/go/internal/query/cloud/dns"
	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/entity/content/fallback"
	"github.com/eshu-hq/eshu/go/internal/query/iac"
	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/incident"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/manifest"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	queryownership "github.com/eshu-hq/eshu/go/internal/query/ownership"
	runtimedeclaration "github.com/eshu-hq/eshu/go/internal/query/runtime/declaration"
	"github.com/eshu-hq/eshu/go/internal/query/semanticsearch"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	tfcatalog "github.com/eshu-hq/eshu/go/internal/query/terraform/catalog"
	"github.com/eshu-hq/eshu/go/internal/query/terraform/drift"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	internalruntime "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/searchembedruntime"
	"github.com/eshu-hq/eshu/go/internal/status"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/maintenance"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func newRouter(
	db *sql.DB,
	neo4jReader query.GraphQuery,
	contentReader query.ContentStore,
	statusReader status.Reader,
	metricsSource query.MetricsTimeSeriesSource,
	queryProfile query.QueryProfile,
	graphBackend query.GraphBackend,
	logger *slog.Logger,
	instruments *telemetry.Instruments,
	semanticSearchLocalEmbedder string,
	componentHome string,
	componentPolicy component.Policy,
	governanceStatus query.GovernanceStatusConfig,
	governanceAudit query.GovernanceAuditSummaryReader,
	readImpactFromWinners bool,
	cookieSecureMode query.CookieSecureMode,
) (*query.APIRouter, error) {
	semanticSearchEmbedding, err := searchembedruntime.ConfigFromEnv(func(key string) string {
		if key == envSemanticSearchLocalEmbedder {
			return semanticSearchLocalEmbedder
		}
		return ""
	}, nil)
	if err != nil {
		return nil, err
	}
	return newRouterWithSemanticEmbedding(
		db, neo4jReader, contentReader, statusReader, metricsSource, queryProfile,
		graphBackend, logger, instruments, semanticSearchEmbedding, componentHome,
		componentPolicy, governanceStatus, governanceAudit, readImpactFromWinners, cookieSecureMode,
	)
}

func newRouterWithSemanticEmbedding(
	db *sql.DB,
	neo4jReader query.GraphQuery,
	contentReader query.ContentStore,
	statusReader status.Reader,
	metricsSource query.MetricsTimeSeriesSource,
	queryProfile query.QueryProfile,
	graphBackend query.GraphBackend,
	logger *slog.Logger,
	instruments *telemetry.Instruments,
	semanticSearchEmbedding searchembedruntime.Config,
	componentHome string,
	componentPolicy component.Policy,
	governanceStatus query.GovernanceStatusConfig,
	governanceAudit query.GovernanceAuditSummaryReader,
	readImpactFromWinners bool,
	cookieSecureMode query.CookieSecureMode,
) (*query.APIRouter, error) {
	return newRouterWithSemanticEmbeddingWithReadStore(db, pgstatus.NewSQLReadStore(db), neo4jReader, contentReader, statusReader, metricsSource, queryProfile, graphBackend, logger, instruments, semanticSearchEmbedding, componentHome, componentPolicy, governanceStatus, governanceAudit, readImpactFromWinners, cookieSecureMode)
}

// newRouterWithSemanticEmbeddingWithReadStore separates business reads from authoritative writes.
func newRouterWithSemanticEmbeddingWithReadStore(
	writer *sql.DB, reader db.ReadStore, neo4jReader query.GraphQuery, contentReader query.ContentStore,
	statusReader status.Reader, metricsSource query.MetricsTimeSeriesSource, queryProfile query.QueryProfile,
	graphBackend query.GraphBackend, logger *slog.Logger, instruments *telemetry.Instruments,
	semanticSearchEmbedding searchembedruntime.Config, componentHome string, componentPolicy component.Policy,
	governanceStatus query.GovernanceStatusConfig, governanceAudit query.GovernanceAuditSummaryReader,
	readImpactFromWinners bool, cookieSecureMode query.CookieSecureMode,
) (*query.APIRouter, error) {
	if statusReader == nil {
		statusReader = newStatusStore(reader, instruments, nil)
	}
	if governanceAudit == nil && writer != nil {
		governanceAudit = newGovernanceAuditStore(writer, instruments, logger)
	}
	auditRead := newGovernanceAuditReadStore(reader, instruments, logger)
	var containerImageIdentities query.ContainerImageIdentityStore
	var sbomAttachments query.SBOMAttestationAttachmentStore
	var ownershipCorrelations query.ServiceCatalogCorrelationStore
	if reader != nil {
		containerImageIdentities = query.NewPostgresContainerImageIdentityStoreWithReadStore(reader)
		sbomAttachments = query.NewPostgresSBOMAttestationAttachmentStoreWithReadStore(reader)
		ownershipCorrelations = service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(reader)
	}
	// The declared manifest dependency store backs both the paged read route
	// and the bounded manifest_dependencies section of the repository context
	// response (#10660), so one store instance serves both handlers.
	manifestDependencyStore := manifest.NewPostgresManifestDependencyStore(writer, instruments, logger)
	supplyChain := newSupplyChainHandler(query.NewPostgresVulnerabilitySuppressionMutationStore(writer), reader, neo4jReader, contentReader, queryProfile, readImpactFromWinners, logger, instruments)
	obsEnricher := obsassets.NewObservabilityEnricher(reader, neo4jReader)
	fleetEnricher := incident.NewFleetEnricherWithReadStore(reader, neo4jReader)
	router := &query.APIRouter{
		LocalIdentity:          newLocalIdentityHandler(writer, instruments, governanceAudit, cookieSecureMode),
		BrowserSessions:        newBrowserSessionHandler(writer, instruments, cookieSecureMode),
		SessionList:            newBrowserSessionListHandler(writer, instruments),
		AdminIdentityReads:     newAdminIdentityReadHandlerWithAuditReadStore(writer, reader, instruments, auditRead, logger),
		AdminIdentityMutations: newAdminIdentityMutationHandler(newPostgresAdminIdentityMutationAdapter(writer, instruments), governanceAudit),
		Profile:                newProfileHandler(writer, instruments, governanceAudit),
		Repositories: &query.RepositoryHandler{
			Neo4j:                      neo4jReader,
			Content:                    contentReader,
			CICDRunCorrelations:        cicd.NewPostgresRunCorrelationStoreWithReadStore(reader),
			ServiceCatalogCorrelations: service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(reader),
			Freshness:                  pgstatus.NewInstrumentedRepositoryFreshnessStore(reader, instruments),
			Selections:                 pgstatus.NewPageSelectionStore(reader),
			Retirements:                pgstatus.NewRetirementStore(reader),
			ManifestDependencies:       manifestDependencyStore,
			Profile:                    queryProfile,
			Logger:                     logger,
			Instruments:                instruments,
			LiveKubernetes:             kubernetes.NewLiveEnricher(reader, neo4jReader),
			Observability:              obsEnricher,
			IncidentFleet:              fleetEnricher,
		},
		Entities: &query.EntityHandler{
			GraphBackend:             graphBackend,
			Neo4j:                    neo4jReader,
			Content:                  contentReader,
			CICDRunCorrelations:      cicd.NewPostgresRunCorrelationStoreWithReadStore(reader),
			ContainerImageIdentities: containerImageIdentities,
			SBOMAttachments:          sbomAttachments,
			Profile:                  queryProfile,
			Logger:                   logger,
			Instruments:              instruments,
			ContentRelationships:     fallback.Builder{},
			LiveKubernetes:           kubernetes.NewLiveEnricher(reader, neo4jReader),
			Observability:            obsEnricher,
			IncidentFleet:            fleetEnricher,
			SupplyChainPosture:       supplyreadmodel.NewPostureEnricher(reader),
		},
		Code: &query.CodeHandler{
			GraphBackend:         graphBackend,
			Neo4j:                neo4jReader,
			Content:              contentReader,
			CodeFlow:             codemodel.NewPostgresCodeFlowStoreWithReadStore(reader),
			Profile:              queryProfile,
			HybridRanker:         newCodeHybridRanker(semanticSearchEmbedding),
			Logger:               logger,
			ContentRelationships: fallback.Builder{},
		},
		Language: &query.LanguageQueryHandler{
			Neo4j:       neo4jReader,
			Content:     contentReader,
			Profile:     queryProfile,
			Logger:      logger,
			Instruments: instruments,
		},
		Content: &query.ContentHandler{
			Content:      contentReader,
			Profile:      queryProfile,
			HybridRanker: newContentHybridRanker(semanticSearchEmbedding),
		},
		Infra: &query.InfraHandler{
			GraphBackend:       graphBackend,
			Neo4j:              neo4jReader,
			Aggregates:         query.NewInfraResourceAggregateStoreWithReadStore(neo4jReader, reader, instruments),
			CloudResources:     query.NewPostgresCloudResourceListStoreWithReadStore(reader),
			Profile:            queryProfile,
			Instruments:        instruments,
			EcosystemSummaries: query.EcosystemSummariesFromContent(contentReader),
			Logger:             logger,
		},
		GraphEntityInventory: &query.GraphEntityInventoryHandler{
			Neo4j:   neo4jReader,
			Profile: queryProfile,
		},
		CloudInventory: &query.CloudInventoryHandler{
			Content: contentReader,
			Profile: queryProfile,
		},
		CloudDNS: &queryclouddns.Handler{
			Store:   queryclouddns.NewPostgresReader(reader),
			Profile: queryProfile,
		},
		SSMHostInventory: &query.SSMHostInventoryHandler{
			Content: contentReader,
			Graph:   neo4jReader,
			Profile: queryProfile,
			Bounds:  loadSSMHostBounds(os.Getenv),
		},
		CloudRuntimeDrift: &query.CloudRuntimeDriftHandler{
			Store:   query.NewPostgresMultiCloudRuntimeDriftStoreWithReadStore(reader),
			Profile: queryProfile,
		},
		TerraformConfigStateDrift: &query.TerraformConfigStateDriftHandler{
			Store:   drift.NewPostgresFindingStoreWithReadStore(reader),
			Profile: queryProfile,
		},
		TerraformCatalog: &tfcatalog.Handler{
			Store:       tfcatalog.NewPostgresStoreWithReadStore(reader),
			Profile:     queryProfile,
			Instruments: instruments,
		},
		IaC: &query.IaCHandler{
			Content:      contentReader,
			Reachability: iac.NewPostgresIaCReachabilityStoreWithReadStore(reader),
			Management:   iac.NewPostgresIaCManagementStoreWithReadStore(reader),
			Inventory:    iac.NewPostgresIaCInventoryStoreWithReadStore(reader),
			Graph:        neo4jReader,
			Profile:      queryProfile,
		},
		Impact: &query.ImpactHandler{
			Neo4j:                  neo4jReader,
			Content:                contentReader,
			Profile:                queryProfile,
			Logger:                 logger,
			Instruments:            instruments,
			KubernetesPodTemplates: deployment.NewPostgresKubernetesPodTemplateStoreWithReadStore(reader),
			ECSTasks:               deployment.NewPostgresECSTaskStore(reader),
			LiveKubernetes:         kubernetes.NewLiveEnricher(reader, neo4jReader),
			Observability:          obsEnricher,
			IncidentFleet:          fleetEnricher,
		},
		Evidence: &query.EvidenceHandler{
			Content:            contentReader,
			AdmissionDecisions: query.NewPostgresAdmissionDecisionReadStoreWithReadStore(reader),
			Profile:            queryProfile,
			StatusReader:       statusReader,
			Neo4j:              neo4jReader,
			PacketResponder:    query.NewDeployableUnitPacketResponder(),
		},
		Documentation: &query.DocumentationHandler{
			Content:    contentReader,
			Aggregates: query.NewPostgresDocumentationFindingAggregateStoreWithReadStore(reader),
			Profile:    queryProfile,
		},
		SemanticEvidence: &query.SemanticEvidenceHandler{
			Content: contentReader,
			Profile: queryProfile,
		},
		SemanticSearch: &query.SemanticSearchHandler{
			Index:         semanticsearch.NewPostgresSemanticSearchIndexStoreWithReadStore(reader),
			LocalHybrid:   newSemanticSearchHybridWithReadStore(reader, semanticSearchEmbedding, instruments),
			ScopeResolver: newInstrumentedSemanticSearchScopeResolverWithReadStore(reader, instruments),
			Profile:       queryProfile,
			SearchVectorReady: semanticsearch.NewPostgresSearchVectorReadyStoreWithReadStore(reader, query.SearchVectorBuildIdentity{
				ProviderProfileID:  semanticSearchEmbedding.ProviderProfileID,
				SourceClass:        semanticSearchEmbedding.SourceClass,
				EmbeddingModelID:   semanticSearchEmbedding.EmbeddingModelID,
				VectorIndexVersion: semanticSearchEmbedding.VectorIndexVersion,
			}),
		},
		PackageRegistry: newPackageRegistryHandler(reader, neo4jReader, contentReader, queryProfile),
		Dependencies: &query.DependenciesHandler{
			Neo4j:       neo4jReader,
			Profile:     queryProfile,
			Instruments: instruments,
		},
		ManifestDependencies: &manifest.Handler{
			Store:       manifestDependencyStore,
			Profile:     queryProfile,
			Instruments: instruments,
		},
		CodeownersOwnership: &query.CodeownersOwnershipHandler{
			Neo4j:        neo4jReader,
			Content:      contentReader,
			Correlations: service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(reader),
			Profile:      queryProfile,
			Instruments:  instruments,
		},
		Ownership: &queryownership.Handler{
			Neo4j:        neo4jReader,
			Content:      contentReader,
			Correlations: ownershipCorrelations,
			Profile:      queryProfile,
			Instruments:  instruments,
		},
		// RuntimeDeclarations backs list_runtime_version_declarations (#8817).
		RuntimeDeclarations:   &runtimedeclaration.Handler{Neo4j: neo4jReader, Profile: queryProfile, Instruments: instruments},
		DeployConfig:          newDeployConfigHandler(reader, neo4jReader, contentReader, queryProfile, instruments),
		CICD:                  newCICDHandler(reader, contentReader, queryProfile, logger),
		ServiceCatalog:        newServiceCatalogHandler(reader, contentReader, queryProfile),
		Kubernetes:            newKubernetesHandler(reader, neo4jReader, queryProfile),
		SecretsIAM:            newSecretsIAMHandler(reader, neo4jReader, queryProfile),
		Security:              newSecurityHandler(reader, neo4jReader, contentReader, supplyChain, queryProfile, instruments, logger),
		ObservabilityCoverage: newObservabilityCoverageHandler(reader, contentReader, queryProfile),
		ObservabilityAssets:   newObservabilityAssetsHandler(reader, neo4jReader, queryProfile),
		Images:                &query.ImageHandler{Neo4j: neo4jReader, Profile: queryProfile},
		TagHistory:            &query.TagHistoryHandler{Neo4j: neo4jReader, Profile: queryProfile},
		SupplyChain:           supplyChain,
		SupplyChainReadModel:  newSupplyChainReadModelHandler(reader, contentReader, queryProfile, logger),
		Incident:              newIncidentHandlerWithGraph(reader, neo4jReader, logger, queryProfile),
		WorkItems:             newWorkItemHandler(reader, queryProfile),
		Visualization:         &query.VisualizationHandler{},
		Freshness:             newFreshnessHandler(reader, queryProfile),
		Status: &query.StatusHandler{
			Neo4j:           neo4jReader,
			GraphBackend:    graphBackend,
			DB:              writer,
			StatusReader:    statusReader,
			Retirements:     pgstatus.NewRetirementStore(reader),
			GovernanceAudit: auditRead,
			Profile:         queryProfile,
			Governance:      governanceStatus,
			LiveActivity:    pgstatus.NewInstrumentedLiveActivityStore(reader, instruments),
		},
		ComponentExtensions: &query.ComponentExtensionsHandler{
			ComponentHome: componentHome,
			Policy:        componentPolicy,
			Profile:       queryProfile,
		},
		ExtractionReadiness:    &query.CollectorExtractionReadinessHandler{Profile: queryProfile},
		FactSchemaVersions:     &query.FactSchemaVersionHandler{Profile: queryProfile},
		Playbooks:              &query.QueryPlaybookHandler{Profile: queryProfile},
		InvestigationWorkflows: &query.InvestigationWorkflowHandler{Profile: queryProfile},
		Metrics: &query.MetricsHandler{
			Source:  metricsSource,
			Profile: queryProfile,
		},
		Capabilities:     &capability.Handler{Profile: queryProfile},
		SurfaceInventory: &query.SurfaceInventoryHandler{Profile: queryProfile},
		Compare: &query.CompareHandler{
			Neo4j:   neo4jReader,
			Content: contentReader,
			Profile: queryProfile,
		},
		Admin: &query.AdminHandler{
			Store:       query.NewPostgresAdminStore(writer, instruments),
			ReadStore:   adminstore.NewReadStore(reader),
			Audit:       adminRecoveryAuditAppender(governanceAudit),
			Instruments: instruments,
			Completeness: &admin.DeltaUnionCompletenessChecker{
				Active: pgstatus.NewFactStore(pgstatus.SQLDB{DB: writer}),
				Graph:  neo4jReader,
			},
		},
	}
	wireCloudPostureSecurityHandlers(router, reader, neo4jReader, queryProfile, instruments, logger)
	if writer == nil {
		return router, nil
	}

	recoveryHandler, err := recovery.NewHandler(pgstatus.NewRecoveryStore(pgstatus.SQLDB{DB: writer}, pgstatus.WithRecoveryInstruments(instruments)))
	if err != nil {
		return nil, fmt.Errorf("new recovery handler: %w", err)
	}
	reindexer, err := internalruntime.NewStatusRequestHandler(maintenancestore.NewStatusRequestStore(pgstatus.SQLDB{DB: writer}))
	if err != nil {
		return nil, fmt.Errorf("new status request handler: %w", err)
	}
	// The core-owned recovery Handler backs the admin refinalize and
	// recover-generations operations; it travels through the versioned
	// #8872 recovery admission contract (admin.RecoveryAdmission v0).
	router.Admin.Recovery = recoveryHandler
	router.Admin.Reindexer = reindexer
	router.Admin.Repositories = contentReader
	router.Admin.RepositoryReindexer = maintenancestore.NewRepositoryReindexStore(pgstatus.SQLDB{DB: writer})
	router.Admin.ReindexProgress = reindexProgressSource{
		state:   maintenancestore.NewStatusRequestStore(pgstatus.SQLDB{DB: writer}),
		perRepo: maintenancestore.NewRepositoryReindexStore(pgstatus.SQLDB{DB: writer}),
		scopes:  pgstatus.NewIngestionStore(pgstatus.SQLDB{DB: writer}),
	}
	// Operator-driven repository retirement trigger (#8602): the only
	// production wiring of the tombstone mark, the phase-1 fence, and the
	// narrowed purge. The API writer backs all three steps; the trigger
	// travels through the versioned #8872 retirement admission contract.
	retirementDB := pgstatus.SQLDB{DB: writer}
	router.AdminRetirement = newRetirementHandler(
		contentReader,
		&retirement.Trigger{
			Marker:      pgstatus.NewRetirementStore(retirementDB),
			Fencer:      pgstatus.NewRetirementFencer(retirementDB, retirementDB),
			Purger:      pgstatus.NewRetirementPurger(retirementDB, retirementDB),
			Instruments: instruments,
			Audit:       adminRecoveryAuditAppender(governanceAudit),
		},
		adminRecoveryAuditAppender(governanceAudit),
	)
	// Operator acknowledgement of a collector terminal failure (#8830). The API
	// writer backs the acknowledgement transaction and the shared replay
	// idempotency ledger; the status read that consumes the rows runs on the
	// status reader.
	router.AdminTerminalFailure = newTerminalFailureHandler(
		pgstatus.NewTerminalFailureAckStore(pgstatus.SQLDB{DB: writer}, pgstatus.SQLDB{DB: writer}),
		query.NewPostgresAdminStore(writer, instruments),
		adminRecoveryAuditAppender(governanceAudit),
		instruments,
	)
	return router, nil
}

// v1PrefixAliasMiddleware rewrites /api/v1/* request paths to /api/v0/*
// before passing to next. It is applied ahead of auth middleware so
// scoped-token and browser-session route classification sees the v0 path.
// The request is cloned; method, headers, query parameters, and body are
// preserved.
func v1PrefixAliasMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/") {
			r2 := r.Clone(r.Context())
			u := *r.URL
			u.Path = "/api/v0/" + r.URL.Path[len("/api/v1/"):]
			// RawPath carries an escaped spelling (a %2F inside a live object
			// id); left alone, EscapedPath() keeps /api/v1/ and both the
			// scoped-route gate and the v0 pattern miss the request.
			if strings.HasPrefix(u.RawPath, "/api/v1/") {
				u.RawPath = "/api/v0/" + u.RawPath[len("/api/v1/"):]
			}
			r2.URL = &u
			next.ServeHTTP(w, r2)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// deprecationHeadersMiddleware adds Deprecation: true and Sunset: <date>
// headers to every response whose request path starts with /api/v0/.
// It is applied BEFORE the v1→v0 rewrite middleware so /api/v1/ requests
// never carry the headers. Headers are set before the next handler runs,
// so they appear on error responses too.
func deprecationHeadersMiddleware(next http.Handler, sunset string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v0/") {
			w.Header().Set("Deprecation", "true")
			w.Header().Set("Sunset", sunset)
		}
		next.ServeHTTP(w, r)
	})
}

// reindexProgressSource fans the reindex progress endpoint's three read-only
// inputs out to the stores that own them (#7620): the fleet watermark from
// the status request store, the named scopes' per-repository watermarks
// from the repository reindex store, and each scope's full-generation
// state from the ingestion store. It only reads.
type reindexProgressSource struct {
	state   maintenancestore.StatusRequestStore
	perRepo maintenancestore.RepositoryReindexStore
	scopes  pgstatus.IngestionStore
}

// GetReindexState returns the current fleet reindex watermark state.
func (s reindexProgressSource) GetReindexState(ctx context.Context, ingester string) (internalruntime.ReindexRequest, error) {
	return s.state.GetReindexState(ctx, ingester)
}

// RepositoryReindexRequestedAt returns the stored per-repository watermark
// of every named scope.
func (s reindexProgressSource) RepositoryReindexRequestedAt(ctx context.Context, scopeIDs []string) (map[string]time.Time, error) {
	return s.perRepo.RepositoryReindexRequestedAt(ctx, scopeIDs)
}

// FullReconcileState returns the reconciliation-sweep view of scopeID's
// full generations, the same state the sweep decides on.
func (s reindexProgressSource) FullReconcileState(ctx context.Context, scopeID string) (scope.FullReconcileState, error) {
	return s.scopes.FullReconcileState(ctx, scopeID)
}

// Ensure reindexProgressSource satisfies the admin progress port.
var _ admin.ReindexProgressReader = reindexProgressSource{}
