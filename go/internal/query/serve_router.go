// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/query/capability"
	"github.com/eshu-hq/eshu/go/internal/query/cicd"
	queryclouddns "github.com/eshu-hq/eshu/go/internal/query/cloud/dns"
	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	deployconfig "github.com/eshu-hq/eshu/go/internal/query/deploy/config"
	"github.com/eshu-hq/eshu/go/internal/query/entity/content/fallback"
	"github.com/eshu-hq/eshu/go/internal/query/iac"
	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/incident"
	"github.com/eshu-hq/eshu/go/internal/query/incident/store"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/manifest"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/observability/coverage"
	queryownership "github.com/eshu-hq/eshu/go/internal/query/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/package/registry"
	runtimedeclaration "github.com/eshu-hq/eshu/go/internal/query/runtime/declaration"
	"github.com/eshu-hq/eshu/go/internal/query/search/unscoped"
	"github.com/eshu-hq/eshu/go/internal/query/secrets"
	"github.com/eshu-hq/eshu/go/internal/query/semanticsearch"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	tfcatalog "github.com/eshu-hq/eshu/go/internal/query/terraform/catalog"
	"github.com/eshu-hq/eshu/go/internal/query/terraform/drift"
	"github.com/eshu-hq/eshu/go/internal/query/workitem"
	"github.com/eshu-hq/eshu/go/internal/searchembedruntime"
	"github.com/eshu-hq/eshu/go/internal/status"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgdeployconfig "github.com/eshu-hq/eshu/go/internal/storage/postgres/deploy/config"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// BuildCoreRouter wires every query handler from live stores and the
// binary-built auth wiring. The composition mirrors the retired cmd/api
// wiring (oracle 8a78eb3f48) re-derived in package query: same store
// implementations behind the same handler fields, no handler bodies carried
// over. Secret-sealed material never crosses this package (see
// secretcrypto_open_boundary_test.go): the binary builds the auth-family
// adapters in internal/core/auth and passes them through CoreAuthWiring.
// Nil-tolerant: a nil DB leaves Postgres-backed fields nil (handlers fail
// closed 503) while every handler stays non-nil so the served set mounts.
func BuildCoreRouter(deps CoreServeDeps) (*APIRouter, error) {
	stores, err := assembleCoreRouterStores(deps)
	if err != nil {
		return nil, err
	}
	router := newCoreReadRouterBase(deps, stores)
	completeCoreReadRouter(deps, stores, router)
	completeCoreStatusRouter(deps, stores, router)
	mountCoreAuthHandlers(router, deps.Auth)
	if err := wireCoreAdminRecovery(router, stores); err != nil {
		return nil, err
	}
	if err := startCoreInfraSearchKeyRead(deps.Getenv, router.Infra, router.Entities, deps.GraphBackend, deps.GraphDriven, stores.graph, stores.logger, stores.instruments); err != nil {
		return nil, err
	}
	if deps.NarrationPosture != nil && router.Status != nil {
		router.Status.NarrationPosture = deps.NarrationPosture
	}
	return router, nil
}

// coreRouterStores bundles the shared store handles BuildCoreRouter assembles.
type coreRouterStores struct {
	profile              QueryProfile
	logger               *slog.Logger
	instruments          *telemetry.Instruments
	writer               *sql.DB
	reader               db.ReadStore
	graph                GraphQuery
	content              ContentStore
	status               status.Reader
	metrics              MetricsTimeSeriesSource
	semantic             searchembedruntime.Config
	governanceAudit      GovernanceAuditSummaryReader
	manifestDependencies manifest.ManifestDependenciesReadAdmission
}

