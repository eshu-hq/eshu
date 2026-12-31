// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"log/slog"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"

	"github.com/eshu-hq/eshu/go/internal/reducer/aws/cloud"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/divergence"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	incidentreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/incident/readmodel"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/correlation"
	kubeobjects "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/objects"
	kubernetestopology "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/topology"
	"github.com/eshu-hq/eshu/go/internal/reducer/registry"
	"github.com/eshu-hq/eshu/go/internal/reducer/search/documents"
	"github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	"github.com/eshu-hq/eshu/go/internal/reducer/security/secret/access"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/sbom"
	tfconfigstate "github.com/eshu-hq/eshu/go/internal/reducer/terraform/drift"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	cyphertopology "github.com/eshu-hq/eshu/go/internal/storage/cypher/kubernetes/topology"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/drifted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/functions"
	taintstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/taint"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/valueflow"
	crossplanestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
	pgpd "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
	producerreadiness "github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/producer"
	completionstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/scope/completion"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/search"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/secret/trustchain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/serviceevidence"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// awsCloudRuntimeDriftWriterFor builds the transaction-backed AWS
// cloud-runtime drift writer (#5848: insert-admission check, versioned
// upsert, and generation-authoritative retire commit atomically). When the
// database does not expose a transaction beginner the writer is nil, so
// appendSecretsAndDriftAdditiveDomains's nil-adapter gate keeps the domain
// unregistered rather than wiring a writer that would panic on first use.
// Mirrors serviceMaterializationWriterFor.
func awsCloudRuntimeDriftWriterFor(database db.ExecQueryer) cloud.AWSCloudRuntimeDriftFindingWriter {
	beginner := ReducerBeginner(database)
	if beginner == nil {
		return nil
	}
	return cloud.PostgresAWSCloudRuntimeDriftWriter{
		DB: drift.AWSCloudRuntimeDriftAdmissionBeginner{Beginner: beginner},
	}
}

// supplyChainImpactWriterFor builds the transaction-backed supply-chain impact
// writer (#6831: conflict-domain lock, finding upsert, and superseded-finding
// retraction commit atomically). When the database does not expose a
// transaction beginner the writer is nil, so the additive-domain gate keeps
// supply_chain_impact unregistered rather than wiring a writer that cannot
// retract. Mirrors awsCloudRuntimeDriftWriterFor.
func supplyChainImpactWriterFor(database db.ExecQueryer, instruments *telemetry.Instruments) supplychaincore.SupplyChainImpactWriter {
	beginner := ReducerBeginner(database)
	if beginner == nil {
		return nil
	}
	return supplychaincore.PostgresSupplyChainImpactWriter{
		DB:          supplywinners.SupplyChainImpactBeginner{Beginner: beginner, Instruments: instruments},
		Instruments: instruments,
	}
}

// supplyChainImpactFanOutFor builds the one-hop holder fan-out store (#9695)
// over the same database as the writer. It is nil exactly when the writer is
// nil (no transaction beginner), in which case supply_chain_impact is not
// registered at all, so the seam never ships inert on a registered handler.
func supplyChainImpactFanOutFor(database db.ExecQueryer, instruments *telemetry.Instruments, factWriteStop *supplyevidence.SupplyChainImpactFactWriteStopWatch, lsnReader db.LSNFencedReader) supplychaincore.SupplyChainImpactFanOut {
	beginner := ReducerBeginner(database)
	if beginner == nil {
		return nil
	}
	return supplyfanout.SupplyChainImpactFanOutStore{
		Beginner:   beginner,
		DB:         database,
		LeaseOwner: WorkQueueLeaseOwner,
		// The supports reads of the fan-out count on
		// eshu_dp_supply_chain_impact_supports_reads_total (#11197).
		Instruments: instruments,
		// The supports-only writer defers while the finding-fact reject trigger is not enabled
		// (#10880 PR-C2 k); the watch is read on demand via `Armed` (30s TTL, no background poller).
		FactWriteStop: factWriteStop,
		// LSNReader routes bounded holder reads to an LSN-fenced standby when
		// ESHU_POSTGRES_READ_ROUTING=lsn-fenced (#11938).
		LSNReader: lsnReader,
	}
}

