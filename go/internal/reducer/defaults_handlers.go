// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"log/slog"

	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/advisory/group"
	"github.com/eshu-hq/eshu/go/internal/reducer/awscloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/function/summary"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamcan"
	"github.com/eshu-hq/eshu/go/internal/reducer/runtime/declaration"
	"github.com/eshu-hq/eshu/go/internal/reducer/sbomattest"
	"github.com/eshu-hq/eshu/go/internal/reducer/secretsiam"
	"github.com/eshu-hq/eshu/go/internal/reducer/workloadinstance"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/taint"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/value/refresh"
	"github.com/eshu-hq/eshu/go/internal/reducer/codedivergence"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossplane"
	"github.com/eshu-hq/eshu/go/internal/reducer/eshusearch"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetescorrelation"
	"github.com/eshu-hq/eshu/go/internal/reducer/multicloudruntimedrift"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	terraformcataloghandler "github.com/eshu-hq/eshu/go/internal/reducer/terraform/catalog"
	"github.com/eshu-hq/eshu/go/internal/reducer/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

// This file holds cohesive adapter groups that DefaultHandlers embeds. The
// groups were split out of defaults.go to keep that file within the repository
// file-size limit. Embedding promotes every field, so existing field access
// (handlers.FieldName) and reducer registry wiring are unchanged; only
// struct-literal construction nests fields under their group. Each group type
// is exported because cmd/reducer constructs them from outside this package.

// DriftHandlers groups the provider config-vs-state and cloud-runtime drift
// adapters. They are optional: a nil member makes the corresponding drift domain
// short-circuit or stay unregistered rather than drop evidence or admit findings
// with no durable truth surface.
type DriftHandlers struct {
	// Terraform config-vs-state drift adapters (chunk #43; durable write added
	// issue #5442). TerraformBackendResolver, DriftEvidenceLoader, DriftWriter,
	// and DriftLogger must all be non-nil for the registry to register
	// DomainConfigStateDrift: a missing resolver/loader would leave the
	// handler with no observable input, and a missing writer would admit
	// findings with no durable truth surface — the same "no consumer-less
	// kind" bar the AWS/multi-cloud runtime drift adapters below hold.
	TerraformBackendResolver *tfstatebackend.Resolver
	DriftEvidenceLoader      tfconfigstate.DriftEvidenceLoader
	DriftWriter              tfconfigstate.TerraformConfigStateDriftFindingWriter
	DriftLogger              *slog.Logger
	// TerraformCatalogWriter persists provider and module catalog declarations (#12225).
	TerraformCatalogWriter terraformcataloghandler.Store

	// Code drifted-pair adapters (issue #6837). DriftedCandidateLoader and
	// DriftedFindingWriter must both be non-nil for the registry to register
	// DomainCodeDrifted: a missing loader would leave the handler with no
	// observable input, and a missing writer would admit pairs with no
	// durable truth surface. DriftedLogger is optional (nil drops logs).
	DriftedCandidateLoader codedivergence.CandidateLoader
	DriftedFindingWriter   codedivergence.FindingWriter
	DriftedLogger          *slog.Logger

	// AWS cloud-runtime drift adapters (issue #39). Both must be non-nil for
	// the registry to register DomainAWSCloudRuntimeDrift; missing either one
	// would either drop evidence before publication or admit findings with no
	// durable truth surface.
	AWSCloudRuntimeDriftEvidenceLoader awscloud.AWSCloudRuntimeDriftEvidenceLoader
	AWSCloudRuntimeDriftWriter         awscloud.AWSCloudRuntimeDriftFindingWriter
	AWSCloudRuntimeDriftLogger         *slog.Logger
	// AWSCloudRuntimeDriftReadinessChecker gates the readiness defer (#5848).
	// Optional: nil disables the gate and the handler always writes its
	// best-available classification, matching pre-#5848 behavior. Not part of
	// the required-adapter set above.
	AWSCloudRuntimeDriftReadinessChecker awscloud.AWSCloudRuntimeDriftReadinessChecker
	// AWSCloudRuntimeDriftFencingTokenIssuer supplies the database-issued
	// cross-worker fencing token (#5875 P1). Required alongside the writer
	// above -- unlike ReadinessChecker, this is NOT optional: a nil issuer
	// makes AWSCloudRuntimeDriftHandler.Handle hard-error rather than
	// silently falling back to the host clock, so the registry must not
	// register the domain with a writer wired but no issuer.
	AWSCloudRuntimeDriftFencingTokenIssuer awscloud.AWSCloudRuntimeDriftFencingTokenIssuer
	// AWSCloudRuntimeDriftSnapshotLoader reads the ARN snapshot of the
	// generation the run just classified, for the reopen fingerprint record
	// (#10878). Optional: nil disables recording, and the next maintenance
	// pass re-opens the item.
	AWSCloudRuntimeDriftSnapshotLoader awscloud.AWSDriftSnapshotLoader
	// AWSCloudRuntimeDriftReopenRecorder stores the ARN snapshot after the
	// durable write, fenced on the run's exact claim (#10878). Optional,
	// with the same reopen-on-next-pass consequence.
	AWSCloudRuntimeDriftReopenRecorder reducercontract.AWSDriftReopenFingerprintRecorder
	// AWSCloudRuntimeDriftIncrementalPlanSource builds the run's
	// incremental plan per Handle call from the previously recorded
	// snapshot, the fresh load, and the audit clock (#10878). Optional:
	// nil keeps the full-generation behavior. Production wires
	// AWSDriftIncrementalPlanner here; the registration below copies it
	// onto the handler alongside the snapshot loader.
	AWSCloudRuntimeDriftIncrementalPlanSource awscloud.AWSDriftIncrementalPlanSource
	// AWSCloudRuntimeDriftEvidenceCache shares one evidence load per input
	// version across concurrent workers. Optional: nil loads directly.
	// Production wires one shared cache; the registration below copies it
	// onto the handler.
	AWSCloudRuntimeDriftEvidenceCache *awscloud.AWSDriftEvidenceCache

	// Multi-cloud runtime drift adapters (issues #1997, #1998). Both must be
	// non-nil for the registry to register DomainMultiCloudRuntimeDrift; missing
	// either one would either drop provider-neutral drift evidence before
	// publication or admit findings with no durable truth surface. The path
	// mirrors the AWS drift adapters but joins on canonical cloud_resource_uid so
	// AWS, GCP, and Azure share one drift domain.
	MultiCloudRuntimeDriftEvidenceLoader multicloudruntimedrift.MultiCloudRuntimeDriftEvidenceLoader
	MultiCloudRuntimeDriftWriter         multicloudruntimedrift.MultiCloudRuntimeDriftFindingWriter
	MultiCloudRuntimeDriftLogger         *slog.Logger
}