// assembleCoreRouterStores opens the shared read models: the Postgres
// reader, content reader, status snapshot reader, semantic embedder config,
// and governance audit store. The metrics source arrives prebuilt via deps
// (the binary owns store wiring); nil fails closed.
func assembleCoreRouterStores(deps CoreServeDeps) (*coreRouterStores, error) {
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	logger := coreLogger(deps.Logger)
	instruments := deps.Instruments
	var writer *sql.DB
	var reader db.ReadStore
	if deps.DB != nil {
		writer = deps.DB
		reader = pgstatus.NewSQLReadStore(writer)
	}
	contentSearchBudget, err := unscoped.BudgetFromEnv(getenvOrFunc(deps.Getenv))
	if err != nil {
		return nil, fmt.Errorf("configure content search budget: %w", err)
	}
	var contentReader ContentStore
	if reader != nil {
		contentReader = NewContentReaderWithReadStore(reader).
			WithInstruments(instruments).
			WithUnscopedSearch(contentSearchBudget, logger)
	}
	statusReader, err := newCoreStatusReader(reader, instruments, deps.Getenv)
	if err != nil {
		return nil, err
	}
	metricsSource := deps.Metrics
	semanticEmbedding, err := searchembedruntime.ConfigFromEnv(deps.Getenv, nil)
	if err != nil {
		return nil, err
	}
	return &coreRouterStores{
		profile:              profile,
		logger:               logger,
		instruments:          instruments,
		writer:               writer,
		reader:               reader,
		graph:                deps.Graph,
		content:              contentReader,
		status:               statusReader,
		metrics:              metricsSource,
		semantic:             semanticEmbedding,
		governanceAudit:      CoreGovernanceAuditStore(writer, instruments, logger),
		manifestDependencies: manifest.NewPostgresManifestDependencyStore(writer, instruments, logger),
	}, nil
}