// buildReducerDriftHandlers assembles the provider config-vs-state and
// cloud-runtime drift adapters (reducer.DriftHandlers; see
// internal/reducer/registry/defaults_handlers.go). All three terraform members must be
// non-nil for the registry to register DomainConfigStateDrift. The multi-cloud
// runtime drift wiring is constructed here because it feeds only this group.
func BuildDriftHandlers(
	database db.ExecQueryer,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	getenv func(string) string,
) registry.DriftHandlers {
	// Multi-cloud runtime drift wiring (issues #1997, #1998); see
	// multiCloudRuntimeDriftWiring for the uid-keyed join contract.
	multiCloudRuntimeDriftEvidenceLoader, multiCloudRuntimeDriftWriter, multiCloudRuntimeDriftLogger := multiCloudRuntimeDriftWiring(database, tracer, instruments, logger)
	// driftOverlay routes the backend-anchor and config reads through the
	// shared delta-overlay helper (#10006): a delta-active scope's base
	// rows merge back in, so drift matches a full generation. The
	// evidence loader keeps its orchestration and takes only the
	// overlaid config leg through the seam.
	driftOverlay := clouddrift.TerraformDriftOverlay{DB: database, Instruments: instruments, Logger: logger, Caller: pgtfstate.TerraformBackendCallerReducer}
	// awsDriftEvidenceLoader joins current AWS resources to active state by
	// ARN. It also serves the ARN snapshot for the reopen fingerprint
	// record (#10878): the same join input the handler classified.
	awsDriftEvidenceLoader := drift.PostgresAWSCloudRuntimeDriftEvidenceLoader{
		DB:             database,
		ConfigResolver: tfstatebackend.NewResolver(driftOverlay),
		// The anchor resolves through the overlay, so its config must
		// come from the overlay too — otherwise a delta-active scope's
		// base definitions read as unmanaged (#10006 P1-1).
		OverlaidConfig: driftOverlay.LoadDriftConfig,
		Tracer:         tracer,
		Logger:         logger,
		Instruments:    instruments,
	}
	// The reopen fingerprint record (#10878): the snapshot loader is the
	// same evidence loader above, so the recorded snapshot is the input
	// the handler classified; the recorder is claim-fenced on the run.
	awsDriftIngestionStore := pgingestion.NewIngestionStore(database)
	// The per-run incremental plan (#10878): this work item's previously
	// recorded snapshot against the fresh load above plus the audit
	// clock. Any unreadable signal fails open to a counted full run.
	awsDriftIncrementalSource := &cloud.AWSDriftIncrementalPlanner{
		Snapshots: awsDriftEvidenceLoader,
		Recorded:  awsDriftIngestionStore,
	}
	// The shared evidence cache (#10878 AC5): one cache for the whole
	// service, so concurrent workers on one input version share exactly
	// one evidence load, keyed by the run's fresh snapshot fingerprint.
	awsDriftEvidenceCache := cloud.NewAWSDriftEvidenceCache(AWSDriftEvidenceCacheMaxBytes(getenv, logger))
	var tfCatalogWriter *terraformcatalog.Writer
	if beginner := ReducerBeginner(database); beginner != nil {
		tfCatalogWriter = terraformcatalog.NewWriter(beginner)
	}
	return registry.DriftHandlers{
		TerraformBackendResolver: tfstatebackend.NewResolver(driftOverlay),
		TerraformCatalogWriter:   tfCatalogWriter,
		DriftEvidenceLoader: pgtfstate.PostgresDriftEvidenceLoader{
			DB:               database,
			Tracer:           tracer,
			Logger:           logger,
			PriorConfigDepth: ParsePriorConfigDepth(getenv(driftPriorConfigDepthEnv), logger),
			// Instruments drives eshu_dp_drift_unresolved_module_calls_total
			// for the module-aware drift join (issue #169). Nil-safe in the
			// loader itself; passing it here keeps the counter wired in
			// production runs.
			Instruments: instruments,
			// OverlaidConfig feeds the delta-aware current-config leg.
			OverlaidConfig: driftOverlay.LoadDriftConfig,
		},
		// DriftWriter makes Terraform config-vs-state drift durable and
		// queryable (issue #5442): every admitted per-address finding and
		// every ambiguous-owner rejection now lands in fact_records instead
		// of only incrementing counters.
		DriftWriter: tfconfigstate.PostgresTerraformConfigStateDriftWriter{DB: database},
		DriftLogger: logger,
		// Code drifted-pair adapters (issue #6837): the band-nominated
		// candidate loader plus the durable finding writer. Both non-nil
		// registers DomainCodeDrifted; the logger is optional.
		DriftedCandidateLoader: drifted.PostgresCodeDriftedEvidenceLoader{
			DB: database, Tracer: tracer, Logger: logger,
		},
		DriftedFindingWriter: divergence.PostgresCodeDriftedWriter{DB: database},
		DriftedLogger:        logger,
		// AWS runtime drift joins current AWS resource facts to active
		// Terraform-state resources by ARN, then resolves the state backend to
		// the owning config snapshot before classifying unmanaged resources.
		AWSCloudRuntimeDriftEvidenceLoader: awsDriftEvidenceLoader,
		// The reopen fingerprint record (#10878): the snapshot loader is the
		// same evidence loader above, so the recorded snapshot is the input
		// the handler classified; the recorder is claim-fenced on the run.
		AWSCloudRuntimeDriftSnapshotLoader:        awsDriftEvidenceLoader,
		AWSCloudRuntimeDriftReopenRecorder:        awsDriftIngestionStore,
		AWSCloudRuntimeDriftIncrementalPlanSource: awsDriftIncrementalSource,
		AWSCloudRuntimeDriftEvidenceCache:         awsDriftEvidenceCache,
		AWSCloudRuntimeDriftWriter:                awsCloudRuntimeDriftWriterFor(database),
		AWSCloudRuntimeDriftReadinessChecker:      drift.PostgresAWSCloudRuntimeDriftReadinessChecker{DB: database},
		// FencingTokenIssuer must be wired whenever the writer is (#5875 P1):
		// AWSCloudRuntimeDriftHandler.Handle hard-errors without one rather
		// than silently falling back to the host clock.
		AWSCloudRuntimeDriftFencingTokenIssuer: drift.PostgresAWSCloudRuntimeDriftFencingTokenIssuer{DB: database},
		AWSCloudRuntimeDriftLogger:             logger,
		MultiCloudRuntimeDriftEvidenceLoader:   multiCloudRuntimeDriftEvidenceLoader,
		MultiCloudRuntimeDriftWriter:           multiCloudRuntimeDriftWriter,
		MultiCloudRuntimeDriftLogger:           multiCloudRuntimeDriftLogger,
	}
}