// CloudInventoryHandlers groups the provider cloud-inventory admission adapters
// that admit canonical cloud resources and attach optional evidence sharing a
// cloud_resource_uid.
type CloudInventoryHandlers struct {
	// Cloud inventory admission adapters (issues #1997, #1998). Both must be
	// non-nil for the registry to register DomainCloudInventoryAdmission; missing
	// either one would either drop provider cloud-inventory facts before
	// admission or admit canonical identities with no durable truth surface.
	// CloudInventoryGenerationCheck is optional and supersedes stale generations
	// before any load or write.
	CloudInventoryEvidenceLoader  cloudinventory.CloudInventoryEvidenceLoader
	CloudInventoryAdmissionWriter cloudinventory.CloudInventoryAdmissionWriter
	CloudInventoryGenerationCheck GenerationFreshnessCheck
	// CloudInventoryTagEvidenceLoader is optional; when set, tag-evidence
	// fingerprints (e.g. azure_tag_observation) attach to the canonical resource
	// sharing their cloud_resource_uid. A nil loader leaves the AWS/GCP resource
	// admission path unchanged.
	CloudInventoryTagEvidenceLoader cloudinventory.CloudTagEvidenceLoader
	// CloudInventoryIdentityPolicyEvidenceLoader is optional; when set,
	// identity-policy evidence (e.g. azure_identity_observation) attaches to the
	// canonical resource sharing its cloud_resource_uid. A nil loader leaves the
	// resource admission path unchanged.
	CloudInventoryIdentityPolicyEvidenceLoader cloudinventory.CloudIdentityPolicyEvidenceLoader
	// CloudInventoryResourceChangeEvidenceLoader is optional; when set,
	// provider resource-change facts attach sanitized freshness evidence onto
	// admitted canonical resources. Change evidence never admits resources or
	// finalizes tombstones on its own.
	CloudInventoryResourceChangeEvidenceLoader cloudinventory.CloudResourceChangeEvidenceLoader
}

