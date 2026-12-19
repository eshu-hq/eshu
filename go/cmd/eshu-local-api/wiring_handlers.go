// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"database/sql"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"

	"github.com/eshu-hq/eshu/go/internal/cli/support"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin/retirement"
	"github.com/eshu-hq/eshu/go/internal/query/cicd"
	deployconfig "github.com/eshu-hq/eshu/go/internal/query/deploy/config"
	"github.com/eshu-hq/eshu/go/internal/query/incident"
	"github.com/eshu-hq/eshu/go/internal/query/incident/store"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/observability/coverage"
	"github.com/eshu-hq/eshu/go/internal/query/package/registry"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/secrets"
	querysecurity "github.com/eshu-hq/eshu/go/internal/query/security"
	querycloudtrail "github.com/eshu-hq/eshu/go/internal/query/security/cloudtrail"
	computeposture "github.com/eshu-hq/eshu/go/internal/query/security/compute/posture"
	remediationprogress "github.com/eshu-hq/eshu/go/internal/query/security/progress"
	trustedadvisor "github.com/eshu-hq/eshu/go/internal/query/security/trusted/advisor"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/alerts"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/query/workitem"
	"github.com/eshu-hq/eshu/go/internal/serviceintelhttp"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	pgdeployconfig "github.com/eshu-hq/eshu/go/internal/storage/postgres/deploy/config"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func newDeployConfigHandler(
	reader db.ReadStore,
	neo4jReader query.GraphQuery,
	contentReader query.ContentStore,
	queryProfile query.QueryProfile,
	instruments *telemetry.Instruments,
) *deployconfig.Handler {
	var store *pgdeployconfig.Store
	if reader != nil {
		store = pgdeployconfig.NewStore(reader)
	}
	return &deployconfig.Handler{
		Store:       store,
		Neo4j:       neo4jReader,
		Content:     contentReader,
		Profile:     queryProfile,
		Instruments: instruments,
	}
}

// newIncidentEvidenceSourceWithReadStore builds the durable incident evidence source for the
// service intelligence report's incidents_support section: a catalog-service-id
// resolver plus an incident evidence loader, both over the shared Postgres query
// surface. The logger surfaces ambiguous-catalog and load failures to operators.
func newIncidentEvidenceSourceWithReadStore(reader db.Queryer, logger *slog.Logger) serviceintelhttp.IncidentEvidenceSource {
	return serviceintelhttp.NewDurableIncidentEvidenceSource(
		pgstatus.NewServiceCatalogIDResolver(reader),
		pgstatus.NewServiceIncidentEvidenceLoader(reader),
		logger,
	)
}

// newSupplyChainEvidenceSource builds the durable supply-chain evidence source
// for the service intelligence report's supply_chain section over the shared
// Postgres aggregate read model. The logger surfaces load failures to operators.
func newSupplyChainEvidenceSource(writer *sql.DB, logger *slog.Logger, readImpactFromWinners bool, instruments *telemetry.Instruments) serviceintelhttp.SupplyChainEvidenceSource {
	return newSupplyChainEvidenceSourceWithReadStore(pgstatus.NewSQLReadStore(writer), logger, readImpactFromWinners, instruments)
}

func newSupplyChainEvidenceSourceWithReadStore(reader db.ReadStore, logger *slog.Logger, readImpactFromWinners bool, instruments *telemetry.Instruments) serviceintelhttp.SupplyChainEvidenceSource {
	store := impact.NewPostgresAggregateStoreWithReadStore(reader, readImpactFromWinners)
	store.Logger = logger
	store.Instruments = instruments
	findingsStore := impact.NewPostgresFindingStoreWithReadStore(reader, readImpactFromWinners)
	findingsStore.Instruments = instruments
	return serviceintelhttp.NewDurableSupplyChainEvidenceSource(
		store,
		logger,
	).WithFindingsStore(findingsStore)
}

