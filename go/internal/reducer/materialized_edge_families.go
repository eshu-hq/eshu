// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

import "sort"

// MaterializedEdgeFamilies returns the drift-proof enumeration of reducer
// domains that materialize graph edges directly from parser/collector facts,
// for the Ifá `materialized_edges:<domain>` exhaustiveness gate (#5351). The
// gate binds an Odù expectation to each returned family so a reducer
// materialization silently ceasing to produce an edge family is caught,
// mirroring the P2/P4 graph-determinism and fault-injection proof this
// package already backs (go/internal/ifa/graphdump, scripts/verify-ifa-
// determinism.sh, scripts/verify-ifa-fault-injection.sh).
//
// The result is exactly allProjectionDomains (shared_projection.go), sorted:
// the 14 reducer-owned shared/edge projection domains that write graph edges
// through the ordering-safe shared-projection intent path (repo_dependency,
// workload_dependency, code_calls, sql_relationships, shell_exec,
// inheritance_edges, documentation_edges, rationale_edges,
// deployable_unit_edges, handles_route, runs_in, invokes_cloud_action,
// codeowners_ownership_edges, submodule_pin_edges).
// The full set contains 14 allProjectionDomains families.
// TestMaterializedEdgeFamiliesLocksToAllProjectionDomains locks the two in
// lockstep so a domain added to or removed from allProjectionDomains moves
// this enumeration in the same change, never a second hand-edit.
//
// This is a narrower set than the reducer's full materialized-edge surface.
// The reducer also writes edges DIRECTLY, one family per port straight to a
// go/internal/storage/cypher writer with no intent row in between, and those
// families are enumerated by DirectMaterializedEdgeFamilies below rather than
// here. #5351 landed the gate plus first coverage for sql_relationships,
// leaving the rest waived to per-family child issues. #5991 later added the
// live code_calls baseline/fault proof, #5994 added documentation_edges, #5998
// added rationale_edges, #5993/#6158 wired deployable_unit_edges' vacuity
// guard into the resolver dispatch and its Odu into the catalog -- both
// existed with their own tests but neither was reachable from a production
// coverage run -- and #6002 added the submodule_pin_edges Odu, cassette, and
// expected-edge-set fixture. #5992/#6160 added codeowners_ownership_edges,
// #5999 added repo_dependency, and #5996/#6001 added inheritance_edges and
// shell_exec. #6003 added workload_dependency. #5995/#6000/#5997 added
// handles_route/runs_in/invokes_cloud_action, the last three families under
// this umbrella.
// Those changes removed their families' waivers. No allProjectionDomains
// family carries a waiver as of this change: #5543's decomposition into
// per-domain child issues (#5991-#6003) is complete, and #5543 is closed.
// The direct-materialization families below carry waivers of their own,
// tracked by #6228.
func MaterializedEdgeFamilies() []string {
	out := make([]string, 0, len(reducercontract.ProjectionDomains()))
	for _, domain := range reducercontract.ProjectionDomains() {
		out = append(out, string(domain))
	}
	sort.Strings(out)
	return out
}

// Direct-materialization edge families for the Ifá `materialized_edges:<family>`
// exhaustiveness gate (#6181, coverage tracked by #6228).
//
// MaterializedEdgeFamilies (materialized_edge_families.go) inventories the
// SHARED half of the reducer's materialized-edge surface: the domains that
// reach the graph through the ordering-safe shared-projection intent path, one
// bare WriteEdges port carrying the family as a runtime `domain` argument. The
// enumeration below inventories the DIRECT half: the ports the reducer declares to write one
// specific edge family straight to a go/internal/storage/cypher writer, with no
// intent row in between.
//
// The two halves are kept in separate enumerations on purpose.
// MaterializedEdgeFamilies is locked to allProjectionDomains by
// TestMaterializedEdgeFamiliesLocksToAllProjectionDomains, and three further
// guards are asserted total over its result in both directions (the cypher
// identity map, the Ifá trigger-stem map, and the ledger's waiver-surface
// check). Folding the direct families into it would loosen the lockstep and
// force twenty-eight hand-fed entries into each of those totality maps, to buy
// nothing the coverage gate cannot get by reading both enumerations.
//
// # Why the port name is not the source of truth
//
// A previous attempt at this enumeration derived the family set by matching
// reducer interface methods against `^Write(.+)Edges$`, on the stated belief
// that the name shape was structural — that a port writing exactly one family
// always bakes that family into its name. It is a convention, not a structure,
// and six ports break it. WriteKubernetesNamespaceNodes is named for nodes and
// MERGEs TARGETS_ENVIRONMENT; WriteCodeInterprocEvidence and
// WriteCodeTaintEvidence are named for evidence and MERGE TAINT_FLOWS_TO and
// HAS_TAINT_EVIDENCE; WriteSemanticEntities is named for entities and MERGEs
// CONTAINS. A name-derived enumeration reports green while those families stay
// invisible, which is the exact false green the exhaustiveness gate exists to
// prevent, reproduced inside the fix for it.
//
// So the tables below are keyed by port and classified against the Cypher each
// port actually executes.
// TestDirectMaterializedEdgePortsMatchTheExecutedCypher
// (go/internal/ifa/materializededges) re-derives that classification from the
// go/internal/storage/cypher source and holds these tables to it, in both
// directions and over every reducer graph-write port — so a new port must be
// classified here on the commit that adds it, whatever it is named.