// SearchDocumentHandlers groups the curated search-document projection adapters
// (design 430). It loads indexed content and writes derived EshuSearchDocument
// facts; it performs no graph write.
type SearchDocumentHandlers struct {
	// Curated search-document projection (design 430). Both must be non-nil for
	// the registry to register DomainEshuSearchDocument; it loads the scope's
	// indexed content and writes derived EshuSearchDocument facts.
	EshuSearchDocumentSourceLoader eshusearch.SearchDocumentSourceLoader
	EshuSearchDocumentWriter       eshusearch.SearchDocumentWriter
	EshuSearchDocumentLogger       *slog.Logger
	// EshuSearchDocumentGenerationCheck is the freshness check the search
	// document handler runs before every page and before Finalize so a
	// superseded generation stops writing (issue #7458). It is required: an
	// unset check makes the handler reject every intent.
	EshuSearchDocumentGenerationCheck GenerationFreshnessCheck
}

// KubernetesHandlers groups the live-Kubernetes correlation writer plus the
// pod-template node and live-workload edge materializers (issue #388).
type KubernetesHandlers struct {
	// KubernetesCorrelationWriter persists live Kubernetes correlation decisions
	// (exact, derived, ambiguous, unresolved, stale, rejected) plus a drift kind
	// for kubernetes_live.* facts joined to deployment-source image evidence.
	KubernetesCorrelationWriter kubernetescorrelation.KubernetesCorrelationWriter

	// KubernetesWorkloadNodeWriter materializes kubernetes_live.pod_template facts
	// into canonical KubernetesWorkload graph nodes (issue #388). It must be
	// non-nil alongside FactLoader for the registry to register
	// DomainKubernetesWorkloadMaterialization; missing either one would drop every
	// pod-template fact before it reaches the graph. The handler also publishes the
	// canonical-nodes-committed phase through GraphProjectionPhasePublisher so the
	// later live-workload edge slice can gate on it exactly like the AWS
	// relationship edge gates on the CloudResource node phase (#805).
	KubernetesWorkloadNodeWriter KubernetesWorkloadNodeWriter

	// KubernetesNamespaceNodeWriter materializes kubernetes_live.namespace
	// facts into canonical KubernetesNamespace graph nodes, binding an
	// Environment node only for a namespace whose label declared a
	// recognized environment (issue #5434). It must be non-nil alongside
	// FactLoader for the registry to register
	// DomainKubernetesNamespaceMaterialization; missing either one would drop
	// every namespace fact before it reaches the graph.
	KubernetesNamespaceNodeWriter KubernetesNamespaceNodeWriter

	// KubernetesCorrelationEdgeWriter projects exact live-workload correlation
	// decisions into canonical RUNS_IMAGE edges between a KubernetesWorkload node
	// and the digest-addressed OCI source node it runs (issue #388 PR3). It must be
	// non-nil alongside FactLoader for the registry to register
	// DomainKubernetesCorrelationMaterialization; missing either one would drop
	// every correlation materialization intent before it reaches the graph. The
	// handler also gates on ReadinessLookup so edges never resolve against
	// uncommitted KubernetesWorkload nodes.
	KubernetesCorrelationEdgeWriter kubernetescorrelation.KubernetesCorrelationEdgeWriter
}

// CrossplaneHandlers groups the Crossplane Claim -> XRD SATISFIED_BY edge
// writer (issue #5347).
type CrossplaneHandlers struct {
	// CrossplaneSatisfiedByEdgeWriter projects resolved Crossplane
	// classification decisions into canonical SATISFIED_BY edges between a
	// K8sResource node (the Claim) and the CrossplaneXRD node it resolved
	// against. It must be non-nil alongside FactLoader for the registry to
	// register DomainCrossplaneSatisfiedByMaterialization; missing either one
	// would drop every classification intent before it reaches the graph.
	CrossplaneSatisfiedByEdgeWriter crossplane.CrossplaneSatisfiedByEdgeWriter
	// CrossplaneRedriveTargetLedger records a target Claim scope as durably
	// satisfied for one XRD (group, claim_kind) identity, once the handler
	// has actually committed a SATISFIED_BY edge for a claim matching that
	// identity -- never at enqueue time (issue #5476 P1 follow-up: writing
	// it when the cross-scope redrive sweep merely ENQUEUES the intent let a
	// later dead-lettered intent permanently and silently suppress every
	// future redrive for that identity, since auto-retry-on-dead-letter is
	// disabled by default). Optional: nil is safe (no-op), matching
	// PriorGenerationCheck.
	CrossplaneRedriveTargetLedger crossplane.CrossplaneRedriveTargetLedgerWriter
	// CrossplaneSatisfiedByEdgeExistenceReader confirms which resolved rows
	// actually have a committed SATISFIED_BY edge after a write, gating
	// CrossplaneRedriveTargetLedger to only the confirmed subset (issue
	// #5476 P1-b). Optional: nil skips the ledger write entirely rather than
	// risk fencing an unconfirmed target (see
	// crossplane.CrossplaneSatisfiedByMaterializationHandler.EdgeExistenceReader's
	// doc comment).
	CrossplaneSatisfiedByEdgeExistenceReader crossplane.GraphQueryRunner
}