// newCoreReadRouterBase mounts the first read-family group: repositories,
// code, content, infra, and semantic evidence.
func newCoreReadRouterBase(deps CoreServeDeps, stores *coreRouterStores) *APIRouter {
	profile, logger, instruments := stores.profile, stores.logger, stores.instruments
	reader, graphReader, contentReader := stores.reader, stores.graph, stores.content
	statusReader, semanticEmbedding, manifestDependencies := stores.status, stores.semantic, stores.manifestDependencies
	obsEnricher := obsassets.NewObservabilityEnricher(reader, graphReader)
	fleetEnricher := incident.NewFleetEnricherWithReadStore(reader, graphReader)
	return &APIRouter{
		Repositories: &RepositoryHandler{
			Neo4j:                      graphReader,
			Content:                    contentReader,
			CICDRunCorrelations:        cicd.NewPostgresRunCorrelationStoreWithReadStore(reader),
			ServiceCatalogCorrelations: service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(reader),
			Freshness:                  pgstatus.NewInstrumentedRepositoryFreshnessStore(reader, instruments),
			Selections:                 pgstatus.NewPageSelectionStore(reader),
			Retirements:                pgstatus.NewRetirementStore(reader),
			ManifestDependencies:       manifestDependencies,
			Profile:                    profile,
			Logger:                     logger,
			Instruments:                instruments,
			LiveKubernetes:             kubernetes.NewLiveEnricher(reader, graphReader),
			Observability:              obsEnricher,
			IncidentFleet:              fleetEnricher,
		},
		Entities: &EntityHandler{
			GraphBackend:             deps.GraphBackend,
			Neo4j:                    graphReader,
			Content:                  contentReader,
			CICDRunCorrelations:      cicd.NewPostgresRunCorrelationStoreWithReadStore(reader),
			ContainerImageIdentities: NewPostgresContainerImageIdentityStoreWithReadStore(reader),
			SBOMAttachments:          NewPostgresSBOMAttestationAttachmentStoreWithReadStore(reader),
			Profile:                  profile,
			Logger:                   logger,
			Instruments:              instruments,
			ContentRelationships:     fallback.Builder{},
			LiveKubernetes:           kubernetes.NewLiveEnricher(reader, graphReader),
			Observability:            obsEnricher,
			IncidentFleet:            fleetEnricher,
			SupplyChainPosture:       supplyreadmodel.NewPostureEnricher(reader),
		},
		Code: &CodeHandler{
			GraphBackend:         deps.GraphBackend,
			Neo4j:                graphReader,
			Content:              contentReader,
			CodeFlow:             codemodel.NewPostgresCodeFlowStoreWithReadStore(reader),
			Profile:              profile,
			HybridRanker:         newCoreCodeHybridRanker(semanticEmbedding),
			Logger:               logger,
			ContentRelationships: fallback.Builder{},
		},
		Language: &LanguageQueryHandler{
			Neo4j:       graphReader,
			Content:     contentReader,
			Profile:     profile,
			Logger:      logger,
			Instruments: instruments,
		},
		Content: &ContentHandler{
			Content:      contentReader,
			Profile:      profile,
			HybridRanker: newCoreContentHybridRanker(semanticEmbedding),
		},
		Infra: &InfraHandler{
			GraphBackend:       deps.GraphBackend,
			Neo4j:              graphReader,
			Aggregates:         NewInfraResourceAggregateStoreWithReadStore(graphReader, reader, instruments),
			CloudResources:     NewPostgresCloudResourceListStoreWithReadStore(reader),
			Profile:            profile,
			Instruments:        instruments,
			EcosystemSummaries: EcosystemSummariesFromContent(contentReader),
			Logger:             logger,
		},
		CloudRuntimeDrift: &CloudRuntimeDriftHandler{
			Store:   NewPostgresMultiCloudRuntimeDriftStoreWithReadStore(reader),
			Profile: profile,
		},
		TerraformConfigStateDrift: &TerraformConfigStateDriftHandler{
			Store:   drift.NewPostgresFindingStoreWithReadStore(reader),
			Profile: profile,
		},
		TerraformCatalog: &tfcatalog.Handler{
			Store:       tfcatalog.NewPostgresStoreWithReadStore(reader),
			Profile:     profile,
			Instruments: instruments,
		},
		IaC: &IaCHandler{
			Content:      contentReader,
			Reachability: iac.NewPostgresIaCReachabilityStoreWithReadStore(reader),
			Management:   iac.NewPostgresIaCManagementStoreWithReadStore(reader),
			Inventory:    iac.NewPostgresIaCInventoryStoreWithReadStore(reader),
			Graph:        graphReader,
			Profile:      profile,
		},
		Impact: &ImpactHandler{
			Neo4j:                  graphReader,
			Content:                contentReader,
			Profile:                profile,
			Logger:                 logger,
			Instruments:            instruments,
			KubernetesPodTemplates: deployment.NewPostgresKubernetesPodTemplateStoreWithReadStore(reader),
			ECSTasks:               deployment.NewPostgresECSTaskStore(reader),
			CodeSurface:            NewChangeSurfaceCodeBackend(),
			TraceContext:           NewDeploymentTraceContext(),
			PathProbe:              NewImpactPathProbeBackend(),
			LiveKubernetes:         kubernetes.NewLiveEnricher(reader, graphReader),
			Observability:          obsEnricher,
			IncidentFleet:          fleetEnricher,
		},
		Evidence: &EvidenceHandler{
			Content:            contentReader,
			AdmissionDecisions: NewPostgresAdmissionDecisionReadStoreWithReadStore(reader),
			Profile:            profile,
			StatusReader:       statusReader,
			Neo4j:              graphReader,
			PacketResponder:    NewDeployableUnitPacketResponder(),
		},
		Documentation: &DocumentationHandler{
			Content:    contentReader,
			Aggregates: NewPostgresDocumentationFindingAggregateStoreWithReadStore(reader),
			Profile:    profile,
		},
		SemanticEvidence: &SemanticEvidenceHandler{
			Content: contentReader,
			Profile: profile,
		},
		SemanticSearch: &SemanticSearchHandler{
			Index:         semanticsearch.NewPostgresSemanticSearchIndexStoreWithReadStore(reader),
			LocalHybrid:   newCoreSemanticSearchHybrid(reader, semanticEmbedding, instruments),
			ScopeResolver: newCoreSemanticSearchScopeResolver(reader, instruments),
			Profile:       profile,
			SearchVectorReady: semanticsearch.NewPostgresSearchVectorReadyStoreWithReadStore(reader,
				SearchVectorBuildIdentity{
					ProviderProfileID:  semanticEmbedding.ProviderProfileID,
					SourceClass:        semanticEmbedding.SourceClass,
					EmbeddingModelID:   semanticEmbedding.EmbeddingModelID,
					VectorIndexVersion: semanticEmbedding.VectorIndexVersion,
				}),
		},
	}
}