// newSupplyChainHandler builds the supply-chain read handler with its full set
// of Postgres-backed evidence, advisory, impact, container-image, and security
// alert stores. Extracted from newRouter to keep wiring.go cohesive; the field
// wiring is identical to the inline construction it replaced.
//
// The single bounded mutation travels through the versioned #8872
// suppression admission contract, not a *sql.DB writer handle: the caller
// binds the core-owned admission implementation and the handler carries the
// port.
func newSupplyChainHandler(
	suppressionAdmission query.SuppressionAdmission,
	reader db.ReadStore,
	neo4jReader query.GraphQuery,
	contentReader query.ContentStore,
	profile query.QueryProfile,
	readImpactFromWinners bool,
	logger *slog.Logger,
	instruments *telemetry.Instruments,
) *query.SupplyChainHandler {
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
	advisoryCatalog := advisory.NewPostgresCatalogStoreWithReadModel(
		reader,
		advisory.RollupReadEnabled(os.Getenv(advisory.RollupReadEnv)),
	)
	advisoryCatalog.Instruments = instruments
	return &query.SupplyChainHandler{
		Neo4j:                        neo4jReader,
		Logger:                       logger,
		Content:                      contentReader,
		SBOMAttachments:              query.NewPostgresSBOMAttestationAttachmentStoreWithReadStore(reader),
		SBOMAttachmentAggregates:     query.NewPostgresSBOMAttestationAttachmentAggregateStoreWithReadStore(reader),
		AdvisoryEvidence:             advisory.NewPostgresEvidenceStoreWithReadModel(reader, readImpactFromWinners),
		AdvisoryCatalog:              advisoryCatalog,
		ImpactFindings:               impactFindings,
		ImpactAggregates:             impactAggregates,
		ImpactGroupedInventory:       impactGrouped,
		ImpactExplanations:           impactExplanations,
		ContainerImageIdentities:     query.NewPostgresContainerImageIdentityStoreWithReadStore(reader),
		ContainerImageAggregates:     query.NewPostgresContainerImageIdentityAggregateStoreWithReadStore(reader),
		SecurityAlerts:               alerts.NewPostgresStoreWithReadStore(reader),
		SecurityAlertAggregates:      alerts.NewPostgresAggregateStoreWithReadStore(reader),
		Readiness:                    impact.NewPostgresReadinessStoreWithReadStore(reader),
		SuppressionMutations:         suppressionAdmission,
		CloudResourceInventory:       query.NewPostgresCloudResourceListStoreWithReadStore(reader),
		KubernetesWorkloadInventory:  kubernetes.NewPostgresRuntimeWorkloadStoreWithReadStore(reader),
		CollectorReadiness:           query.NewPostgresCollectorListReadinessStoreWithReadStore(reader),
		SecurityAlertCollectionState: query.NewPostgresSecurityAlertCollectionStateStoreWithReadStore(reader),
		PacketResponder:              query.NewSupplyChainImpactPacketResponder(),
		Profile:                      profile,
		Instruments:                  instruments,
	}
}

// newRetirementHandler builds the operator repository retirement trigger
// handler with its catalog reader and core-owned trigger.
//
// The single bounded trigger travels through the versioned #8872
// retirement admission contract, not a direct trigger handle: the caller
// binds the core-owned mark/fence/purge Trigger implementation and the
// handler carries the port. See retirement.RetirementAdmission.
func newRetirementHandler(
	catalog retirement.Catalog,
	triggerer query.RetirementAdmission,
	audit query.GovernanceAuditAppender,
) *query.AdminRetirementHandler {
	return &query.AdminRetirementHandler{
		Catalog:   catalog,
		Triggerer: triggerer,
		Audit:     audit,
	}
}

// newScopeRetirementHandler builds the standalone collector scope retirement
// handler (#12770) with read-only GraphQuery preview and core admission store.
func newScopeRetirementHandler(
	store query.ScopeRetirementAdmission,
	graph query.GraphQuery,
	audit query.GovernanceAuditAppender,
) *query.AdminScopeRetirementHandler {
	return &query.AdminScopeRetirementHandler{Store: store, Graph: graph, Audit: audit}
}