// SupplyChainSecurityHandlers groups the supply-chain, secrets/IAM, and
// endpoint-presence adapters. The presence members back the cross-scope
// projection gates and stay nil unless their feature is enabled.
type SupplyChainSecurityHandlers struct {
	// SBOMAttestationAttachmentWriter persists SBOM and attestation document
	// attachment decisions for digest-keyed image evidence.
	SBOMAttestationAttachmentWriter sbomattest.SBOMAttestationAttachmentWriter

	// supplychaincore.SupplyChainImpactWriter persists vulnerability impact findings with
	// explicit package, SBOM, image, and repository evidence paths.
	SupplyChainImpactWriter supplychaincore.SupplyChainImpactWriter
	// SupplyChainImpactAuthorizedEvidenceLoader checks protected static and
	// target-local source authority before any evidence limit or ranking.
	SupplyChainImpactAuthorizedEvidenceLoader supplychaincore.AuthorizedSupplyChainImpactEvidenceLoader
	// RequireSupplyChainImpactAuthorizedEvidenceLoader fails closed in the
	// production catalog if the protected evidence loader is absent.
	RequireSupplyChainImpactAuthorizedEvidenceLoader bool

	// supplychaincore.SupplyChainImpactFencingTokenIssuer supplies the database-issued fencing
	// token each impact pass is stamped with (#7142). Required alongside the
	// writer: a nil issuer makes supplychaincore.SupplyChainImpactHandler.Handle hard-error and
	// the writer reject a zero token, so the registry must not register
	// supply_chain_impact with a writer wired but no issuer (no legacy-0
	// fallback: a defaulted token would make the stale-pass fence inert).
	SupplyChainImpactFencingTokenIssuer supplychaincore.SupplyChainImpactFencingTokenIssuer

	// SupplyChainImpactFanOut reopens stale CVE holder scopes (#9695).
	SupplyChainImpactFanOut supplychaincore.SupplyChainImpactFanOut
	// SupplyChainImpactAssetDirtyTriggers records coalesced asset dirty triggers (#11943).
	SupplyChainImpactAssetDirtyTriggers supplychaincore.SupplyChainImpactAssetDirtyTriggerEnqueuer
	// SupplyChainImpactCatalogAssetIndex backs Stage 2B-1 catalog/asset indexes (#11943).
	SupplyChainImpactCatalogAssetIndex           supplychaincore.SupplyChainImpactCatalogAssetIndexPort
	SupplyChainImpactAssetIndexBackfillEnabled   bool
	SupplyChainImpactAssetOwnedEvaluationEnabled bool
	SupplyChainImpactVulnIntelCutoverEnabled     bool
	// SupplyChainImpactGroupProjectionEnqueuer admits advisory_group_projection intents (#10411).
	SupplyChainImpactGroupProjectionEnqueuer supplychaincore.SupplyChainAdvisoryGroupProjectionEnqueuer
	// SupplyChainImpactAttachmentReadiness waits on own-generation sbom_attestation_attachment (#11105).
	SupplyChainImpactAttachmentReadiness supplychaincore.SBOMAttachmentReadiness

	// SecurityAlertReconciliationWriter persists provider alert comparison
	// state without promoting provider alerts into impact truth.
	SecurityAlertReconciliationWriter securityalert.SecurityAlertReconciliationWriter

	// SecurityAlertImpactProducerReadiness reports whether the
	// supply_chain_impact work of a reconciliation's own scope generation is
	// still in flight (#8827), so the reconciliation waits without spending an
	// attempt. Nil disables the fence and keeps only the counting wait.
	SecurityAlertImpactProducerReadiness securityalert.ImpactProducerReadiness

	// SecretsIAMTrustChainEvidenceLoader loads the bounded AWS IAM,
	// Kubernetes, and Vault source-fact packet used by the secrets/IAM reducer
	// read-model domain.
	SecretsIAMTrustChainEvidenceLoader secretsiam.SecretsIAMTrustChainEvidenceLoader

	// SecretsIAMTrustChainWriter persists identity-trust-chain,
	// privilege-posture, secret-access-path, and posture-gap reducer facts.
	SecretsIAMTrustChainWriter secretsiam.SecretsIAMTrustChainWriter

	// SecretsIAMGraphProjectionFollowUp enqueues the graph-projection
	// follow-up intent after trust-chain read models commit. Nil skips the
	// enqueue, which is the flag-off posture: without a registered
	// projection domain the row would sit unclaimed. Wire it exactly when
	// SecretsIAMGraphWriter is wired.
	SecretsIAMGraphProjectionFollowUp secretsiam.GraphProjectionFollowUpWriter

	// SecretsIAMGraphWriter projects exact reducer-owned secrets/IAM
	// read-model rows (identity_trust_chain, secret_access_path) into the four
	// SecretsIAM* node families and the five resolvable SECRETS_IAM_* edge
	// families (ADR #1314 §4). It must be non-nil alongside FactLoader for the
	// registry to register DomainSecretsIAMGraphProjection; missing either one
	// keeps the domain unregistered so no projection intent is silently dropped.
	// It defaults to nil: live graph writes stay OFF until the target-bound
	// activation record binds approval to one deployment and captures flag-on
	// proof before cmd/reducer's opt-in flag is set.
	SecretsIAMGraphWriter secretsiam.SecretsIAMGraphWriter

	// EndpointPresenceWriter records uid-exact presence for committed
	// CloudResource and KubernetesWorkload nodes so the cross-scope secrets/IAM
	// projection gate can prove an endpoint committed (issue #1380). It is nil
	// unless the secrets/IAM graph projection feature is enabled, so the default
	// hot materializer paths carry no extra write.
	EndpointPresenceWriter gpphase.EndpointPresenceWriter

	// EndpointPresenceLookup answers uid-exact cross-scope endpoint readiness for
	// the secrets/IAM projection gate (issue #1380). Nil disables gating; it is
	// wired only when the projection feature is enabled.
	EndpointPresenceLookup gpphase.EndpointPresenceLookup

	// APIEndpointRepoPathPresenceWriter records property-keyed (repo_id, path)
	// :Endpoint presence after workload materialization commits, so the
	// handles_route projection gate can prove a specific endpoint exists (#2809).
	// It is independent of EndpointPresenceWriter: it is wired only when the
	// handles_route endpoint-presence gate is enabled and feeds ONLY the workload
	// materialization handler — the cloud/Kubernetes materializers must never
	// receive it, so they emit no uid presence unless secrets/IAM is enabled. Nil
	// (the default when the gate is off) makes presence publication a no-op.
	APIEndpointRepoPathPresenceWriter gpphase.EndpointPresenceWriter

	// APIEndpointRepoPathPresenceLookup answers property-keyed (repo_id, path)
	// :Endpoint presence for the handles_route readiness gate (#2809). It is
	// independent of EndpointPresenceLookup so the handles_route gate is toggled
	// solely by its own kill switch, never by the secrets/IAM flag. Nil disables
	// the gate, leaving handles_route byte-identical to its pre-#2809 behavior.
	APIEndpointRepoPathPresenceLookup gpphase.EndpointPresenceLookup
}