// mountCoreAuthHandlers assigns the binary-built auth-family handlers,
// falling back to empty fail-closed handlers when the binary passes none
// (tests). Every route stays mounted in both postures.
func mountCoreAuthHandlers(router *APIRouter, auth *CoreAuthWiring) {
	if auth == nil {
		auth = &CoreAuthWiring{}
	}
	router.LocalIdentity = firstNonNilAuth(auth.LocalIdentity, &LocalIdentityHandler{})
	router.BrowserSessions = firstNonNilAuth(auth.BrowserSessions, &BrowserSessionHandler{})
	router.SessionList = firstNonNilAuth(auth.SessionList, &BrowserSessionListHandler{})
	router.AdminIdentityReads = firstNonNilAuth(auth.AdminIdentityReads, &AdminIdentityReadHandler{})
	router.AdminIdentityMutations = firstNonNilAuth(auth.AdminIdentityMutations, &AdminIdentityMutationHandler{})
	router.Profile = firstNonNilAuth(auth.Profile, &ProfileHandler{})
	router.SignInPolicyReads = firstNonNilAuth(auth.SignInPolicyReads, &SignInPolicyReadHandler{})
	router.SignInPolicyMutations = firstNonNilAuth(auth.SignInPolicyMutations, &SignInPolicyMutationHandler{})
	router.Setup = firstNonNilAuth(auth.Setup, &SetupHandler{})
	router.OIDCLogin = firstNonNilAuth(auth.OIDCLogin, &OIDCLoginHandler{})
	router.SAML = firstNonNilAuth(auth.SAML, &SAMLHandler{})
	router.GitHubLogin = firstNonNilAuth(auth.GitHubLogin, &GitHubLoginHandler{})
	router.AuthProviders = firstNonNilAuth(auth.AuthProviders, &AuthProviderListHandler{})
	router.AdminProviderConfigReads = firstNonNilAuth(auth.AdminProviderConfigReads, &AdminProviderConfigReadHandler{})
	router.AdminProviderConfigMutations = firstNonNilAuth(auth.AdminProviderConfigMutations, &AdminProviderConfigMutationHandler{})
}

// firstNonNilAuth returns the primary handler, or the empty fail-closed
// fallback when the binary passed none.
func firstNonNilAuth[T any](primary, fallback *T) *T {
	if primary != nil {
		return primary
	}
	return fallback
}