// directMaterializedEdgeFamilyByPort maps each reducer edge-write port to the
// materialized-edge family it writes.
//
// The family name is the ledger's `materialized_edges:<family>` surface key. It
// is close to the port name for most entries but is NOT derived from it: where
// the port name would mislead, the family is named for the relationship the
// port materializes instead. kubernetes_namespace_environment is the clearest
// case — deriving it mechanically would produce "kubernetes_namespace_nodes",
// an edge family named for nodes, and every reader of the ledger would then
// carry the same wrong belief that produced the name-derived enumeration this
// table replaces.
var directMaterializedEdgeFamilyByPort = map[string]string{
	// Secrets/IAM projection (secrets_iam_graph_projection.go ->
	// cypher/secrets_iam_graph_writer.go). Five edge ports beside four
	// node-only ports on one writer; the node ports are excluded below.
	"WriteUsesServiceAccountEdges":     "uses_service_account",
	"WriteAssumesIAMRoleEdges":         "assumes_iam_role",
	"WriteAuthenticatesVaultRoleEdges": "authenticates_vault_role",
	"WriteUsesVaultPolicyEdges":        "uses_vault_policy",
	"WriteGrantsSecretReadEdges":       "grants_secret_read",

	// IAM materialization. iam_can_perform / iam_can_assume are two of the
	// five families #6181 named by inspection.
	"WriteIAMCanPerformEdges": "iam_can_perform",
	"WriteIAMBroadGrants":     "iam_broad_grant",
	"WriteIAMCanAssumeEdges":  "iam_can_assume",
	"WriteIAMEscalationEdges": "iam_escalation",

	// AWS resource / relationship materialization.
	"WriteCloudResourceEdges":               "cloud_resource",
	"WriteCloudResourceContainerImageEdges": "cloud_resource_container_image",
	"WriteDerivedOwnershipEdges":            "cloud_resource_derived_ownership",
	"WriteVPCLateralReachabilityEdges":      "vpc_lateral_reachability",
	"WriteWorkloadCloudRelationshipEdges":   "workload_cloud_relationship",

	// Security-group reachability. Two ports, two families: the SG->rule edge
	// and the rule->endpoint edge are separately materialized and can regress
	// independently, so they are not collapsed into one row.
	"WriteSecurityGroupSGRuleEdges":       "security_group_sg_rule",
	"WriteSecurityGroupRuleEndpointEdges": "security_group_rule_endpoint",

	// Container-image and package provenance.
	"WriteBuiltFromEdges":   "built_from",
	"WriteDerivedFromEdges": "derived_from",
	"WritePublishesEdges":   "publishes",

	// Kubernetes and Crossplane correlation.
	"WriteKubernetesCorrelationEdges": "kubernetes_correlation",
	"WriteCrossplaneSatisfiedByEdges": "crossplane_satisfied_by",
	"WriteAppliedAsEdges":             "tfstate_cloud",
	"WriteAppliedFromModuleEdges":     "tfstate_applied_from_module",
	"WriteReadsRemoteStateEdges":      "tfstate_reads_remote_state",
	"WriteReadsCloudResourceEdges":    "tfstate_reads_cloud_resource",
	"WriteTagCorrelatedWithEdges":     "tfstate_tag_correlation",
	"WriteCloudflareEdges":            "cloudflare_origin_edges",
	"WriteDNSRecordEdges":             "cloud_dns",
	"WriteKubernetesTopologyEdges":    "kubernetes_topology",
	"WriteKubernetesTopologyBridges":  "kubernetes_topology_bridges",
	"WriteIndirectExposureEdges":      "indirect_exposure",
	"WriteToxicCombinationFindings":   "toxic_combination_finding",
	"WriteCloudSecurityFindings":      "cloud_security_finding",
	"WriteVulnerabilityPostures":      "cloud_security_finding",
	"WriteTrustedAdvisorChecks":       "cloud_security_finding",
	"RetractSourceRecords":            "cloud_security_finding",

	// Observability coverage.
	"WriteObservabilityCoverageEdges": "observability_coverage",

	// Observability and PagerDuty topology (#12236): the closed-vocabulary
	// topology writer in edge/writer MERGEs the topology nodes' bridges
	// (QUERIES_DATASOURCE through TRIGGERED_BY_RULE). The two ports share
	// one writer core but are distinct families because each reducer domain
	// owns its evidence source and retract scope.
	"WriteObservabilityTopology": "observability_topology",
	"WritePagerDutyTopology":     "pagerduty_topology",

	// Runtime declarations (#8816): Repository-[:DECLARES_RUNTIME]->
	// RuntimeDeclaration, reaped by DETACH DELETE of the owned nodes.
	"WriteRuntimeDeclarations": "runtime_declaration",

	// Advisory groups (#10411): Repository-[:AFFECTED_BY]->AdvisoryGroup,
	// reconciled per group from canonical winners; stale edges retract by
	// keep-list and an edgeless group node is deleted.
	"ReconcileAdvisoryGroup": "advisory_group",

	// Supply-chain graph (#12258): the closed-vocabulary writer in
	// edge/writer/supplychain MERGEs each family's owned edges from its own
	// nodes (HAS_SBOM, HAS_ATTESTATION, CONTAINS_COMPONENT; RUNS_PIPELINE,
	// PRODUCES_IMAGE, DEPLOYED_TO_ENVIRONMENT; FLAGS_REPOSITORY,
	// REFERENCES_ADVISORY) and retracts them per node against the desired
	// set. The advisory group impact port MERGEs AFFECTED_BY_IMAGE and
	// AFFECTED_BY_WORKLOAD and retracts them by keep-list per group.
	"WriteSBOMAttestationGraph":         "sbom_attestation_graph",
	"WriteCICDGraph":                    "cicd_graph",
	"WriteSecurityAlertGraph":           "security_alert_graph",
	"ReconcileAdvisoryGroupImpactEdges": "advisory_group_impact",

	// Wave 2 graph bridges (#12263). The work item writer in
	// edge/writer/workitem MERGEs WorkItem nodes, their LINKED_TO_REPO,
	// CHILD_OF, BLOCKS, RELATES_TO edges, TRACKED_BY from Incident nodes, and
	// the WorkItem side of REFERENCES_WORK_ITEM; the document writer in
	// edge/writer/document MERGEs DocumentationDocument nodes, the AlertRule
	// DOCUMENTED_IN bridge, and the document side of REFERENCES_WORK_ITEM. The
	// secrets/IAM cloud bridge MERGEs SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE
	// from an AWS or GCP CloudResource principal, a distinct family from the
	// service-account authenticates_vault_role edge because its source label,
	// evidence, and endpoint readiness differ.
	"WriteWorkItemGraph":                    "work_item_graph",
	"WriteIncidentTracking":                 "incident_tracking",
	"WriteIncidentFinding":                  "incident_finding",
	"WriteDocumentGraph":                    "documentation_document_graph",
	"WriteCloudAuthenticatesVaultRoleEdges": "cloud_authenticates_vault_role",

	// The five ports whose names do not carry their family. Each is a real
	// production write site, not a dead port; each MERGEs the relationship
	// named beside it.
	"WriteCodeInterprocEvidence":    "code_interproc_evidence",          // TAINT_FLOWS_TO
	"WriteCodeTaintEvidence":        "code_taint_evidence",              // HAS_TAINT_EVIDENCE
	"WriteIncidentRoutingEvidence":  "incident_routing_evidence",        // incident -> routing
	"WriteKubernetesNamespaceNodes": "kubernetes_namespace_environment", // TARGETS_ENVIRONMENT
	"WriteSemanticEntities":         "semantic_entity_containment",      // CONTAINS
}

