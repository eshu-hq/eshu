// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"log/slog"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"

	"github.com/eshu-hq/eshu/go/internal/reducer/sbomattest"
	"github.com/eshu-hq/eshu/go/internal/reducer/secretsiam"
	taintstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/taint"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/awscloud"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/reducer/codedivergence"
	"github.com/eshu-hq/eshu/go/internal/reducer/eshusearch"
	incidentreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/incident/readmodel"
	kubeobjects "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/objects"
	kubernetestopology "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/topology"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetescorrelation"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	"github.com/eshu-hq/eshu/go/internal/reducer/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	cyphertopology "github.com/eshu-hq/eshu/go/internal/storage/cypher/kubernetes/topology"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
	pgpd "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
	producerreadiness "github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/producer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scope/completion"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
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
func awsCloudRuntimeDriftWriterFor(database db.ExecQueryer) awscloud.AWSCloudRuntimeDriftFindingWriter {
	beginner := reducerBeginner(database)
	if beginner == nil {
		return nil
	}
	return awscloud.PostgresAWSCloudRuntimeDriftWriter{
		DB: postgres.AWSCloudRuntimeDriftAdmissionBeginner{Beginner: beginner},
	}
}

// supplyChainImpactWriterFor builds the transaction-backed supply-chain impact
// writer (#6831: conflict-domain lock, finding upsert, and superseded-finding
// retraction commit atomically). When the database does not expose a
// transaction beginner the writer is nil, so the additive-domain gate keeps
// supply_chain_impact unregistered rather than wiring a writer that cannot
// retract. Mirrors awsCloudRuntimeDriftWriterFor.
func supplyChainImpactWriterFor(database db.ExecQueryer, instruments *telemetry.Instruments) supplychaincore.SupplyChainImpactWriter {
	beginner := reducerBeginner(database)
	if beginner == nil {
		return nil
	}
	return supplychaincore.PostgresSupplyChainImpactWriter{
		DB:          postgres.SupplyChainImpactBeginner{Beginner: beginner, Instruments: instruments},
		Instruments: instruments,
	}
}