// completeCoreReadRouter mounts the second read-family group: package,
// dependency, service, supply chain, and admin read models.
func completeCoreReadRouter(deps CoreServeDeps, stores *coreRouterStores, router *APIRouter) {
	profile, logger, instruments := stores.profile, stores.logger, stores.instruments
	writer, reader, graphReader := stores.writer, stores.reader, stores.graph
	contentReader, manifestDependencies := stores.content, stores.manifestDependencies
	router.GraphEntityInventory = &GraphEntityInventoryHandler{Neo4j: graphReader, Profile: profile}
	router.CloudInventory = &CloudInventoryHandler{Content: contentReader, Profile: profile}
	router.CloudDNS = &queryclouddns.Handler{Store: queryclouddns.NewPostgresReader(reader), Profile: profile}
	router.SSMHostInventory = &SSMHostInventoryHandler{
		Content: contentReader,
		Graph:   graphReader,
		Profile: profile,
		Bounds:  loadCoreSSMHostBounds(deps.Getenv),
		Now:     time.Now,
	}

	router.PackageRegistry = &PackageRegistryHandler{
		Neo4j:              graphReader,
		Content:            contentReader,
		Correlations:       registry.NewPostgresCorrelationStoreWithReadStore(reader),
		Aggregates:         NewGraphPackageRegistryAggregateStore(graphReader),
		CollectorReadiness: NewPostgresCollectorListReadinessStoreWithReadStore(reader),
		Profile:            profile,
	}
	router.Dependencies = &DependenciesHandler{
		Neo4j:       graphReader,
		Profile:     profile,
		Instruments: instruments,
	}
	router.ManifestDependencies = &manifest.Handler{
		Store:       manifestDependencies,
		Profile:     profile,
		Instruments: instruments,
	}
	router.CodeownersOwnership = &CodeownersOwnershipHandler{
		Neo4j:        graphReader,
		Content:      contentReader,
		Correlations: service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(reader),
		Profile:      profile,
		Instruments:  instruments,
	}
	var ownershipCorrelations ServiceCatalogCorrelationStore
	if reader != nil {
		ownershipCorrelations = service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(reader)
	}
	router.Ownership = &queryownership.Handler{
		Neo4j:        graphReader,
		Content:      contentReader,
		Correlations: ownershipCorrelations,
		Profile:      profile,
		Instruments:  instruments,
	}
	router.RuntimeDeclarations = &runtimedeclaration.Handler{
		Neo4j:       graphReader,
		Profile:     profile,
		Instruments: instruments,
	}
	var deployConfigStore *pgdeployconfig.Store
	if reader != nil {
		deployConfigStore = pgdeployconfig.NewStore(reader)
	}
	router.DeployConfig = &deployconfig.Handler{
		Store:       deployConfigStore,
		Neo4j:       graphReader,
		Content:     contentReader,
		Profile:     profile,
		Instruments: instruments,
	}
	router.CICD = &CICDHandler{
		Content:            contentReader,
		Correlations:       cicd.NewPostgresRunCorrelationStoreWithReadStore(reader),
		Aggregates:         cicd.NewPostgresRunCorrelationAggregateStoreWithReadStore(reader),
		ReadModel:          cicd.NewPostgresReadModelStoreWithReadStore(reader),
		CollectorReadiness: NewPostgresCollectorListReadinessStoreWithReadStore(reader),
		Profile:            profile,
		Logger:             logger,
	}
	router.ServiceCatalog = &ServiceCatalogHandler{
		Content:      contentReader,
		Correlations: service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(reader),
		Profile:      profile,
	}
	kubernetesRepoBinder, kubernetesTopology := kubernetes.NewGraphReaders(graphReader)
	router.Kubernetes = &KubernetesHandler{
		Correlations: kubernetes.NewPostgresCorrelationStoreWithReadStore(reader),
		LiveObjects:  kubernetes.NewPostgresLiveObjectStoreWithReadStore(reader),
		RepoBinder:   kubernetesRepoBinder,
		Topology:     kubernetesTopology,
		Profile:      profile,
	}
	router.SecretsIAM = &SecretsIAMHandler{
		IdentityTrustChains:          secrets.NewPostgresIAMIdentityTrustChainStoreWithReadStore(reader),
		PrivilegePostureObservations: secrets.NewPostgresIAMPrivilegePostureObservationStoreWithReadStore(reader),
		SecretAccessPaths:            secrets.NewPostgresIAMSecretAccessPathStoreWithReadStore(reader),
		PostureGaps:                  secrets.NewPostgresIAMPostureGapStoreWithReadStore(reader),
		Summary:                      secrets.NewPostgresIAMPostureSummaryStoreWithReadStore(reader),
		VaultInventory:               secrets.NewPostgresVaultInventoryStoreWithReadStore(reader),
		GrantPosture:                 NewGraphSecretsIAMGrantPostureStore(graphReader),
		Profile:                      profile,
	}
	router.SupplyChain = newCoreSupplyChainHandler(
		NewPostgresVulnerabilitySuppressionMutationStore(writer),
		reader, graphReader, contentReader, profile,
		SupplyChainImpactWinnersReadEnabled(coreEnvOrEmpty(deps.Getenv, SupplyChainImpactWinnersReadEnv)),
		logger, instruments,
	)
	if catalogStore, ok := router.SupplyChain.AdvisoryCatalog.(PostgresAdvisoryCatalogStore); ok {
		catalogStore.ReadFromRollup = advisory.RollupReadEnabled(coreEnvOrEmpty(deps.Getenv, advisory.RollupReadEnv))
		router.SupplyChain.AdvisoryCatalog = catalogStore
	}
	router.SupplyChainReadModel = &supplyreadmodel.Handler{Store: supplyreadmodel.NewPostgresStoreWithReadStore(reader), Content: contentReader, Profile: profile, Logger: logger}
	router.Security = newCoreSecurityHandler(reader, graphReader, contentReader, router.SupplyChain, profile, instruments, logger, deps.Getenv)
	wireCoreCloudPostureSecurityHandlers(router, reader, graphReader, profile, instruments, logger)
	router.ObservabilityCoverage = &ObservabilityCoverageHandler{
		Content:      contentReader,
		Correlations: coverage.NewPostgresCorrelationStoreWithReadStore(reader),
		Profile:      profile,
	}
	var obsAssetStore obsassets.ObservabilityAssetStore
	var incidentFleetStore incident.FleetStore
	if reader != nil {
		obsAssetStore, incidentFleetStore = obsassets.NewPostgresAssetStoreWithReadStore(reader), incident.NewPostgresFleetStoreWithReadStore(reader)
	}
	router.ObservabilityAssets = &obsassets.Handler{Assets: obsAssetStore, Binder: obsassets.NewGraphAssetBinder(graphReader), Profile: profile}
	router.Images = &ImageHandler{Neo4j: graphReader, Profile: profile}
	router.TagHistory = &TagHistoryHandler{Neo4j: graphReader, Profile: profile}
	router.Incident = &IncidentHandler{
		Context:          NewPostgresIncidentContextStoreWithReadStore(reader),
		Authorizer:       store.NewPostgresIncidentRepositoryAuthorizerWithReadStore(reader),
		Fleet:            &incident.FleetHandler{Store: incidentFleetStore, Profile: profile},
		Observability:    obsassets.NewObservabilityEnricher(reader, graphReader),
		IncidentFleet:    incident.NewFleetEnricher(incidentFleetStore, graphReader),
		SecurityFindings: incident.NewGraphFindingLinkEnricher(graphReader),
		Logger:           logger,
		Profile:          profile,
	}
	router.WorkItems = &WorkItemHandler{Evidence: workitem.NewPostgresEvidenceStoreWithReadStore(reader), ReadModel: workitem.NewPostgresReadModelStoreWithReadStore(reader), Profile: profile}
	router.Visualization = &VisualizationHandler{}
	router.Freshness = newCoreFreshnessHandler(reader, profile, deps.Getenv)
}