// newTerminalFailureHandler builds the operator terminal-failure
// acknowledgement handler with its full set of core-owned backing stores.
//
// The single bounded mutation travels through the versioned #8872
// terminal-failure admission contract, not a *sql.DB writer handle: the
// caller binds the core-owned admission implementation and the handler
// carries the port. The shared replay idempotency ledger travels through
// the versioned #8872 replay-ledger admission contract the same way; see
// acknowledgement.ReplayLedgerAdmission.
func newTerminalFailureHandler(
	terminalFailureAdmission query.TerminalFailureAdmission,
	ledger query.ReplayLedgerAdmission,
	audit query.GovernanceAuditAppender,
	instruments *telemetry.Instruments,
) *query.AdminTerminalFailureHandler {
	return &query.AdminTerminalFailureHandler{
		Acknowledger: terminalFailureAdmission,
		Ledger:       ledger,
		Audit:        audit,
		Instruments:  instruments,
	}
}

// newSecretsIAMHandler builds the secrets/IAM posture read handler over its
// Postgres trust-chain, privilege-posture, access-path, gap, and summary
// stores plus the graph-backed S3 external-principal grant posture reader
// (issue #5643).
func newSecretsIAMHandler(
	reader db.ReadStore,
	neo4jReader query.GraphQuery,
	profile query.QueryProfile,
) *query.SecretsIAMHandler {
	return &query.SecretsIAMHandler{
		IdentityTrustChains:          secrets.NewPostgresIAMIdentityTrustChainStoreWithReadStore(reader),
		PrivilegePostureObservations: secrets.NewPostgresIAMPrivilegePostureObservationStoreWithReadStore(reader),
		SecretAccessPaths:            secrets.NewPostgresIAMSecretAccessPathStoreWithReadStore(reader),
		PostureGaps:                  secrets.NewPostgresIAMPostureGapStoreWithReadStore(reader),
		Summary:                      secrets.NewPostgresIAMPostureSummaryStoreWithReadStore(reader),
		VaultInventory:               secrets.NewPostgresVaultInventoryStoreWithReadStore(reader),
		GrantPosture:                 query.NewGraphSecretsIAMGrantPostureStore(neo4jReader),
		Profile:                      profile,
	}
}

// newPackageRegistryHandler builds the package-registry read handler over the
// graph reader, content store, and Postgres correlation/aggregate stores.
func newPackageRegistryHandler(
	reader db.ReadStore,
	neo4jReader query.GraphQuery,
	contentReader query.ContentStore,
	profile query.QueryProfile,
) *query.PackageRegistryHandler {
	return &query.PackageRegistryHandler{
		Neo4j:              neo4jReader,
		Content:            contentReader,
		Correlations:       registry.NewPostgresCorrelationStoreWithReadStore(reader),
		Aggregates:         query.NewGraphPackageRegistryAggregateStore(neo4jReader),
		CollectorReadiness: query.NewPostgresCollectorListReadinessStoreWithReadStore(reader),
		Profile:            profile,
	}
}

// newCICDHandler builds the CI/CD read handler over the content store and the
// Postgres run-correlation and aggregate stores.
func newCICDHandler(reader db.ReadStore, contentReader query.ContentStore, profile query.QueryProfile, logger *slog.Logger) *query.CICDHandler {
	return &query.CICDHandler{
		Content:            contentReader,
		Correlations:       cicd.NewPostgresRunCorrelationStoreWithReadStore(reader),
		Aggregates:         cicd.NewPostgresRunCorrelationAggregateStoreWithReadStore(reader),
		ReadModel:          cicd.NewPostgresReadModelStoreWithReadStore(reader),
		CollectorReadiness: query.NewPostgresCollectorListReadinessStoreWithReadStore(reader),
		Profile:            profile,
		Logger:             logger,
	}
}

func newSupplyChainReadModelHandler(reader db.ReadStore, contentReader query.ContentStore, profile query.QueryProfile, logger *slog.Logger) *supplyreadmodel.Handler {
	return &supplyreadmodel.Handler{
		Store:   supplyreadmodel.NewPostgresStoreWithReadStore(reader),
		Content: contentReader,
		Profile: profile,
		Logger:  logger,
	}
}

// newServiceCatalogHandler builds the service-catalog read handler over the
// content store and Postgres service-catalog correlation store.
func newServiceCatalogHandler(reader db.ReadStore, contentReader query.ContentStore, profile query.QueryProfile) *query.ServiceCatalogHandler {
	return &query.ServiceCatalogHandler{
		Content:      contentReader,
		Correlations: service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(reader),
		Profile:      profile,
	}
}

