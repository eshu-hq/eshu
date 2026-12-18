// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/trace/noop"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/cicd"
	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/codeowners"
	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/compare"
	"github.com/eshu-hq/eshu/go/internal/query/contentread"
	"github.com/eshu-hq/eshu/go/internal/query/dependency"
	querydeployconfig "github.com/eshu-hq/eshu/go/internal/query/deploy/config"
	"github.com/eshu-hq/eshu/go/internal/query/entity/content/fallback"
	"github.com/eshu-hq/eshu/go/internal/query/evidence"
	"github.com/eshu-hq/eshu/go/internal/query/iac"
	"github.com/eshu-hq/eshu/go/internal/query/impact"
	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/incident"
	"github.com/eshu-hq/eshu/go/internal/query/infra/fulltext"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/language"
	"github.com/eshu-hq/eshu/go/internal/query/manifest"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	queryownership "github.com/eshu-hq/eshu/go/internal/query/ownership"
	packageregistry "github.com/eshu-hq/eshu/go/internal/query/package/registry"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/repository"
	querysecurity "github.com/eshu-hq/eshu/go/internal/query/security"
	querycloudtrail "github.com/eshu-hq/eshu/go/internal/query/security/cloudtrail"
	computeposture "github.com/eshu-hq/eshu/go/internal/query/security/compute/posture"
	remediationprogress "github.com/eshu-hq/eshu/go/internal/query/security/progress"
	trustedadvisor "github.com/eshu-hq/eshu/go/internal/query/security/trusted/advisor"
	"github.com/eshu-hq/eshu/go/internal/query/semanticsearch"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/alerts"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	pgaccess "github.com/eshu-hq/eshu/go/internal/runtime/postgres"
	"github.com/eshu-hq/eshu/go/internal/searchembedruntime"
	"github.com/eshu-hq/eshu/go/internal/status"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgdeployconfig "github.com/eshu-hq/eshu/go/internal/storage/postgres/deploy/config"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

// The builders below mirror the handler literals in the go/internal/query
// serve_*.go composition roots: every Postgres-backed port production assigns
// is built on the probe's SQL recorder, and every graph port on its graph
// recorder, so a read the production handler makes is a read the probe
// records. TestHandlerProbesWireEveryProductionPort reads the serve_*.go
// literals and fails when a probe leaves a production port unset without a
// stated reason in probedHandlerPorts (probes_handler_ports_test.go). Logger,
// Instruments and Profile are not stores; an empty Profile is the production
// profile.

func noEnv(string) string { return "" }

// defaultSemanticConfig is the semantic embedding config production builds
// from an empty environment: disabled, with the default build identity.
func defaultSemanticConfig() searchembedruntime.Config {
	config, err := searchembedruntime.ConfigFromEnv(noEnv, nil)
	if err != nil {
		panic(err)
	}
	return config
}

func wiredCodeHandler(store db.ReadStore, graph *audit.GraphRecorder, profile querycontract.QueryProfile) *codequery.CodeHandler {
	return &codequery.CodeHandler{
		GraphBackend:         querycontract.GraphBackendNeo4j,
		Neo4j:                graph,
		Content:              query.NewContentReaderWithReadStore(store),
		CodeFlow:             codemodel.NewPostgresCodeFlowStoreWithReadStore(store),
		Profile:              profile,
		HybridRanker:         codemodel.NewCodeHybridRanker(true),
		ContentRelationships: fallback.Builder{},
	}
}

func wiredRegistryHandler(store db.ReadStore, graph *audit.GraphRecorder) *packageregistry.Handler {
	return &packageregistry.Handler{
		Neo4j:              graph,
		Content:            query.NewContentReaderWithReadStore(store),
		Correlations:       packageregistry.NewPostgresCorrelationStoreWithReadStore(store),
		Aggregates:         query.NewGraphPackageRegistryAggregateStore(graph),
		CollectorReadiness: query.NewPostgresCollectorListReadinessStoreWithReadStore(store),
	}
}

