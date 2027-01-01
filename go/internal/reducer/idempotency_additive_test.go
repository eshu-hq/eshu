// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"sort"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/search/documents"
)

// B-6 (#3799) additive-domain coverage for the idempotency replay suite.
//
// The base catalog (DefaultDomainDefinitions) is only part of what the
// production reducer registers. appendAdditiveDomainDefinitions registers a much
// larger set of adapter-gated domains when their explicit handler dependencies
// are wired by the reducer binary. The coverage guard MUST hold those additive
// domains to the same bar — a replay case or a documented exemption — or an
// adapter-gated production domain could ship with neither while the guard stays
// green (codex P2: "Guard additive reducer domains").
//
// registrableReducerDomains() enumerates the full production-registrable
// superset from knownDomains, which is the authoritative source: Registry.Register
// rejects (via reducercontract.Domain.Validate -> knownDomains membership) any domain not present
// there, so a future additive domain cannot register without appearing in this
// guard. This file holds the additive enumeration and exemptions so
// idempotency_cases_test.go stays under the repo's 500-line cap.

// idempotencyReservedNonRegistrableDomains lists knownDomains entries that are
// declared for parsing/validation but are NOT registered as reducer emit domains
// by implementedDefaultDomainDefinitions. They have no handler and therefore no
// emit path to replay, so they are excluded from the registrable superset rather
// than exempted. Each entry is verified below to be absent from the production
// registration path.
//
//   - data_lineage / ownership / governance: legacy reserved domain identifiers
//     declared in intent.go; no handler is wired in the default catalog or the
//     additive helper, so they never register and have nothing to replay.
var idempotencyReservedNonRegistrableDomains = map[reducercontract.Domain]struct{}{
	DomainDataLineage: {},
	DomainOwnership:   {},
	DomainGovernance:  {},
}