// rulePackDirectMaterializedEdgeFamilies lists direct materialized-edge
// families migrated from bespoke Go writers onto DeclarativeRulePackHandler +
// GenericEdgeWriter (#13750). They carry no dedicated per-family Go write port
// anymore, so DirectMaterializedEdgeFamilies includes them explicitly so Ifá
// coverage and family-registry lockstep continue covering them end to end.
var rulePackDirectMaterializedEdgeFamilies = []string{
	"ec2_uses_profile",
	"iam_instance_profile_role",
	"s3_external_principal_grant",
	"s3_logs_to",
}

// directMaterializedEdgeNodeOnlyPorts are the reducer graph-write ports that
// upsert NODES only, mapped to the label each owns.
//
// They are listed rather than left out because leaving a port out is
// indistinguishable from never having looked at it — the same absence-is-not-a
// -waiver argument #6181 makes about the ledger itself, one level down. A port
// here is a reviewed decision that it materializes no edge.
//
// The drift guard is total in the EDGE direction only, and the distinction
// matters. It fails a port that MERGEs a relationship without being declared, a
// port declared node-only that MERGEs one anyway, and a port declared an edge
// family that writes none. A port in neither table that writes no edge falls
// through silently — which is deliberate, not an oversight.
//
// TestPortClassificationResidueIsIntentional
// (go/tools/internal/ifa/materializededges/port_census_test.go)
// bounds that one-directional contract without coupling the documentation to
// incidental counts. After removing declared edge and node-only ports, the
// production typed scan permits only retract-, sweep-, or execute-shaped
// methods, the read-only HasCanonicalCodeTargets port, and WriteEdges. It pins
// the non-command residue exactly, so a new unexplained port fails instead of
// silently widening the exemption. WriteEdges is the shared-projection port:
// it writes edges, but the family travels as a runtime domain argument and is
// enumerated by MaterializedEdgeFamilies rather than the direct-family table.
//
// The method-shape allowance is not evidence that a port is node-only. The
// executed-Cypher classification still fails any such port that MERGEs a
// relationship without a direct-family declaration. The asymmetry is only in
// the other direction: a port that writes no edge need not belong in either
// direct classification table.
//
// Four of these sit in cypher/secrets_iam_graph_writer.go beside five edge
// ports, and WriteSecurityGroupRuleNodes sits in
// cypher/security_group_reachability_edge_writer.go beside two. A file-level
// scan would call all seven edge writers. They are node-only because the
// Cypher each one actually executes MERGEs a labelled node and no
// relationship.
var directMaterializedEdgeNodeOnlyPorts = map[string]string{
	"WriteServiceAccountNodes":                "SecretsIAMServiceAccount",
	"WriteVaultAuthRoleNodes":                 "SecretsIAMVaultAuthRole",
	"WriteVaultPolicyNodes":                   "SecretsIAMVaultPolicy",
	"WriteSecretMetadataPathNodes":            "SecretsIAMSecretMetadataPath",
	"WriteSecurityGroupRuleNodes":             "SecurityGroupRule",
	"WriteCidrBlockNodes":                     "CidrBlock",
	"WritePrefixListNodes":                    "PrefixList",
	"WriteCloudResourceNodes":                 "CloudResource",
	"WriteEC2InstanceNodes":                   "EC2Instance",
	"WriteEC2InstanceIdentityNodes":           "EC2InstanceIdentity",
	"WriteEC2InternetExposureNodes":           "EC2InternetExposure",
	"WriteRDSPostureNodes":                    "RDSPosture",
	"WriteS3InternetExposureNodes":            "S3InternetExposure",
	"WriteIndirectExposureNodes":              "IndirectExposure",
	"WriteKubernetesWorkloadNodes":            "KubernetesWorkload",
	"WriteCloudflareNodeProperties":           "CloudResource",
	"WriteDNSRecordNodes":                     "DNSRecord",
	"WriteGuardDutyDetectorArchivedSummaries": "CloudResource",
	// One port, eight labels: the live topology labels in
	// storage/cypher/kubernetes/topology.NodeLabels (#12231).
	"WriteKubernetesTopologyNodes": "KubernetesTopology (8 labels)",
	// Stamps tracking_claim on existing WorkItem nodes under the row's exact
	// fence before WriteIncidentTracking merges TRACKED_BY (#12263 F1).
	"ClaimIncidentTracking":   "WorkItem",
	"ReleaseIncidentTracking": "WorkItem",
	// Stamps finding_claim on existing Incident nodes under the row's exact
	// fence before WriteIncidentFinding merges TRIGGERED_BY_FINDING (#12857).
	"ClaimIncidentFinding":   "Incident",
	"ReleaseIncidentFinding": "Incident",
}