func wiredInfraHandler(store db.ReadStore, graph *audit.GraphRecorder) *query.InfraHandler {
	// SearchKey is assigned after the literal by startCoreInfraSearchKeyRead.
	// An empty ESHU_INFRA_SEARCH_KEY_READ builds a disabled reader; the probe
	// passes no graph runner so no background readiness refresher starts.
	searchKey, err := fulltext.Start(context.Background(), "", false, nil, nil, nil)
	if err != nil {
		panic(err)
	}
	return &query.InfraHandler{
		GraphBackend:       querycontract.GraphBackendNeo4j,
		Neo4j:              graph,
		Aggregates:         query.NewInfraResourceAggregateStoreWithReadStore(graph, store, nil),
		CloudResources:     query.NewPostgresCloudResourceListStoreWithReadStore(store),
		EcosystemSummaries: query.NewContentReaderWithReadStore(store),
		Logger:             slog.New(slog.DiscardHandler),
		SearchKey:          searchKey,
	}
}

func wiredImpactHandler(store db.ReadStore, graph *audit.GraphRecorder) *impact.Handler {
	return wiredImpactHandlerProfile(store, graph, "")
}

func wiredImpactHandlerProfile(store db.ReadStore, graph *audit.GraphRecorder, profile querycontract.QueryProfile) *impact.Handler {
	return &impact.Handler{
		Neo4j:                  graph,
		Content:                query.NewContentReaderWithReadStore(store),
		Profile:                profile,
		KubernetesPodTemplates: deployment.NewPostgresKubernetesPodTemplateStoreWithReadStore(store),
		ECSTasks:               deployment.NewPostgresECSTaskStore(store),
		CodeSurface:            query.NewChangeSurfaceCodeBackend(),
		TraceContext:           query.NewDeploymentTraceContext(),
		PathProbe:              query.NewImpactPathProbeBackend(),
		LiveKubernetes:         kubernetes.NewLiveEnricher(store, graph),
		Observability:          obsassets.NewObservabilityEnricher(store, graph),
		IncidentFleet:          incident.NewFleetEnricherWithReadStore(store, graph),
	}
}

func wiredSecurityHandler(store db.ReadStore, graph *audit.GraphRecorder, profile querycontract.QueryProfile) *querysecurity.Handler {
	return &querysecurity.Handler{
		Neo4j:                    graph,
		Content:                  query.NewContentReaderWithReadStore(store),
		AdvisoryEvidence:         advisory.NewPostgresEvidenceStoreWithReadModel(store, true),
		ImpactFindings:           supplyimpact.NewPostgresFindingStoreWithReadStore(store, true),
		ImpactAggregates:         supplyimpact.NewPostgresAggregateStoreWithReadStore(store, true),
		SecurityAlerts:           alerts.NewPostgresStoreWithReadStore(store),
		SecurityAlertAggregates:  alerts.NewPostgresAggregateStoreWithReadStore(store),
		ContainerImageIdentities: query.NewPostgresContainerImageIdentityStoreWithReadStore(store),
		ContainerImageAggregates: query.NewPostgresContainerImageIdentityAggregateStoreWithReadStore(store),
		SBOMAttachments:          query.NewPostgresSBOMAttestationAttachmentStoreWithReadStore(store),
		SBOMAttachmentAggregates: query.NewPostgresSBOMAttestationAttachmentAggregateStoreWithReadStore(store),
		CollectorReadiness:       querysecurity.NewPostgresCollectorReadinessSummaryStoreWithReadStore(store),
		FindingsCoverage:         querysecurity.NewPostgresFindingsCoverageStoreWithReadStore(store),
		CloudTrailActivity:       querycloudtrail.NewPostgresStoreWithReadStore(store),
		Profile:                  profile,
		PostureTimeout:           querysecurity.DefaultPostureTimeout,
	}
}

func wiredComputePostureHandler(store db.ReadStore, graph *audit.GraphRecorder, profile querycontract.QueryProfile) *computeposture.Handler {
	return &computeposture.Handler{
		Posture:       cloudposture.NewPostureReader(store),
		Accounts:      cloudposture.NewAccountMetadataReader(store),
		ECRReferences: computeposture.NewGraphECRRuntimeReferenceReader(graph, nil),
		Profile:       profile,
	}
}