// newKubernetesHandler builds the Kubernetes read handler over the Postgres
// Kubernetes correlation store, the kubernetes_live_objects_current live
// object read model, and the graph topology reader that serves the topology
// route and the repo_id binding (#12232).
func newKubernetesHandler(reader db.ReadStore, graph query.GraphQuery, profile query.QueryProfile) *query.KubernetesHandler {
	repoBinder, topology := kubernetes.NewGraphReaders(graph)
	return &query.KubernetesHandler{
		Correlations: kubernetes.NewPostgresCorrelationStoreWithReadStore(reader),
		LiveObjects:  kubernetes.NewPostgresLiveObjectStoreWithReadStore(reader),
		RepoBinder:   repoBinder,
		Topology:     topology,
		Profile:      profile,
	}
}

// newObservabilityCoverageHandler builds the observability-coverage read handler
// over the content store and Postgres coverage correlation store.
func newObservabilityCoverageHandler(reader db.ReadStore, contentReader query.ContentStore, profile query.QueryProfile) *query.ObservabilityCoverageHandler {
	return &query.ObservabilityCoverageHandler{
		Content:      contentReader,
		Correlations: coverage.NewPostgresCorrelationStoreWithReadStore(reader),
		Profile:      profile,
	}
}

// newObservabilityAssetsHandler builds the fleet observability assets read
// handler over observability_assets_current and the Neo4j graph binder (#12237).
func newObservabilityAssetsHandler(reader db.ReadStore, graph query.GraphQuery, profile query.QueryProfile) *obsassets.Handler {
	var assetStore obsassets.ObservabilityAssetStore
	if reader != nil {
		assetStore = obsassets.NewPostgresAssetStoreWithReadStore(reader)
	}
	return &obsassets.Handler{
		Assets:  assetStore,
		Binder:  obsassets.NewGraphAssetBinder(graph),
		Profile: profile,
	}
}

// newIncidentHandler builds the incident read handler over the Postgres incident
// context store (with its catalog, CI/CD and image sub-stores, #11848) and the
// repository authorizer that gates incident access.
func newIncidentHandler(reader db.ReadStore, profile query.QueryProfile) *query.IncidentHandler {
	return newIncidentHandlerWithGraph(reader, nil, nil, profile)
}

// newIncidentHandlerWithGraph builds the incident read handler with fleet
// incident/PagerDuty routes and bounded observability/PagerDuty enrichers
// (#12237).
func newIncidentHandlerWithGraph(reader db.ReadStore, graph query.GraphQuery, logger *slog.Logger, profile query.QueryProfile) *query.IncidentHandler {
	var fleetStore incident.FleetStore
	if reader != nil {
		fleetStore = incident.NewPostgresFleetStoreWithReadStore(reader)
	}
	return &query.IncidentHandler{
		Context:          query.NewPostgresIncidentContextStoreWithReadStore(reader),
		Authorizer:       store.NewPostgresIncidentRepositoryAuthorizerWithReadStore(reader),
		Fleet:            &incident.FleetHandler{Store: fleetStore, Profile: profile},
		Observability:    obsassets.NewObservabilityEnricher(reader, graph),
		IncidentFleet:    incident.NewFleetEnricher(fleetStore, graph),
		SecurityFindings: incident.NewGraphFindingLinkEnricher(graph),
		Logger:           logger,
		Profile:          profile,
	}
}

// newWorkItemHandler builds the work-item read handler over the Postgres
// work-item evidence store.
func newWorkItemHandler(reader db.ReadStore, profile query.QueryProfile) *query.WorkItemHandler {
	return &query.WorkItemHandler{
		Evidence:  workitem.NewPostgresEvidenceStoreWithReadStore(reader),
		ReadModel: workitem.NewPostgresReadModelStoreWithReadStore(reader),
		Profile:   profile,
	}
}

// newLedgerReadStatusStore builds the changed-since reader with the PR-3c
// ledger-read switch resolved once per process (#7127). The flag defaults
// off: the read path then issues no ledger SQL.
func newLedgerReadStatusStore(reader db.ReadStore) pgstatus.StatusStore {
	store := pgstatus.NewStatusStore(reader)
	store.LedgerReadEnabled = linksfreshnessstore.ReadEnabled(os.Getenv)
	return store
}