// buildReducerSearchDocumentHandlers assembles the curated search-document
// projection adapters (design 430): load the scope's current indexed content and
// write derived EshuSearchDocument facts for the search lane. No graph write.
func BuildSearchDocumentHandlers(
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	tracer trace.Tracer,
	logger *slog.Logger,
) registry.SearchDocumentHandlers {
	return registry.SearchDocumentHandlers{
		EshuSearchDocumentSourceLoader: search.NewEshuSearchDocumentSourceLoader(database),
		EshuSearchDocumentWriter: documents.PostgresEshuSearchDocumentWriter{
			DB:              database,
			Instruments:     instruments,
			Tracer:          tracer,
			ProjectionState: search.NewEshuSearchDocumentProjectionStateStore(database),
		},
		EshuSearchDocumentLogger: logger,
		// The freshness check lets a superseded generation stop writing
		// search documents between pages instead of running to Finalize
		// (#7458). The handler rejects every intent without it.
		EshuSearchDocumentGenerationCheck: pgingestion.NewGenerationFreshnessCheck(database),
	}
}

// BuildCloudInventoryHandlers assembles the cloud-inventory admission
// adapters. The admission wiring is constructed here because its six loaders
// feed only this group.
func BuildCloudInventoryHandlers(
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (registry.CloudInventoryHandlers, tfstatecloud.StateARNLookup) {
	evidenceLoader, admissionWriter, generationCheck, tagEvidenceLoader, identityPolicyEvidenceLoader, resourceChangeEvidenceLoader := CloudInventoryAdmissionWiring(database, instruments, logger)
	return registry.CloudInventoryHandlers{
		CloudInventoryEvidenceLoader:               evidenceLoader,
		CloudInventoryAdmissionWriter:              admissionWriter,
		CloudInventoryGenerationCheck:              generationCheck,
		CloudInventoryTagEvidenceLoader:            tagEvidenceLoader,
		CloudInventoryIdentityPolicyEvidenceLoader: identityPolicyEvidenceLoader,
		CloudInventoryResourceChangeEvidenceLoader: resourceChangeEvidenceLoader,
	}, evidenceLoader
}

// BuildKubernetesHandlers assembles the kubernetes correlation writer,
// the canonical workload/correlation/topology graph writers, the
// kubernetes_live_objects_current projector (#12230), and the topology
// bridge dependencies (#12231). A nil graphReader leaves the bridges off.
func BuildKubernetesHandlers(
	database db.ExecQueryer,
	factStore *factstore.FactStore,
	graphWriters graph.CanonicalWriters,
	graphReader cyphertopology.WorkloadInstanceGraphReader,
	instruments *telemetry.Instruments,
) registry.KubernetesHandlers {
	bridges := kubernetestopology.BridgeDependencies{
		ReopenEpochProber:   factStore,
		ReopenEpochRecorder: pgingestion.NewIngestionStore(database),
		OwnershipWriter:     pgkubernetes.NewStore(database),
	}
	if graphReader != nil && graphWriters.KubernetesTopology != nil {
		bridges.CrossScope = kubernetestopology.CrossScopeSources{
			CloudLookup:            pgkubernetes.NewCrossScopeStore(database),
			RepositoryLister:       factStore,
			WorkloadInstanceLookup: cyphertopology.NewWorkloadInstanceReader(graphReader),
		}
		bridges.BridgeWriter = graphWriters.KubernetesTopology
	}
	return registry.KubernetesHandlers{
		KubernetesTopologyBridges: bridges,
		KubernetesCorrelationWriter: correlation.PostgresKubernetesCorrelationWriter{
			DB: database,
		},
		KubernetesWorkloadNodeWriter:        graphWriters.KubernetesWorkloadNode,
		KubernetesNamespaceNodeWriter:       graphWriters.KubernetesNamespaceNode,
		KubernetesCorrelationEdgeWriter:     graphWriters.KubernetesCorrelationEdge,
		KubernetesTopologyWriter:            graphWriters.KubernetesTopology,
		KubernetesCorrelationReopenRecorder: pgingestion.NewIngestionStore(database),
		KubernetesLiveObjectsProjector:      kubeobjects.NewProjector(pgkubernetes.NewStore(database), instruments),
	}
}

// BuildCrossplaneHandlers assembles the Crossplane Claim -> XRD
// SATISFIED_BY edge writer (issue #5347) and the cross-scope redrive target
// ledger writer (issue #5476): the handler records a target scope as
// confirmed satisfied for an XRD (group, claim_kind) identity only after it
// actually commits an edge for that identity, never at cross-scope-sweep
// enqueue time (see CrossplaneRedriveTargetLedgerWriter's doc comment).
func BuildCrossplaneHandlers(
	database db.ExecQueryer,
	graphWriters graph.CanonicalWriters,
	graphReader reducercontract.GraphQueryRunner,
) registry.CrossplaneHandlers {
	return registry.CrossplaneHandlers{
		CrossplaneSatisfiedByEdgeWriter:          graphWriters.CrossplaneSatisfiedByEdge,
		CrossplaneRedriveTargetLedger:            crossplanestore.NewCrossplaneRedriveTargetLedgerStore(database),
		CrossplaneSatisfiedByEdgeExistenceReader: graphReader,
		CrossplaneCompositionTargets:             crossplanestore.NewCrossplaneCompositionTargetStore(database),
	}
}

// BuildSupplyChainSecurityHandlers assembles the SBOM attestation,
// supply-chain impact, security-alert reconciliation, and secrets-IAM trust/graph
// adapters, plus the endpoint-presence writers/lookups they share.
func BuildSupplyChainSecurityHandlers(
	database db.ExecQueryer,
	factStore factstore.FactStore,
	secretsIAMGraphWriter access.SecretsIAMGraphWriter,
	presence graph.EndpointPresenceWirings,
	instruments *telemetry.Instruments,
) registry.SupplyChainSecurityHandlers {
	lsnReader := factStore.LSNFencedReader()
	authorizedLoader := supplyimpact.NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(
		database,
		factstore.AuthorizedImpactFactStoreSeams(),
		instruments,
		factStore.Logger(),
	)
	if lsnReader != nil && authorizedLoader != nil {
		wired := authorizedLoader.WithLSNFencedReader(lsnReader)
		authorizedLoader = &wired
	}
	// The constructor returns a concrete pointer, so a nil loader must not
	// flow into the interface field as a typed nil: the core handler treats
	// a non-nil loader as present and would call into a nil receiver.
	var authorizedEvidenceLoader supplychaincore.AuthorizedSupplyChainImpactEvidenceLoader
	if authorizedLoader != nil {
		authorizedEvidenceLoader = authorizedLoader
	}
	fanOut := supplyChainImpactFanOutFor(database, instruments, factWriteStopWatchFor(database, instruments), lsnReader)
	catalogIndex := supplychainindex.NewStore(database).WithInstruments(instruments)
	if manifestReader, ok := fanOut.(supplychaincore.ManifestDependencyGenerationReader); ok {
		catalogIndex = catalogIndex.WithManifestReader(manifestReader)
	}
	return registry.SupplyChainSecurityHandlers{
		SBOMAttestationAttachmentWriter: sbom.PostgresSBOMAttestationAttachmentWriter{
			DB: database,
		},
		SupplyChainImpactWriter:                          supplyChainImpactWriterFor(database, instruments),
		SupplyChainImpactAuthorizedEvidenceLoader:        authorizedEvidenceLoader,
		RequireSupplyChainImpactAuthorizedEvidenceLoader: true,
		// #9695: after its writer commit a pass reopens the scopes that hold stale
		// copies of what it changed. Wired beside the writer; the registration test
		// fails when either side of this line is dropped.
		SupplyChainImpactFanOut: fanOut,
		// #11943 Stage 1: dark/shadow coalesced dirty-trigger producer for
		// vuln-intel:// fan-out passes. Bounded to <= |asset_scopes| rows via
		// asset_scope_id primary-key coalescing and strictly non-blocking.
		SupplyChainImpactAssetDirtyTriggers: supplyfanout.NewSupplyChainImpactAssetDirtyTriggerStore(database).WithInstruments(instruments),
		// #11943 Stage 2B-1: normalized catalog/asset index store sharing the
		// primary database handle.
		SupplyChainImpactCatalogAssetIndex: catalogIndex,
		// #10411: after the commit and before the fan-out (so a failed
		// enqueue aborts while the owed marker stands), a pass admits one
		// advisory_group_projection intent per advisory group it touched.
		// The enqueuer rides the same reducer queue the service claims
		// from, under the service's lease owner.
		SupplyChainImpactGroupProjectionEnqueuer: supplyevidence.NewAdvisoryGroupProjectionEnqueuer(
			reducerqueue.NewReducerQueue(database, WorkQueueLeaseOwner, ClaimLeaseDuration),
		),
		// #7142: the fencing-token issuer is required alongside the writer; the
		// additive-domain registry leaves supply_chain_impact unregistered when it
		// is nil. nextval() needs only a query connection, no transaction.
		SupplyChainImpactFencingTokenIssuer: supplywinners.PostgresSupplyChainImpactFencingTokenIssuer{DB: database},
		// #11105: an impact pass waits on its own scope generation's
		// sbom_attestation_attachment work without spending an attempt.
		SupplyChainImpactAttachmentReadiness: producerreadiness.ImpactStore{DB: database},
		SecurityAlertReconciliationWriter: alert.PostgresSecurityAlertReconciliationWriter{
			DB:        database,
			ReadModel: securityAlertReconciliationReadModelFor(database),
		},
		// #8827: the reconciliation waits on its own scope generation's
		// supply_chain_impact work without spending an attempt.
		SecurityAlertImpactProducerReadiness: producerreadiness.ImpactStore{DB: database},
		SecretsIAMTrustChainEvidenceLoader:   trustchain.NewEvidenceLoader(database, factStore),
		SecretsIAMTrustChainWriter: access.PostgresSecretsIAMTrustChainWriter{
			DB: database,
		},
		SecretsIAMGraphProjectionFollowUp: secretsIAMGraphProjectionFollowUpWriter(database, secretsIAMGraphWriter),
		SecretsIAMGraphWriter:             secretsIAMGraphWriter,
		EndpointPresenceWriter:            presence.SecretsIAMWriter,
		EndpointPresenceLookup:            presence.SecretsIAMLookup,
		APIEndpointRepoPathPresenceWriter: presence.HandlesRouteWriter,
		APIEndpointRepoPathPresenceLookup: presence.HandlesRouteLookup,
	}
}

// BuildIncidentRoutingHandlers assembles the incident-routing evidence
// adapters and the durable incident -> repository correlation wiring (#2161),
// which is constructed here because it feeds only this group.
func BuildIncidentRoutingHandlers(
	database db.ExecQueryer,
	factStore factstore.FactStore,
	graphWriters graph.CanonicalWriters,
	instruments *telemetry.Instruments,
) registry.IncidentRoutingHandlers {
	incidentRepoCorrelationLoader, incidentRepoCorrelationResolver, incidentRepoCorrelationWriter := incidentRepositoryCorrelationWiring(database, instruments)
	return registry.IncidentRoutingHandlers{
		IncidentRoutingEvidenceLoader:        serviceevidence.NewIncidentRoutingEvidenceLoader(database, factStore),
		IncidentRoutingEvidenceWriter:        graphWriters.IncidentRoutingEvidence,
		IncidentReadModelProjector:           incidentreadmodel.NewProjector(pgpd.NewStore(database), instruments),
		AppliedPagerDutyServiceRoutingLoader: incidentRepoCorrelationLoader,
		BackendRepositoryResolver:            incidentRepoCorrelationResolver,
		IncidentRepositoryCorrelationWriter:  incidentRepoCorrelationWriter,
	}
}

// BuildCodeEvidenceHandlers assembles the code taint / interprocedural /
// function-summary evidence adapters. The function-summary, source, and graph-ID
// stores plus the value-flow fixpoint projector are constructed here because they
// feed only this group.
func BuildCodeEvidenceHandlers(
	database db.ExecQueryer,
	factStore factstore.FactStore,
	graphWriters graph.CanonicalWriters,
	graphReader readport.GraphQuery,
	logger *slog.Logger,
) registry.CodeEvidenceHandlers {
	functionSummaryStore := functions.NewFunctionSummaryStore(database)
	functionSourceStore := functions.NewFunctionSourceStore(database)
	functionGraphIDStore := functions.NewFunctionGraphIDStore(database)
	functionSummaryFactLoader := functions.NewSummaryFactLoader(factStore)
	valueFlowFixpointComponentStore := valueflow.NewValueFlowFixpointComponentStore(database)
	codeInterprocLedger := taintstore.NewCodeInterprocProjectedEdgeStore(database)
	codeTaintLedger := taintstore.NewCodeTaintEvidenceProjectedNodeStore(database)
	valueFlowFixpointProjector := newValueFlowFixpointProjector(
		functionSummaryStore,
		functionSourceStore,
		functionGraphIDStore,
		valueFlowFixpointComponentStore,
		graphReader,
		graphWriters.CodeInterprocEvidence,
		logger,
	)
	valueFlowFixpointProjector.Ledger = codeInterprocLedger
	return registry.CodeEvidenceHandlers{
		CodeTaintEvidenceLoader:              valueflow.NewTaintEvidenceLoader(factStore),
		CodeTaintEvidenceWriter:              graphWriters.CodeTaintEvidence,
		RuntimeDeclarationWriter:             graphWriters.RuntimeDeclaration,
		AdvisoryGroupWinnersReader:           supplyimpact.NewWinnersReader(database),
		AdvisoryGroupWriter:                  graphWriters.AdvisoryGroup,
		CodeInterprocEvidenceLoader:          valueflow.NewInterprocEvidenceLoader(factStore),
		CodeInterprocEvidenceWriter:          graphWriters.CodeInterprocEvidence,
		CodeFunctionSummaryLoader:            functionSummaryFactLoader,
		CodeFunctionSummaryWriter:            functionSummaryStore,
		CodeFunctionSourceLoader:             functions.NewSourceFactLoader(factStore),
		CodeFunctionSourceWriter:             functionSourceStore,
		CodeFunctionGraphIDLoader:            functionSummaryFactLoader,
		CodeFunctionGraphIDWriter:            functionGraphIDStore,
		ValueFlowFixpointProjector:           valueFlowFixpointProjector,
		ValueFlowInputsLiveness:              reducerqueue.ValueFlowInputsLivenessStore{DB: database},
		CodeInterprocProjectedEdgeLedger:     codeInterprocLedger,
		CodeTaintEvidenceProjectedNodeLedger: codeTaintLedger,
	}
}

// BuildCrossScopeHandlers wires the reducer's cross-scope adapter group: the
// #5709 producer-readiness floor and the #6785 CAN_PERFORM target store, USES
// WorkloadInstance lookup, and shared readiness-wait ledger
// (cross_scope_readiness_wiring.go).
func BuildCrossScopeHandlers(
	database db.ExecQueryer,
	graphReader readport.GraphQuery,
	cypherExec contractwrite.Executor,
	logger *slog.Logger,
) registry.CrossScopeHandlers {
	return registry.CrossScopeHandlers{
		CrossScopeProducerReadiness:      completionstore.CrossScopeProducerReadinessStore{DB: database},
		IAMCanPerformCrossScopeTargets:   iamCanPerformCrossScopeTargetsFor(database),
		AWSRelationshipCrossScopeTargets: AWSRelationshipCrossScopeTargetsFor(database),
		// #12977: the same sibling-scope store serves the observability
		// coverage handlers; alarm dimension keys join the same bounded
		// aws_resource target index as relationship endpoints.
		ObservabilityCoverageCrossScopeTargets: AWSRelationshipCrossScopeTargetsFor(database),
		GlobalExposureTargets:                  GlobalExposureTargetsFor(database),
		CloudflareWAF:                          CloudflareWAFFor(database),
		WorkloadInstanceExistence:              WorkloadInstanceExistenceFor(graphReader),
		ProvenanceWorkloads:                    ProvenanceWorkloadsFor(graphReader),
		ProvenanceInstanceWriter:               ProvenanceInstanceWriterFor(cypherExec, graphReader),
		ReadinessWaits:                         readinessWaitsFor(database),
		CrossScopeReadinessLogger:              logger,
	}
}