// registrableReducerDomains returns every reducer domain the production registry
// can register: knownDomains minus the shared/edge projection sinks (driven by
// projection runners, not registered emit handlers) and minus the reserved,
// unwired identifiers. The result is the exact set the coverage guard must hold
// to a replay case or an exemption.
//
// Because knownDomains is the gate Registry.Register enforces, any new additive
// domain MUST be added there to register at all, which automatically pulls it
// into this set and forces a case or exemption — the guard cannot silently miss
// it.
func registrableReducerDomains() []reducercontract.Domain {
	projection := make(map[reducercontract.Domain]struct{}, len(reducercontract.ProjectionDomains()))
	for _, domain := range reducercontract.ProjectionDomains() {
		projection[domain] = struct{}{}
	}

	out := make([]reducercontract.Domain, 0, len(knownDomains))
	for domain := range knownDomains {
		if _, ok := projection[domain]; ok {
			continue
		}
		if _, ok := idempotencyReservedNonRegistrableDomains[domain]; ok {
			continue
		}
		out = append(out, domain)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// idempotencyExemptDomain reports whether a domain is exempted by either the base
// or the additive exemption set, plus the recorded reason.
func idempotencyExemptDomain(domain reducercontract.Domain) (string, bool) {
	if reason, ok := idempotencyExemptDomains[domain]; ok {
		return reason, true
	}
	reason, ok := idempotencyAdditiveExemptDomains[domain]
	return reason, ok
}

// idempotencyAdditiveExemptDomains records the additive, adapter-gated reducer
// domains that the B-6 registry-driven unit-replay suite deliberately does not
// unit-replay here, each with a one-line reason citing the dedicated suite that
// already proves its reprojection idempotency. Keep this set honest: prefer
// adding a real replay case to idempotencyReplayCases() when a domain becomes
// drivable with a recording fake and a static fact fixture.
//
// Every entry shares the same structural reason: the domain is registered only
// when the reducer binary wires its explicit evidence loader / graph writer
// adapters (appendAdditiveDomainDefinitions), and its emit path fans in across
// sources and reads back committed graph state (readiness lookups, prior-
// generation checks, cross-source evidence joins) before it emits. That makes a
// single constructible unit fixture unrepresentative, so each domain's idempotency
// is proven by its own dedicated suite instead.
var idempotencyAdditiveExemptDomains = map[reducercontract.Domain]string{
	// Terraform/cloud drift + cloud-inventory admission: evidence-loader gated,
	// proven by their own suites.
	DomainConfigStateDrift:        "additive, gated on TerraformBackendResolver+DriftEvidenceLoader+DriftLogger; drift-replay idempotency proven by config_state_drift handler suites (terraform_config_state_drift_*_test.go)",
	DomainCodeDrifted:             "additive, gated on DriftedCandidateLoader+DriftedFindingWriter; retry idempotency proven by codedivergence writer/handler suites (writer_test.go idempotent fact ids, handler_test.go suppressed counting)",
	DomainAWSCloudRuntimeDrift:    "additive, gated on AWSCloudRuntimeDrift evidence loader+writer; idempotency proven by aws_cloud_runtime_drift_test.go",
	DomainMultiCloudRuntimeDrift:  "additive, gated on MultiCloudRuntimeDrift evidence loader+writer; idempotency proven by multi_cloud_runtime_drift_*_test.go",
	DomainCloudInventoryAdmission: "additive, gated on CloudInventory evidence loader+admission writer with generation check; idempotency proven by cloudinventory/cloud_inventory_admission_*_test.go",

	// Search/curation + package/code import correlation: fact-loader + dedicated
	// writer gated, proven by their own suites.
	documents.DomainEshuSearchDocument: "additive, gated on EshuSearchDocument source loader+writer; reprojection idempotency proven by eshu_search_document_*_test.go",
	DomainPackageSourceCorrelation:     "additive, gated on FactLoader+PackageWriter with admission-decision fan-in; idempotency proven by packages/correlation/*_test.go",
	DomainCodeImportRepoEdge:           "additive, gated on FactLoader+package-ownership loader+crossrepo.RepoDependencyIntentWriter; idempotency proven by code_import_repo_edge_*_test.go",

	// Image identity + CI/CD + supply chain: cross-source digest/artifact fan-in,
	// proven by their own suites.
	DomainContainerImageIdentity:      "additive, gated on FactLoader+containerimage.ContainerImageIdentityWriter; cross-source digest correlation with image-reference-keyed facts, idempotency proven by container_image_identity_*_test.go",
	DomainCICDRunCorrelation:          "additive, gated on FactLoader+cicdrun.CICDRunCorrelationWriter; idempotency proven by cicd run-correlation suites (container_image_identity_cicd_test.go and defaults_cicd_test.go)",
	DomainSBOMAttestationAttachment:   "additive, gated on FactLoader+SBOMAttestationAttachmentWriter; digest-subject fan-in, idempotency proven by sbom_attestation_attachment_*_test.go",
	DomainSupplyChainImpact:           "additive, gated on FactLoader+supplychaincore.SupplyChainImpactWriter; multi-signal fan-in, idempotency proven by supply_chain_impact_*_test.go",
	DomainSecurityAlertReconciliation: "additive, gated on FactLoader+SecurityAlertReconciliationWriter; idempotency proven by security_alert_reconciliation_*_test.go",

	// Service catalog + observability/kubernetes correlation: multi-loader
	// cross-source fan-in, proven by their own suites.
	DomainServiceCatalogCorrelation:        "additive, gated on FactLoader+ServiceCatalogCorrelationWriter plus deployment/runtime/docs/incident/vuln loaders; idempotency proven by service_catalog_correlation_*_test.go",
	DomainObservabilityCoverageCorrelation: "additive, gated on FactLoader+obscoverage.ObservabilityCoverageCorrelationWriter; cross-source coverage fan-in, idempotency proven by observability_coverage_correlation_*_test.go",
	DomainKubernetesCorrelation:            "additive, gated on FactLoader+KubernetesCorrelationWriter; live-vs-source fan-in, idempotency proven by kubernetes_correlation_*_test.go",

	// Secrets/IAM trust + graph projection: evidence/graph read-back gated, proven
	// by their own suites.
	DomainSecretsIAMTrustChain:      "additive, gated on SecretsIAMTrustChain evidence loader+writer; cross-source trust fan-in, idempotency proven by secrets_iam_trust_chain_*_test.go",
	DomainSecretsIAMGraphProjection: "additive, gated on FactLoader+SecretsIAMGraphWriter with presence lookup+prior-generation check; graph read-back, idempotency proven by secrets_iam_graph_projection_*_test.go",

	// Cloud resource node materializers: FactLoader+node writer gated, graph phase
	// publication, proven by their own suites.
	DomainAWSResourceMaterialization:              "additive, gated on FactLoader+CloudResourceNodeWriter with phase publication; idempotency proven by aws_resource_materialization_*_test.go",
	DomainGCPResourceMaterialization:              "additive, gated on FactLoader+GCP node writer; idempotency proven by gcp_resource_materialization_*_test.go",
	DomainAzureResourceMaterialization:            "additive, gated on FactLoader+Azure node writer; idempotency proven by azure_resource_materialization_test.go",
	DomainEC2InstanceNodeMaterialization:          "additive, gated on FactLoader+EC2InstanceNodeWriter with phase publication; idempotency proven by ec2instance/ec2_instance_node_materialization_*_test.go",
	DomainKubernetesWorkloadMaterialization:       "additive, gated on FactLoader+KubernetesWorkloadNodeWriter with phase publication+presence writer; idempotency proven by kubernetes_workload_materialization_*_test.go",
	DomainKubernetesNamespaceMaterialization:      "additive, gated on FactLoader+KubernetesNamespaceNodeWriter; MERGE on the collector-emitted object_id uid, and the writer routes a row to the no-environment or with-environment Cypher variant purely by that row's own environment value, so replay converges without a phase/readiness dependency; idempotency proven by kubernetes_namespace_materialization_test.go; the optional #12230 kubernetes_live_objects_current projection upserts under a (cluster_id, object_id) fencing guard inside one cluster-locked transaction and prunes only complete snapshots, so a replay converges (kubernetes/objects and storage/postgres/kubernetes live tests)",
	DomainRDSPostureMaterialization:               "declarative correlation-pack/v1 bundle (aws/rds_posture.yaml) gated on RulePackFactReader+GenericNodePropertyWriter with readiness lookup; idempotency proven by rulepack/aws_wave0b_parity_test.go and eshu-conformance correlation-dsl",
	DomainEC2InstanceIdentityMaterialization:      "declarative correlation-pack/v1 bundle (aws/ec2_instance_identity.yaml) gated on RulePackFactReader+GenericNodePropertyWriter with readiness lookup on the EC2 instance node phase; augment-only property write, never creates a node; idempotency proven by rulepack/aws_wave0b_parity_test.go and eshu-conformance correlation-dsl",
	DomainEC2BlockDeviceKMSPostureMaterialization: "declarative correlation-pack/v1 bundle (aws/ec2_block_device_kms_posture.yaml) gated on RulePackFactReader+GenericNodePropertyWriter with dual readiness lookup; idempotency proven by rulepack/aws_pilots_parity_test.go and eshu-conformance correlation-dsl",
	DomainS3InternetExposureMaterialization:       "declarative correlation-pack/v1 bundle (aws/s3_internet_exposure.yaml) gated on RulePackFactReader+GenericNodePropertyWriter with readiness lookup; idempotency proven by rulepack/aws_wave0b_parity_test.go and eshu-conformance correlation-dsl",
	DomainEC2InternetExposureMaterialization:      "additive, gated on FactLoader+EC2InternetExposureNodeWriter with readiness lookup; graph read-back, idempotency proven by internetexposure/ec2_internet_exposure_materialization_*_test.go",

	// Cloud relationship/edge materializers: readiness-gated edge writes against
	// committed nodes, proven by their own suites.
	DomainAWSRelationshipMaterialization:                    "additive, gated on FactLoader+CloudResourceEdgeWriter with readiness lookup; edges resolve against committed nodes, idempotency proven by aws_relationship_materialization_*_test.go",
	DomainDNSRecordMaterialization:                          "additive, gated on FactLoader+cloud/dns.DNSRecordStore (+optional cloud/dns.DNSRecordGraphWriter) with readiness lookup on co-occurring provider resource phases; idempotent generation-scoped Postgres replacement + :DNSRecord / IN_ZONE / exact ROUTES_TO MATCH-MATCH-MERGE, proven by cloud/dns/materialization_test.go",
	DomainTerraformCatalogProjection:                        "additive, gated on FactLoader+terraform/catalog.Store with optional tfstatebackend.Resolver; ReplaceScopeGeneration atomically deletes and re-inserts (scope_id, generation_id) rows with ON CONFLICT upsert so retries and retractions are idempotent, proven by terraform/catalog/handler_test.go",
	DomainCloudflareResourceMaterialization:                 "additive, gated on FactLoader+CloudResourceNodeWriter+postgres/cloudflare.OriginCandidateLookup+cypher/cloudflare.CloudflareGraphWriter; idempotent :CloudResource MERGE on uid, node properties MERGE, and FRONTED_BY/ROUTES_TO MATCH-MATCH-MERGE with conservative ambiguity refusal, proven by reducer/cloudflare/materialization_test.go",
	DomainCloudSecurityFindingMaterialization:               "additive, gated on FactLoader+security/finding.GraphWriter with optional indexed ResourceLookup; idempotent :CloudSecurityFinding MERGE on uid coalescing cross-source contributions, verified :AFFECTS edges without placeholder fabrication, and per-(scope_id, source_service) retraction, proven by reducer/security/finding/materialization_test.go",
	DomainTerraformStateCloudMaterialization:                "additive, gated on FactLoader+cloud/tfstate.StateARNLookup+cloud/tfstate.AppliedAsEdgeWriter with readiness lookup; Phase 1 (:TerraformStateResource)-[:APPLIED_AS]->(:CloudResource) and optional Phase 2 APPLIED_FROM_MODULE/READS_REMOTE_STATE/READS_CLOUD_RESOURCE/TAG_CORRELATED_WITH MATCH-MATCH-MERGE are idempotent by (source_uid, target_uid) with strict unambiguous exclusion, idempotency proven by cloud/tfstate/{materialization,cross_stack}_test.go",
	DomainAWSCloudImageMaterialization:                      "additive sibling of DomainAWSRelationshipMaterialization, gated on FactLoader+awscloud.CloudResourceContainerImageEdgeWriter with readiness lookup; the CloudResource -> ContainerImage MATCH-MATCH-MERGE is idempotent by (source_uid, target_uid), idempotency proven by aws_cloud_image_materialization_test.go (TestAWSCloudImageMaterializationIdempotentOnReprojection)",
	DomainCloudResourceOwnershipCorrelation:                 "additive, gated on FactLoader+cloud/ownership.EdgeWriter with readiness lookup; unconditional sequential-autocommit retract per (scope_id, evidence_source) followed by MATCH-MATCH-MERGE keyed on {scope_id, evidence_source} with pre-write endpoint checks and fail-closed ambiguity/negative guards; idempotency proven by cloud/ownership/{correlate,handler}_test.go and storage/cypher/cloud/ownership/edge_writer_test.go",
	DomainGCPRelationshipMaterialization:                    "additive, gated on FactLoader+GCPCloudResourceEdgeWriter with readiness lookup; idempotency proven by gcp_relationship_materialization_*_test.go",
	DomainAzureRelationshipMaterialization:                  "additive, gated on FactLoader+AzureCloudResourceEdgeWriter with readiness lookup; idempotency proven by azure_relationship_materialization_test.go",
	DomainWorkloadCloudRelationshipMaterialization:          "additive, gated on FactLoader+WorkloadCloudRelationshipEdgeWriter with readiness lookup; idempotency proven by workload_cloud_relationship_materialization_*_test.go",
	DomainObservabilityCoverageMaterialization:              "additive, gated on FactLoader+obscoverage.ObservabilityCoverageEdgeWriter with readiness lookup; idempotency proven by observability_coverage_materialization_*_test.go",
	DomainKubernetesCorrelationMaterialization:              "additive, gated on FactLoader+KubernetesCorrelationEdgeWriter with readiness lookup; idempotency proven by kubernetes_correlation_materialization_*_test.go",
	reducercontract.DomainKubernetesTopologyMaterialization: "additive, gated on FactLoader+kubernetes/topology.Writer with readiness lookup; MERGE on uid and on (source, type, target), rows built deterministically regardless of fact order or duplication; idempotency proven by kubernetes/topology/build_test.go TestBuildIsDeterministicUnderReplayAndReorder and storage/cypher/kubernetes/topology writer tests",
	DomainCrossplaneSatisfiedByMaterialization:              "additive, gated on FactLoader+CrossplaneSatisfiedByEdgeWriter; MATCH-MATCH-MERGE edge write is idempotent by (claim_uid, SATISFIED_BY, xrd_uid) and rows are deduplicated before write, idempotency proven by satisfied_by_edge_rows_test.go and crossplane_satisfied_by_edge/writer/dispatch_test.go",
	DomainEC2UsesProfileMaterialization:                     "declarative correlation-pack/v1 bundle (aws/ec2_uses_profile.yaml) gated on RulePackFactReader+GenericEdgeWriter with dual readiness lookup; idempotency proven by rulepack/aws_pilots_parity_test.go and eshu-conformance correlation-dsl",

	// Security group + IAM edge materializers: readiness-gated graph edges, proven
	// by their own suites.
	DomainSecurityGroupCidrMaterialization:         "declarative correlation-pack/v1 bundle (aws/security_group_cidr.yaml) gated on RulePackFactReader+GenericNodeWriter; publishes security_group_endpoint_uid; idempotency proven by rulepack/aws_wave0b_parity_test.go and eshu-conformance correlation-dsl",
	DomainSecurityGroupRuleMaterialization:         "declarative correlation-pack/v1 bundle (aws/security_group_rule.yaml) gated on RulePackFactReader+GenericNodeWriter; publishes security_group_rule_uid; idempotency proven by rulepack/aws_wave0b_fix_r1_test.go and eshu-conformance correlation-dsl",
	DomainSecurityGroupReachabilityMaterialization: "additive, gated on FactLoader+security-group reachability writers; idempotency proven by security_group_reachability_materialization_*_test.go",
	DomainIAMCanAssumeMaterialization:              "declarative correlation-pack/v1 bundle (aws/iam_can_assume.yaml) gated on RulePackFactReader+GenericEdgeWriter with readiness lookup; idempotency proven by rulepack/aws_wave0b_parity_test.go and eshu-conformance correlation-dsl",
	DomainIAMCanPerformMaterialization:             "additive, gated on FactLoader+IAMCanPerformEdgeWriter with readiness lookup; idempotency proven by iam_can_perform_materialization_*_test.go",
	DomainIAMEscalationMaterialization:             "additive, gated on FactLoader+IAMEscalationEdgeWriter with readiness lookup; idempotency proven by iam_escalation_materialization_*_test.go",
	DomainIAMInstanceProfileRoleMaterialization:    "declarative correlation-pack/v1 bundle (aws/iam_instance_profile_role.yaml) gated on RulePackFactReader+GenericEdgeWriter with readiness lookup; idempotency proven by rulepack/aws_pilots_parity_test.go and eshu-conformance correlation-dsl",
	DomainS3LogsToMaterialization:                  "declarative correlation-pack/v1 bundle (aws/s3_logs_to.yaml) gated on RulePackFactReader+GenericEdgeWriter with readiness lookup; idempotency proven by rulepack/aws_pilots_parity_test.go and eshu-conformance correlation-dsl",
	DomainS3ExternalPrincipalGrantMaterialization:  "declarative correlation-pack/v1 bundle (aws/s3_external_principal_grant.yaml) gated on RulePackFactReader+GenericNodeWriter+GenericEdgeWriter with readiness lookup; idempotency proven by rulepack/aws_pilots_parity_test.go and eshu-conformance correlation-dsl",
	DomainSSMHostInventoryMaterialization:          "additive, gated on FactLoader+SSMHostGraphWriter with fail-closed SSMHostBounds; uid-idempotent MERGE writes with committed-capture graph read-back and host-scoped retracts; idempotency proven by ssmhost/materialization_test.go (duplicate + concurrent convergence) and ssmhost/rows_test.go (defaults_ssm_host_test.go)",

	// Code evidence materializers + incident correlation + deployable-unit
	// correlation: evidence-loader gated cross-source fan-in, proven by their own
	// suites.
	DomainCodeTaintEvidence:              "additive, gated on CodeTaint evidence loader+writer with prior-generation check; idempotency proven by code/taint/evidence_materialization_test.go",
	DomainCodeInterprocEvidence:          "additive, gated on CodeInterproc evidence loader+writer with prior-generation check; idempotency proven by code/taint/interproc_evidence_materialization_test.go",
	DomainCodeFunctionSummary:            "additive, gated on CodeFunctionSummary loader+writer plus source/graph-id/value-flow writers; idempotency proven by code_function_summary_materialization_test.go",
	DomainIncidentRoutingMaterialization: "additive, gated on IncidentRouting evidence loader+writer with prior-generation check; idempotency proven by routing_materialization_test.go",
	DomainIncidentRepositoryCorrelation:  "additive, gated on PagerDuty routing loader+repo resolver+IncidentRepositoryCorrelationWriter; cross-source fan-in, idempotency proven by repository_correlation_test.go",
	DomainDeployableUnitCorrelation:      "additive, gated on DeployableUnitCorrelationHandler; cross-source/cross-scope candidate correlation with graph read-back, idempotency proven by deployable_unit_correlation_*_test.go",
	DomainWorkItemReadModel:              "additive, gated on FactLoader+WorkItemReadModelWriter; fenced Postgres upsert (equal fence converges), idempotency proven by workitem/handler_replay_test.go and storage/postgres/workitem/readmodel/store_test.go",
	DomainGCPIAMBindingReadModel:         "additive, gated on FactLoader+GCPIAMBindingReadModelWriter; fenced Postgres upsert and strict-fence prune (equal fence converges), idempotency proven by gcp/iam/handler_test.go TestHandleReplayBuildsIdenticalWrite and storage/postgres/gcp/iam/readmodel/store_test.go",
}