// IncidentRoutingHandlers groups the PagerDuty incident-routing materialization
// adapters and the durable incident-to-repository correlation adapters (#2161).
type IncidentRoutingHandlers struct {
	// IncidentRoutingEvidenceLoader loads PagerDuty incident-routing packets from
	// incident.record facts, Terraform-source PagerDutyDeclaration content rows,
	// Terraform-state routing facts, and optional live PagerDuty routing facts.
	// It must be non-nil alongside IncidentRoutingEvidenceWriter to register
	// DomainIncidentRoutingMaterialization; missing either one would drop every
	// incident-routing graph materialization intent before it reaches graph truth.
	IncidentRoutingEvidenceLoader incident.IncidentRoutingEvidenceLoader

	// IncidentRoutingEvidenceWriter projects exact PagerDuty routing evidence into
	// canonical IncidentRoutingEvidence graph nodes and evidence relationships.
	IncidentRoutingEvidenceWriter incident.IncidentRoutingEvidenceWriter

	// AppliedPagerDutyServiceRoutingLoader loads applied PagerDuty service
	// routing facts (provider service id + Terraform backend locator) for the
	// incident-repository correlation domain. It must be non-nil alongside
	// IncidentRepositoryCorrelationWriter to register
	// DomainIncidentRepositoryCorrelation; the BackendRepositoryResolver is also
	// required so the durable backend-locator-to-repository join can run.
	AppliedPagerDutyServiceRoutingLoader incident.AppliedPagerDutyServiceRoutingLoader

	// BackendRepositoryResolver resolves a Terraform backend locator to its
	// single owning config repository for the incident-repository correlation
	// domain. A nil resolver leaves every correlation unresolved (no durable
	// edge), so it must be wired for the domain to emit edges.
	BackendRepositoryResolver incident.BackendRepositoryResolver

	// IncidentRepositoryCorrelationWriter persists durable
	// incident-routing-to-repository correlation decisions. It must be non-nil
	// alongside AppliedPagerDutyServiceRoutingLoader to register
	// DomainIncidentRepositoryCorrelation.
	IncidentRepositoryCorrelationWriter incident.IncidentRepositoryCorrelationWriter
}