// newFreshnessHandler builds the freshness read handler. The generation,
// changed-since, and service-changed-since readers are all backed by the
// Postgres status store, and the service-ownership resolver by the
// service-catalog correlation read model; all remain nil when db is nil,
// matching the prior inline behavior in newRouter.
func newFreshnessHandler(reader db.ReadStore, profile query.QueryProfile) *query.FreshnessHandler {
	var (
		generationLifecycle query.GenerationLifecycleReader
		changedSince        query.ChangedSinceReader
		serviceChangedSince query.ServiceChangedSinceReader
	)
	if reader != nil {
		generationLifecycle = pgstatus.NewStatusStore(reader)
		changedSince = newLedgerReadStatusStore(reader)
		serviceChangedSince = pgstatus.NewStatusStore(reader)
	}
	return &query.FreshnessHandler{
		Generations:         generationLifecycle,
		ChangedSince:        changedSince,
		ServiceChangedSince: serviceChangedSince,
		Profile:             profile,
	}
}

// mountCLISupportEndpoints registers the CLI-support endpoints for the
// extracted thin CLI (8874 S4): packet rendering, offline report
// composition, bundle capture and validation, answer-quality scoring. It
// lives here rather than inline in wireAPI to keep wiring.go cohesive; the
// handlers are pure functions of the request body, so no stores are needed
// (unlike the Postgres-backed service-intelligence handlers above).
// Mounted separately from the query router for the same reason as
// serviceintelhttp: the handler package imports query, serviceintel,
// reportbundle, and answerquality, and the query package must not depend
// on it back.
func mountCLISupportEndpoints(apiMux *http.ServeMux) {
	(&support.Handlers{}).Mount(apiMux)
}

// newSecurityHandler builds the security posture and CVE correlation read
// handler over the graph query port, content store, and supply-chain stores.
func newSecurityHandler(
	reader db.ReadStore,
	neo4jReader query.GraphQuery,
	contentReader query.ContentStore,
	supplyChain *query.SupplyChainHandler,
	profile query.QueryProfile,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *querysecurity.Handler {
	h := &querysecurity.Handler{
		Neo4j:              neo4jReader,
		Content:            contentReader,
		CollectorReadiness: querysecurity.NewPostgresCollectorReadinessSummaryStoreWithReadStore(reader),
		FindingsCoverage:   querysecurity.NewPostgresFindingsCoverageStoreWithReadStore(reader),
		CloudTrailActivity: querycloudtrail.NewPostgresStoreWithReadStore(reader),
		PostureTimeout:     querysecurity.ResolvePostureTimeout(os.Getenv, logger),
		Profile:            profile,
		Instruments:        instruments,
		Logger:             logger,
	}
	if supplyChain != nil {
		h.AdvisoryEvidence = supplyChain.AdvisoryEvidence
		h.ImpactFindings = supplyChain.ImpactFindings
		h.ImpactAggregates = supplyChain.ImpactAggregates
		h.SecurityAlerts = supplyChain.SecurityAlerts
		h.SecurityAlertAggregates = supplyChain.SecurityAlertAggregates
		h.ContainerImageIdentities = supplyChain.ContainerImageIdentities
		h.ContainerImageAggregates = supplyChain.ContainerImageAggregates
		h.SBOMAttachments = supplyChain.SBOMAttachments
		h.SBOMAttachmentAggregates = supplyChain.SBOMAttachmentAggregates
	}
	return h
}

func wireCloudPostureSecurityHandlers(
	router *query.APIRouter,
	reader db.ReadStore,
	graphReader querycontract.GraphQuery,
	profile query.QueryProfile,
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

// readSunsetDate returns the date for the Sunset response header, read from
// ESHU_API_V0_SUNSET_DATE. If set, the value is validated against RFC 1123
// (http.TimeFormat); a parse failure falls back to the default with a warning.
func readSunsetDate(getenv func(string) string) string {
	const defaultDate = "Thu, 01 Jul 2027 00:00:00 GMT"
	if v := getenv("ESHU_API_V0_SUNSET_DATE"); v != "" {
		if _, err := time.Parse(time.RFC1123, v); err == nil {
			return v
		}
		slog.Warn(
			"ESHU_API_V0_SUNSET_DATE parse failed, using default",
			"value", v,
			"default", defaultDate,
		)
	}
	return defaultDate
}