// completeCoreStatusRouter mounts the status surface, admin surface, and
// ask handler: the last mount group.
func completeCoreStatusRouter(deps CoreServeDeps, stores *coreRouterStores, router *APIRouter) {
	profile := stores.profile
	instruments := stores.instruments
	router.Status = &StatusHandler{
		Neo4j:           stores.graph,
		GraphBackend:    deps.GraphBackend,
		DB:              stores.writer,
		StatusReader:    stores.status,
		Retirements:     pgstatus.NewRetirementStore(stores.reader),
		GovernanceAudit: stores.governanceAudit,
		Profile:         profile,
		Governance:      deps.Governance,
		LiveActivity:    pgstatus.NewInstrumentedLiveActivityStore(stores.reader, instruments),
	}
	router.ComponentExtensions = &ComponentExtensionsHandler{ComponentHome: deps.ComponentHome, Policy: deps.ComponentPolicy, Profile: profile}
	router.ExtractionReadiness = &CollectorExtractionReadinessHandler{Profile: profile}
	router.FactSchemaVersions = &FactSchemaVersionHandler{Profile: profile}
	router.Playbooks = &QueryPlaybookHandler{Profile: profile}
	router.InvestigationWorkflows = &InvestigationWorkflowHandler{Profile: profile}
	router.Metrics = &MetricsHandler{Source: stores.metrics, Profile: profile}
	router.Capabilities = &capability.Handler{Profile: profile}
	router.SurfaceInventory = &SurfaceInventoryHandler{Profile: profile}
	router.Compare = &CompareHandler{Neo4j: stores.graph, Content: stores.content, Profile: profile}
	router.Admin = &AdminHandler{
		Store:          NewPostgresAdminStore(stores.writer, instruments),
		ReadStore:      newCoreAdminReadStore(stores.reader),
		Audit:          coreRecoveryAuditAppender(stores.governanceAudit),
		Instruments:    instruments,
		OmitProofReads: deps.AdminProofExternal,
		Completeness: &admin.DeltaUnionCompletenessChecker{
			Active: pgstatus.NewFactStore(pgstatus.SQLDB{DB: stores.writer}),
			Graph:  stores.graph,
		},
	}
}