// CodeEvidenceHandlers groups the value-flow taint, cross-function interproc,
// and function-summary materialization adapters.
type CodeEvidenceHandlers struct {
	// CodeTaintEvidenceLoader loads resolved value-flow taint findings from
	// code_taint_evidence facts. It must be non-nil alongside
	// CodeTaintEvidenceWriter to register DomainCodeTaintEvidence; missing either
	// drops every taint-evidence intent before it reaches graph truth.
	CodeTaintEvidenceLoader taint.EvidenceLoader

	// CodeTaintEvidenceWriter projects taint findings into CodeTaintEvidence graph
	// nodes attached to their Function.
	CodeTaintEvidenceWriter taint.EvidenceWriter

	// RuntimeDeclarationWriter projects runtime_declaration.version facts into
	// RuntimeDeclaration nodes linked from their Repository by DECLARES_RUNTIME
	// (#8816). The domain is always registered, so cmd/reducer must wire it;
	// a nil writer fails every runtime_declaration_projection intent loudly.
	RuntimeDeclarationWriter declaration.Writer

	// AdvisoryGroupWinnersReader reads the supply-chain impact canonical
	// winners an advisory_group_projection intent reconciles, plus the
	// watermark those winners were rebuilt at (#10411). The domain is
	// always registered, so cmd/reducer must wire it; a nil reader fails
	// every advisory_group_projection intent loudly.
	AdvisoryGroupWinnersReader advisorygroup.WinnersReader

	// AdvisoryGroupWriter reconciles AdvisoryGroup nodes and their
	// AFFECTED_BY edges from qualifying canonical winners (#10411). Wired
	// beside AdvisoryGroupWinnersReader, with the same always-registered
	// requirement.
	AdvisoryGroupWriter advisorygroup.Writer

	// CodeInterprocEvidenceLoader loads the raw code_interproc_evidence fact
	// envelopes; the handler decodes + quarantines them (Contract System v1
	// Wave 4f S2). Non-nil alongside the writer to register
	// DomainCodeInterprocEvidence.
	CodeInterprocEvidenceLoader taint.InterprocEvidenceFactLoader

	// CodeInterprocEvidenceWriter projects cross-function findings into
	// TAINT_FLOWS_TO edges between Function nodes.
	CodeInterprocEvidenceWriter taint.InterprocEvidenceWriter

	// CodeFunctionSummaryLoader loads value-flow Effects from
	// code_function_summary facts. Non-nil alongside the writer to register
	// DomainCodeFunctionSummary.
	CodeFunctionSummaryLoader summary.Loader

	// CodeFunctionSummaryWriter persists the resolved function-summary snapshot to
	// the durable store for cross-repo composition.
	CodeFunctionSummaryWriter summary.Writer

	// CodeFunctionSourceLoader loads param-level taint sources from
	// code_function_source facts. Optional; when present alongside the source
	// writer, the function-summary handler also persists sources.
	CodeFunctionSourceLoader summary.SourceLoader

	// CodeFunctionSourceWriter persists param-level taint sources to the durable
	// store for the cross-repo fixpoint.
	CodeFunctionSourceWriter summary.SourceWriter

	// CodeFunctionGraphIDLoader loads the FunctionID->graph-uid map from
	// code_function_summary facts. Optional; when present alongside the graph-id
	// writer, the function-summary handler also persists the uid map.
	CodeFunctionGraphIDLoader summary.GraphIDLoader

	// CodeFunctionGraphIDWriter persists the FunctionID->graph-uid map to the
	// durable store for the cross-repo fixpoint's TAINT_FLOWS_TO projection.
	CodeFunctionGraphIDWriter summary.GraphIDWriter

	// ValueFlowFixpointProjector projects durable value-flow fixpoint findings.
	// Fed only to the #6785 refresh singleton (code_function_summary stopped
	// solving it inline in issue #6923).
	ValueFlowFixpointProjector summary.ValueFlowFixpointProjector

	// ValueFlowInputsLiveness answers the #6923 value-flow refresh singleton's
	// pre-load fence: whether every active-generation writer of the
	// cloud-sink chain has drained. Optional; a nil value makes the refresh
	// handler behave exactly as it did before the fence existed (no refusal,
	// solves on every claim).
	ValueFlowInputsLiveness refresh.InputsLiveness

	// CodeInterprocProjectedEdgeLedger records and enumerates source Function uids
	// of projected TAINT_FLOWS_TO edges for anchored-delete retraction.
	CodeInterprocProjectedEdgeLedger taint.InterprocProjectedEdgeLedger

	// CodeTaintEvidenceProjectedNodeLedger records and enumerates node uids of
	// projected CodeTaintEvidence nodes for anchored-delete retraction.
	CodeTaintEvidenceProjectedNodeLedger taint.ProjectedNodeLedger
}