func wiredRemediationProgressHandler(store db.ReadStore, profile querycontract.QueryProfile) *remediationprogress.Handler {
	return &remediationprogress.Handler{
		Service: remediationprogress.NewPostgresEvaluator(store, nil),
		Profile: profile,
	}
}

func wiredTrustedAdvisorHandler(store db.ReadStore, profile querycontract.QueryProfile) *trustedadvisor.Handler {
	return &trustedadvisor.Handler{
		Store:   cloudposture.NewTrustedAdvisorReader(store),
		Profile: profile,
	}
}

func wiredCompareHandler(store db.ReadStore, graph *audit.GraphRecorder) *compare.Handler {
	return &compare.Handler{Neo4j: graph, Content: query.NewContentReaderWithReadStore(store)}
}

func wiredEntityHandler(store db.ReadStore, graph *audit.GraphRecorder) *query.EntityHandler {
	// InfraSearchKey is assigned after the literal by startCoreInfraSearchKeyRead.
	// An empty ESHU_INFRA_SEARCH_KEY_READ builds a disabled reader; the probe
	// passes no graph runner so no background readiness refresher starts.
	searchKey, err := fulltext.Start(context.Background(), "", false, nil, nil, nil)
	if err != nil {
		panic(err)
	}
	return &query.EntityHandler{
		GraphBackend:             querycontract.GraphBackendNeo4j,
		Neo4j:                    graph,
		Content:                  query.NewContentReaderWithReadStore(store),
		CICDRunCorrelations:      cicd.NewPostgresRunCorrelationStoreWithReadStore(store),
		ContainerImageIdentities: query.NewPostgresContainerImageIdentityStoreWithReadStore(store),
		SBOMAttachments:          query.NewPostgresSBOMAttestationAttachmentStoreWithReadStore(store),
		ContentRelationships:     fallback.Builder{},
		InfraSearchKey:           searchKey,
		LiveKubernetes:           kubernetes.NewLiveEnricher(store, graph),
		Observability:            obsassets.NewObservabilityEnricher(store, graph),
		IncidentFleet:            incident.NewFleetEnricherWithReadStore(store, graph),
		SupplyChainPosture:       supplyreadmodel.NewPostureEnricher(store),
	}
}

func wiredRepositoryHandler(store *audit.Recorder, graph *audit.GraphRecorder) *repository.Handler {
	return wiredRepositoryHandlerAnswering(store, graph, nil)
}

// wiredRepositoryHandlerAnswering is wiredRepositoryHandler whose manifest
// dependency port reads through a recordingDBAnswering handle, so answer can
// walk the repository context route's manifest section through the delta
// overlay (manifestDeltaAnswer); a nil answer is the empty database.
func wiredRepositoryHandlerAnswering(store *audit.Recorder, graph *audit.GraphRecorder, answer sqlAnswer) *repository.Handler {
	return &repository.Handler{
		Neo4j:                      graph,
		Content:                    query.NewContentReaderWithReadStore(store),
		CICDRunCorrelations:        cicd.NewPostgresRunCorrelationStoreWithReadStore(store),
		ServiceCatalogCorrelations: service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(store),
		Freshness:                  pgstatus.NewInstrumentedRepositoryFreshnessStore(store, nil),
		Selections:                 pgstatus.NewPageSelectionStore(store),
		Retirements:                pgstatus.NewRetirementStore(store),
		ManifestDependencies:       manifest.NewPostgresManifestDependencyStore(recordingDBAnswering(store, answer), nil, nil),
		LiveKubernetes:             kubernetes.NewLiveEnricher(store, graph),
		Observability:              obsassets.NewObservabilityEnricher(store, graph),
		IncidentFleet:              incident.NewFleetEnricherWithReadStore(store, graph),
	}
}

func wiredImageHandler(graph *audit.GraphRecorder) *query.ImageHandler {
	return &query.ImageHandler{Neo4j: graph}
}

func wiredDependencyHandler(graph *audit.GraphRecorder) *dependency.Handler {
	return &dependency.Handler{Neo4j: graph}
}