// sharedProjectionEdgeWritePort is the one graph-write port that belongs to
// neither table: it writes edges, but the family travels as a runtime `domain`
// argument rather than being fixed by the port, and its possible values are
// exactly MaterializedEdgeFamilies(). Classifying it as a direct family would
// double-count all fourteen shared families; classifying it as node-only would
// be false. It is named here so the drift guard's totality has somewhere to put
// it instead of an unexplained exemption.
const sharedProjectionEdgeWritePort = "WriteEdges"

// SharedProjectionEdgeWritePort returns the name of the shared-projection
// edge-write port, whose families are enumerated by MaterializedEdgeFamilies()
// rather than by DirectMaterializedEdgeFamilies().
func SharedProjectionEdgeWritePort() string {
	return sharedProjectionEdgeWritePort
}

// DirectMaterializedEdgeFamilies returns the sorted, deduplicated set of
// materialized-edge families the reducer writes directly, bypassing the
// shared-projection intent path MaterializedEdgeFamilies() inventories.
//
// Every returned family needs a row in the DIRECT half of the ledger,
// specs/ifa-materialized-edge-coverage-direct.v1.yaml — a coverage row, or a
// waiver naming its tracked issue, but present either way. A family absent
// from that file is not leniently treated, it is invisible: the exhaustiveness
// gate emits no row, no finding and no output for it, and reports green.
//
// The shared half, specs/ifa-materialized-edge-coverage.v1.yaml, belongs to
// MaterializedEdgeFamilies() above and is the wrong file for a direct family.
// A row written there is reconciled against the other enumeration, which is
// the cross-half misplacement the split exists to prevent — reached, this
// time, by a maintainer doing what the comment said.
func DirectMaterializedEdgeFamilies() []string {
	seen := make(map[string]struct{})
	var out []string
	for _, family := range directMaterializedEdgeFamilyByPort {
		if _, dup := seen[family]; dup {
			continue
		}
		seen[family] = struct{}{}
		out = append(out, family)
	}
	for _, family := range rulePackDirectMaterializedEdgeFamilies {
		if _, dup := seen[family]; dup {
			continue
		}
		seen[family] = struct{}{}
		out = append(out, family)
	}
	sort.Strings(out)
	return out
}