// CrossScopeHandlers groups the adapters for reducer domains whose inputs span
// scopes: the #5709 producer-readiness floor and the #6785 commit-first
// readiness wait of the CAN_PERFORM and USES edge handlers. Every member is
// optional; nil keeps the pre-wiring behavior documented on each field.
type CrossScopeHandlers struct {
	// crossscope.ProducerReadiness gates the #5709 cross-scope readiness floor.
	// Optional: nil means "no floor", not "not ready". A deployment that has
	// not wired it keeps the pre-#5709 behaviour of committing whatever the
	// cross-scope load resolved, rather than stranding every consumer.
	CrossScopeProducerReadiness crossscope.ProducerReadiness

	// IAMCanPerformCrossScopeTargets resolves exact CAN_PERFORM targets from
	// sibling AWS scopes of the account (#6785). Nil keeps resolution same-scope.
	IAMCanPerformCrossScopeTargets iamcan.CrossScopeTargetLoader
	// AWSRelationshipCrossScopeTargets resolves sibling same-(account_id, region) CloudResource targets (#12221).
	AWSRelationshipCrossScopeTargets cloudjoin.SiblingTargetLoader
	// GlobalExposureTargets resolves committed aws-global CloudFront/WAFv2 targets for Phase 2 indirect exposure (#12305).
	GlobalExposureTargets cloudjoin.GlobalExposureTargetLoader
	// CloudflareWAF resolves active cloudflare_waf_ruleset facts for CloudFront edge WAF evaluation (#12305).
	CloudflareWAF cloudjoin.CloudflareWAFLoader
	// WorkloadInstanceExistence lets the USES handler wait for WorkloadInstance endpoints (#6785).
	WorkloadInstanceExistence workloadinstance.ExistenceLookup
	// ProvenanceWorkloads resolves corroborated ECS services and Lambda functions (#12221).
	ProvenanceWorkloads workloadinstance.ProvenanceWorkloadLookup
	// ProvenanceInstanceWriter persists and retracts provenance WorkloadInstance nodes (#12221).
	ProvenanceInstanceWriter workloadinstance.ProvenanceInstanceWriter
	// ReadinessWaits is the (scope, domain) ledger both #6785 handlers anchor on.
	ReadinessWaits crossscope.ReadinessWaitLedger
	// CrossScopeReadinessLogger logs cross-scope readiness deferrals; nil disables.
	CrossScopeReadinessLogger *slog.Logger
}