func wiredCodeownersHandler(store db.ReadStore, graph *audit.GraphRecorder) *codeowners.Handler {
	return &codeowners.Handler{
		Neo4j:        graph,
		Content:      query.NewContentReaderWithReadStore(store),
		Correlations: service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(store),
	}
}

func wiredOwnershipHandler(store db.ReadStore, graph *audit.GraphRecorder) *queryownership.Handler {
	return &queryownership.Handler{
		Neo4j:                  graph,
		Content:                query.NewContentReaderWithReadStore(store),
		Correlations:           service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(store),
		TerraformStateARNs:     pgstatus.PostgresCloudInventoryEvidenceLoader{DB: store},
		TerraformStateBackends: tfstatebackend.NewResolver(pgtfstate.PostgresTerraformBackendQuery{DB: store}),
	}
}

// wiredStatusReader builds the status reader as newCoreStatusReader
// (serve_adapters_core.go) does: a snapshot reader over the status store with
// the summary reader the environment configures.
func wiredStatusReader(store db.ReadStore) status.Reader {
	summary, err := pgstatus.NewStatusSummaryReader(noEnv)
	if err != nil {
		panic(err)
	}
	return pgaccess.NewSnapshotStatusReader(store, func(queryer db.Queryer) status.Reader {
		return pgstatus.NewStatusStore(queryer).WithSummaryReader(summary)
	}, noop.NewTracerProvider().Tracer("audit"))
}

func wiredEvidenceHandler(store db.ReadStore, graph *audit.GraphRecorder) *evidence.Handler {
	return &evidence.Handler{
		Content:            query.NewContentReaderWithReadStore(store),
		AdmissionDecisions: query.NewPostgresAdmissionDecisionReadStoreWithReadStore(store),
		StatusReader:       wiredStatusReader(store),
		Neo4j:              graph,
		PacketResponder:    query.NewDeployableUnitPacketResponder(),
	}
}

func wiredContentHandler(store db.ReadStore) *contentread.ContentHandler {
	return &contentread.ContentHandler{
		Content:      query.NewContentReaderWithReadStore(store),
		HybridRanker: query.NewContentHybridRanker(true),
	}
}

func wiredLanguageHandler(store db.ReadStore, graph *audit.GraphRecorder) *language.Handler {
	return &language.Handler{Neo4j: graph, Content: query.NewContentReaderWithReadStore(store)}
}

func wiredIaCHandler(store db.ReadStore, graph *audit.GraphRecorder) *iac.Handler {
	return &iac.Handler{
		Content:      query.NewContentReaderWithReadStore(store),
		Reachability: iac.NewPostgresIaCReachabilityStoreWithReadStore(store),
		Management:   iac.NewPostgresIaCManagementStoreWithReadStore(store),
		Inventory:    iac.NewPostgresIaCInventoryStoreWithReadStore(store),
		Graph:        graph,
	}
}

func wiredServiceCatalogHandler(store db.ReadStore) *service.CatalogHandler {
	return &service.CatalogHandler{
		Content:      query.NewContentReaderWithReadStore(store),
		Correlations: service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(store),
	}
}

func wiredSemanticSearchHandler(store db.ReadStore) *semanticsearch.SemanticSearchHandler {
	config := defaultSemanticConfig()
	return &semanticsearch.SemanticSearchHandler{
		Index:         semanticsearch.NewPostgresSemanticSearchIndexStoreWithReadStore(store),
		ScopeResolver: query.NewPostgresSemanticSearchScopeResolver(store),
		SearchVectorReady: semanticsearch.NewPostgresSearchVectorReadyStoreWithReadStore(store,
			semanticsearch.SearchVectorBuildIdentity{
				ProviderProfileID:  config.ProviderProfileID,
				SourceClass:        config.SourceClass,
				EmbeddingModelID:   config.EmbeddingModelID,
				VectorIndexVersion: config.VectorIndexVersion,
			}),
	}
}

func wiredDeployConfigHandler(store db.ReadStore, graph *audit.GraphRecorder) *querydeployconfig.Handler {
	return &querydeployconfig.Handler{
		Store:   pgdeployconfig.NewStore(store),
		Neo4j:   graph,
		Content: query.NewContentReaderWithReadStore(store),
	}
}