// supplyChainImpactFanOutFor builds the one-hop holder fan-out store (#9695)
// over the same database as the writer. It is nil exactly when the writer is
// nil (no transaction beginner), in which case supply_chain_impact is not
// registered at all, so the seam never ships inert on a registered handler.
func supplyChainImpactFanOutFor(database db.ExecQueryer, instruments *telemetry.Instruments, factWriteStop *postgres.SupplyChainImpactFactWriteStopWatch, lsnReader db.LSNFencedReader) supplychaincore.SupplyChainImpactFanOut {
	beginner := reducerBeginner(database)
	if beginner == nil {
		return nil
	}
	return postgres.SupplyChainImpactFanOutStore{
		Beginner:   beginner,
		DB:         database,
		LeaseOwner: reducerWorkQueueLeaseOwner,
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
// internal/reducer/defaults_handlers.go). All three terraform members must be
// non-nil for the registry to register DomainConfigStateDrift. The multi-cloud
// runtime drift wiring is constructed here because it feeds only this group.
func buildReducerDriftHandlers(
	database db.ExecQueryer,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	getenv func(string) string,
) reducer.DriftHandlers {
	// Multi-cloud runtime drift wiring (issues #1997, #1998); see
	// multiCloudRuntimeDriftWiring for the uid-keyed join contract.
	multiCloudRuntimeDriftEvidenceLoader, multiCloudRuntimeDriftWriter, multiCloudRuntimeDriftLogger := multiCloudRuntimeDriftWiring(database, tracer, instruments, logger)
	// driftOverlay routes the backend-anchor and config reads through the
	// shared delta-overlay helper (#10006): a delta-active scope's base
	// rows merge back in, so drift matches a full generation. The
	// evidence loader keeps its orchestration and takes only the
	// overlaid config leg through the seam.
	driftOverlay := postgres.TerraformDriftOverlay{Store: postgres.NewFactStore(database).WithInstruments(instruments).WithLogger(logger), Caller: pgtfstate.TerraformBackendCallerReducer}
	// awsDriftEvidenceLoader joins current AWS resources to active state by
	// ARN. It also serves the ARN snapshot for the reopen fingerprint
	// record (#10878): the same join input the handler classified.
	awsDriftEvidenceLoader := postgres.PostgresAWSCloudRuntimeDriftEvidenceLoader{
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
	awsDriftIngestionStore := postgres.NewIngestionStore(database)
	// The per-run incremental plan (#10878): this work item's previously
	// recorded snapshot against the fresh load above plus the audit
	// clock. Any unreadable signal fails open to a counted full run.
	awsDriftIncrementalSource := &awscloud.AWSDriftIncrementalPlanner{
		Snapshots: awsDriftEvidenceLoader,
		Recorded:  awsDriftIngestionStore,
	}
	// The shared evidence cache (#10878 AC5): one cache for the whole
	// service, so concurrent workers on one input version share exactly
	// one evidence load, keyed by the run's fresh snapshot fingerprint.
	awsDriftEvidenceCache := awscloud.NewAWSDriftEvidenceCache(awsDriftEvidenceCacheMaxBytes(getenv, logger))
	var tfCatalogWriter *terraformcatalog.Writer
	if beginner := reducerBeginner(database); beginner != nil {
		tfCatalogWriter = terraformcatalog.NewWriter(beginner)
	}
	return reducer.DriftHandlers{
		TerraformBackendResolver: tfstatebackend.NewResolver(driftOverlay),
		TerraformCatalogWriter:   tfCatalogWriter,
		DriftEvidenceLoader: pgtfstate.PostgresDriftEvidenceLoader{
			DB:               database,
			Tracer:           tracer,
			Logger:           logger,
			PriorConfigDepth: parsePriorConfigDepth(getenv(driftPriorConfigDepthEnv), logger),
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
		DriftedCandidateLoader: postgres.PostgresCodeDriftedEvidenceLoader{
			DB: database, Tracer: tracer, Logger: logger,
		},
		DriftedFindingWriter: codedivergence.PostgresCodeDriftedWriter{DB: database},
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
		AWSCloudRuntimeDriftReadinessChecker:      postgres.PostgresAWSCloudRuntimeDriftReadinessChecker{DB: database},
		// FencingTokenIssuer must be wired whenever the writer is (#5875 P1):
		// AWSCloudRuntimeDriftHandler.Handle hard-errors without one rather
		// than silently falling back to the host clock.
		AWSCloudRuntimeDriftFencingTokenIssuer: postgres.PostgresAWSCloudRuntimeDriftFencingTokenIssuer{DB: database},
		AWSCloudRuntimeDriftLogger:             logger,
		MultiCloudRuntimeDriftEvidenceLoader:   multiCloudRuntimeDriftEvidenceLoader,
		MultiCloudRuntimeDriftWriter:           multiCloudRuntimeDriftWriter,
		MultiCloudRuntimeDriftLogger:           multiCloudRuntimeDriftLogger,
	}
}

// buildReducerSearchDocumentHandlers assembles the curated search-document
// projection adapters (design 430): load the scope's current indexed content and
// write derived EshuSearchDocument facts for the search lane. No graph write.
func buildReducerSearchDocumentHandlers(
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	tracer trace.Tracer,
	logger *slog.Logger,
) reducer.SearchDocumentHandlers {
	return reducer.SearchDocumentHandlers{
		EshuSearchDocumentSourceLoader: postgres.NewEshuSearchDocumentSourceLoader(database),
		EshuSearchDocumentWriter: eshusearch.PostgresEshuSearchDocumentWriter{
			DB:              database,
			Instruments:     instruments,
			Tracer:          tracer,
			ProjectionState: postgres.NewEshuSearchDocumentProjectionStateStore(database),
		},
		EshuSearchDocumentLogger: logger,
		// The freshness check lets a superseded generation stop writing
		// search documents between pages instead of running to Finalize
		// (#7458). The handler rejects every intent without it.
		EshuSearchDocumentGenerationCheck: postgres.NewGenerationFreshnessCheck(database),
	}
}

// buildReducerCloudInventoryHandlers assembles the cloud-inventory admission
// adapters. The admission wiring is constructed here because its six loaders
// feed only this group.
func buildReducerCloudInventoryHandlers(
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (reducer.CloudInventoryHandlers, tfstatecloud.StateARNLookup) {
	evidenceLoader, admissionWriter, generationCheck, tagEvidenceLoader, identityPolicyEvidenceLoader, resourceChangeEvidenceLoader := cloudInventoryAdmissionWiring(database, instruments, logger)
	return reducer.CloudInventoryHandlers{
		CloudInventoryEvidenceLoader:               evidenceLoader,
		CloudInventoryAdmissionWriter:              admissionWriter,
		CloudInventoryGenerationCheck:              generationCheck,
		CloudInventoryTagEvidenceLoader:            tagEvidenceLoader,
		CloudInventoryIdentityPolicyEvidenceLoader: identityPolicyEvidenceLoader,
		CloudInventoryResourceChangeEvidenceLoader: resourceChangeEvidenceLoader,
	}, evidenceLoader
}

func terraformStateCrossStackLookupFor(
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) tfstatecloud.CrossStackLookup {
	store := pgtfstate.NewCrossStackStore(database)
	driftOverlay := postgres.TerraformDriftOverlay{
		Store:  postgres.NewFactStore(database).WithInstruments(instruments).WithLogger(logger),
		Caller: pgtfstate.TerraformBackendCallerReducer,
	}
	store.BackendResolver = tfstatebackend.NewResolver(driftOverlay)
	store.DriftLoader.OverlaidConfig = driftOverlay.LoadDriftConfig
	store.DriftLoader.Instruments = instruments
	store.DriftLoader.Logger = logger
	store.Instruments = instruments
	store.Logger = logger
	return store
}

// buildReducerKubernetesHandlers assembles the kubernetes correlation writer,
// the canonical workload/correlation/topology graph writers, the
// kubernetes_live_objects_current projector (#12230), and the topology
// bridge dependencies (#12231). A nil graphReader leaves the bridges off.
func buildReducerKubernetesHandlers(
	database db.ExecQueryer,
	factStore *postgres.FactStore,
	graphWriters canonicalGraphWriters,
	graphReader cyphertopology.WorkloadInstanceGraphReader,
	instruments *telemetry.Instruments,
) reducer.KubernetesHandlers {
	bridges := kubernetestopology.BridgeDependencies{
		ReopenEpochProber:   factStore,
		ReopenEpochRecorder: postgres.NewIngestionStore(database),
		OwnershipWriter:     pgkubernetes.NewStore(database),
	}
	if graphReader != nil && graphWriters.kubernetesTopology != nil {
		bridges.CrossScope = kubernetestopology.CrossScopeSources{
			CloudLookup:            pgkubernetes.NewCrossScopeStore(database),
			RepositoryLister:       factStore,
			WorkloadInstanceLookup: cyphertopology.NewWorkloadInstanceReader(graphReader),
		}
		bridges.BridgeWriter = graphWriters.kubernetesTopology
	}
	return reducer.KubernetesHandlers{
		KubernetesTopologyBridges: bridges,
		KubernetesCorrelationWriter: kubernetescorrelation.PostgresKubernetesCorrelationWriter{
			DB: database,
		},
		KubernetesWorkloadNodeWriter:        graphWriters.kubernetesWorkloadNode,
		KubernetesNamespaceNodeWriter:       graphWriters.kubernetesNamespaceNode,
		KubernetesCorrelationEdgeWriter:     graphWriters.kubernetesCorrelationEdge,
		KubernetesTopologyWriter:            graphWriters.kubernetesTopology,
		KubernetesCorrelationReopenRecorder: postgres.NewIngestionStore(database),
		KubernetesLiveObjectsProjector:      kubeobjects.NewProjector(pgkubernetes.NewStore(database), instruments),
	}
}

// buildReducerCrossplaneHandlers assembles the Crossplane Claim -> XRD
// SATISFIED_BY edge writer (issue #5347) and the cross-scope redrive target
// ledger writer (issue #5476): the handler records a target scope as
// confirmed satisfied for an XRD (group, claim_kind) identity only after it
// actually commits an edge for that identity, never at cross-scope-sweep
// enqueue time (see CrossplaneRedriveTargetLedgerWriter's doc comment).
func buildReducerCrossplaneHandlers(
	database db.ExecQueryer,
	graphWriters canonicalGraphWriters,
	graphReader reducer.GraphQueryRunner,
) reducer.CrossplaneHandlers {
	return reducer.CrossplaneHandlers{
		CrossplaneSatisfiedByEdgeWriter:          graphWriters.crossplaneSatisfiedByEdge,
		CrossplaneRedriveTargetLedger:            crossplanestore.NewCrossplaneRedriveTargetLedgerStore(database),
		CrossplaneSatisfiedByEdgeExistenceReader: graphReader,
		CrossplaneCompositionTargets:             crossplanestore.NewCrossplaneCompositionTargetStore(database),
	}
}

// buildReducerSupplyChainSecurityHandlers assembles the SBOM attestation,
// supply-chain impact, security-alert reconciliation, and secrets-IAM trust/graph
// adapters, plus the endpoint-presence writers/lookups they share.
func buildReducerSupplyChainSecurityHandlers(
	database db.ExecQueryer,
	factStore postgres.FactStore,
	secretsIAMGraphWriter secretsiam.SecretsIAMGraphWriter,
	presence endpointPresenceWirings,
	instruments *telemetry.Instruments,
) reducer.SupplyChainSecurityHandlers {
	lsnReader := factStore.LSNFencedReader()
	authorizedLoader := postgres.NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(database, instruments, factStore.Logger())
	if lsnReader != nil {
		if concrete, ok := authorizedLoader.(postgres.AuthorizedSupplyChainImpactEvidenceLoader); ok {
			authorizedLoader = concrete.WithLSNFencedReader(lsnReader)
		}
	}
	fanOut := supplyChainImpactFanOutFor(database, instruments, factWriteStopWatchFor(database, instruments), lsnReader)
	catalogIndex := supplychainindex.NewStore(database).WithInstruments(instruments)
	if manifestReader, ok := fanOut.(supplychaincore.ManifestDependencyGenerationReader); ok {
		catalogIndex = catalogIndex.WithManifestReader(manifestReader)
	}
	return reducer.SupplyChainSecurityHandlers{
		SBOMAttestationAttachmentWriter: sbomattest.PostgresSBOMAttestationAttachmentWriter{
			DB: database,
		},
		SupplyChainImpactWriter:                          supplyChainImpactWriterFor(database, instruments),
		SupplyChainImpactAuthorizedEvidenceLoader:        authorizedLoader,
		RequireSupplyChainImpactAuthorizedEvidenceLoader: true,
		// #9695: after its writer commit a pass reopens the scopes that hold stale
		// copies of what it changed. Wired beside the writer; the registration test
		// fails when either side of this line is dropped.
		SupplyChainImpactFanOut: fanOut,
		// #11943 Stage 1: dark/shadow coalesced dirty-trigger producer for
		// vuln-intel:// fan-out passes. Bounded to <= |asset_scopes| rows via
		// asset_scope_id primary-key coalescing and strictly non-blocking.
		SupplyChainImpactAssetDirtyTriggers: postgres.NewSupplyChainImpactAssetDirtyTriggerStore(database).WithInstruments(instruments),
		// #11943 Stage 2B-1: normalized catalog/asset index store sharing the
		// primary database handle.
		SupplyChainImpactCatalogAssetIndex: catalogIndex,
		// #10411: after the commit and before the fan-out (so a failed
		// enqueue aborts while the owed marker stands), a pass admits one
		// advisory_group_projection intent per advisory group it touched.
		// The enqueuer rides the same reducer queue the service claims
		// from, under the service's lease owner.
		SupplyChainImpactGroupProjectionEnqueuer: postgres.NewAdvisoryGroupProjectionEnqueuer(
			postgres.NewReducerQueue(database, reducerWorkQueueLeaseOwner, reducerClaimLeaseDuration),
		),
		// #7142: the fencing-token issuer is required alongside the writer; the
		// additive-domain registry leaves supply_chain_impact unregistered when it
		// is nil. nextval() needs only a query connection, no transaction.
		SupplyChainImpactFencingTokenIssuer: postgres.PostgresSupplyChainImpactFencingTokenIssuer{DB: database},
		// #11105: an impact pass waits on its own scope generation's
		// sbom_attestation_attachment work without spending an attempt.
		SupplyChainImpactAttachmentReadiness: producerreadiness.ImpactStore{DB: database},
		SecurityAlertReconciliationWriter: securityalert.PostgresSecurityAlertReconciliationWriter{
			DB: database,
		},
		// #8827: the reconciliation waits on its own scope generation's
		// supply_chain_impact work without spending an attempt.
		SecurityAlertImpactProducerReadiness: producerreadiness.ImpactStore{DB: database},
		SecretsIAMTrustChainEvidenceLoader:   factStore,
		SecretsIAMTrustChainWriter: secretsiam.PostgresSecretsIAMTrustChainWriter{
			DB: database,
		},
		SecretsIAMGraphProjectionFollowUp: secretsIAMGraphProjectionFollowUpWriter(database, secretsIAMGraphWriter),
		SecretsIAMGraphWriter:             secretsIAMGraphWriter,
		EndpointPresenceWriter:            presence.secretsIAMWriter,
		EndpointPresenceLookup:            presence.secretsIAMLookup,
		APIEndpointRepoPathPresenceWriter: presence.handlesRouteWriter,
		APIEndpointRepoPathPresenceLookup: presence.handlesRouteLookup,
	}
}

// buildReducerIncidentRoutingHandlers assembles the incident-routing evidence
// adapters and the durable incident -> repository correlation wiring (#2161),
// which is constructed here because it feeds only this group.
func buildReducerIncidentRoutingHandlers(
	database db.ExecQueryer,
	factStore postgres.FactStore,
	graphWriters canonicalGraphWriters,
	instruments *telemetry.Instruments,
) reducer.IncidentRoutingHandlers {
	incidentRepoCorrelationLoader, incidentRepoCorrelationResolver, incidentRepoCorrelationWriter := incidentRepositoryCorrelationWiring(database, instruments)
	return reducer.IncidentRoutingHandlers{
		IncidentRoutingEvidenceLoader:        factStore,
		IncidentRoutingEvidenceWriter:        graphWriters.incidentRoutingEvidence,
		IncidentReadModelProjector:           incidentreadmodel.NewProjector(pgpd.NewStore(database), instruments),
		AppliedPagerDutyServiceRoutingLoader: incidentRepoCorrelationLoader,
		BackendRepositoryResolver:            incidentRepoCorrelationResolver,
		IncidentRepositoryCorrelationWriter:  incidentRepoCorrelationWriter,
	}
}

// buildReducerCodeEvidenceHandlers assembles the code taint / interprocedural /
// function-summary evidence adapters. The function-summary, source, and graph-ID
// stores plus the value-flow fixpoint projector are constructed here because they
// feed only this group.
func buildReducerCodeEvidenceHandlers(
	database db.ExecQueryer,
	factStore postgres.FactStore,
	graphWriters canonicalGraphWriters,
	graphReader readport.GraphQuery,
	logger *slog.Logger,
) reducer.CodeEvidenceHandlers {
	functionSummaryStore := postgres.NewFunctionSummaryStore(database)
	functionSourceStore := postgres.NewFunctionSourceStore(database)
	functionGraphIDStore := postgres.NewFunctionGraphIDStore(database)
	valueFlowFixpointComponentStore := postgres.NewValueFlowFixpointComponentStore(database)
	codeInterprocLedger := taintstore.NewCodeInterprocProjectedEdgeStore(database)
	codeTaintLedger := taintstore.NewCodeTaintEvidenceProjectedNodeStore(database)
	valueFlowFixpointProjector := newValueFlowFixpointProjector(
		functionSummaryStore,
		functionSourceStore,
		functionGraphIDStore,
		valueFlowFixpointComponentStore,
		graphReader,
		graphWriters.codeInterprocEvidence,
		logger,
	)
	valueFlowFixpointProjector.Ledger = codeInterprocLedger
	return reducer.CodeEvidenceHandlers{
		CodeTaintEvidenceLoader:              factStore,
		CodeTaintEvidenceWriter:              graphWriters.codeTaintEvidence,
		RuntimeDeclarationWriter:             graphWriters.runtimeDeclaration,
		AdvisoryGroupWinnersReader:           factStore,
		AdvisoryGroupWriter:                  graphWriters.advisoryGroup,
		CodeInterprocEvidenceLoader:          factStore,
		CodeInterprocEvidenceWriter:          graphWriters.codeInterprocEvidence,
		CodeFunctionSummaryLoader:            factStore,
		CodeFunctionSummaryWriter:            functionSummaryStore,
		CodeFunctionSourceLoader:             factStore,
		CodeFunctionSourceWriter:             functionSourceStore,
		CodeFunctionGraphIDLoader:            factStore,
		CodeFunctionGraphIDWriter:            functionGraphIDStore,
		ValueFlowFixpointProjector:           valueFlowFixpointProjector,
		ValueFlowInputsLiveness:              postgres.ValueFlowInputsLivenessStore{DB: database},
		CodeInterprocProjectedEdgeLedger:     codeInterprocLedger,
		CodeTaintEvidenceProjectedNodeLedger: codeTaintLedger,
	}
}

// buildReducerCrossScopeHandlers wires the reducer's cross-scope adapter group: the
// #5709 producer-readiness floor and the #6785 CAN_PERFORM target store, USES
// WorkloadInstance lookup, and shared readiness-wait ledger
// (cross_scope_readiness_wiring.go).
func buildReducerCrossScopeHandlers(
	database db.ExecQueryer,
	graphReader readport.GraphQuery,
	cypherExec contractwrite.Executor,
	logger *slog.Logger,
) reducer.CrossScopeHandlers {
	return reducer.CrossScopeHandlers{
		CrossScopeProducerReadiness:      completionstore.CrossScopeProducerReadinessStore{DB: database},
		IAMCanPerformCrossScopeTargets:   iamCanPerformCrossScopeTargetsFor(database),
		AWSRelationshipCrossScopeTargets: awsRelationshipCrossScopeTargetsFor(database),
		// #12977: the same sibling-scope store serves the observability
		// coverage handlers; alarm dimension keys join the same bounded
		// aws_resource target index as relationship endpoints.
		ObservabilityCoverageCrossScopeTargets: awsRelationshipCrossScopeTargetsFor(database),
		GlobalExposureTargets:                  globalExposureTargetsFor(database),
		CloudflareWAF:                          cloudflareWAFFor(database),
		WorkloadInstanceExistence:              workloadInstanceExistenceFor(graphReader),
		ProvenanceWorkloads:                    provenanceWorkloadsFor(graphReader),
		ProvenanceInstanceWriter:               provenanceInstanceWriterFor(cypherExec, graphReader),
		ReadinessWaits:                         readinessWaitsFor(database),
		CrossScopeReadinessLogger:              logger,
	}
}