// DirectMaterializedEdgeWritePorts returns the sorted names of the reducer
// interface ports that write a direct materialized-edge family, so the drift
// guard can compare this classification against the Cypher those ports execute
// without importing the table itself.
func DirectMaterializedEdgeWritePorts() []string {
	out := make([]string, 0, len(directMaterializedEdgeFamilyByPort))
	for port := range directMaterializedEdgeFamilyByPort {
		out = append(out, port)
	}
	sort.Strings(out)
	return out
}

// DirectMaterializedEdgeNodeOnlyWritePorts returns the sorted names of the
// reducer graph-write ports reviewed as materializing no edge, so the drift
// guard's classification is total over every graph-write port rather than
// silently ignoring the ones it does not recognise.
func DirectMaterializedEdgeNodeOnlyWritePorts() []string {
	out := make([]string, 0, len(directMaterializedEdgeNodeOnlyPorts))
	for port := range directMaterializedEdgeNodeOnlyPorts {
		out = append(out, port)
	}
	sort.Strings(out)
	return out
}

// DirectMaterializedEdgeFamilyForPort returns the family the named port writes
// and whether the port is a classified direct edge-write port.
//
// The second return is false for an unclassified port, and callers MUST fail
// closed on it rather than treating the family as absent: an unrecognised port
// is a registration bug, never a valid steady state.
func DirectMaterializedEdgeFamilyForPort(port string) (string, bool) {
	family, ok := directMaterializedEdgeFamilyByPort[port]
	return family, ok
}
