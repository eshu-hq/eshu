// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materialized

import (
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	cyphercodeevidencewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/code/evidence"
	cypherk8scorrwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/kubernetes/correlation"
	cypherprovenancewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/provenance"
	k8snodewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/kubernetes"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/exposure"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/iam"
	iambroad "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/iam/broad"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/security/group"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/semantic/entity"
)

func mustGenericEdgeUpsertSpecCypher(spec generic.EdgeWriteSpec) string {
	cypher, err := generic.EdgeUpsertCypher(spec)
	if err != nil {
		panic(err)
	}
	return cypher
}

func mustGenericEdgeUpsertCypher(sourceLabel, targetLabel, edgeType string) string {
	return mustGenericEdgeUpsertSpecCypher(generic.EdgeWriteSpec{
		SourceLabel:        sourceLabel,
		TargetLabel:        targetLabel,
		SourceIdentityKeys: []string{"uid"},
		TargetIdentityKeys: []string{"uid"},
		EdgeType:           edgeType,
	})
}

func mustGenericEdgeRetractCypher(sourceLabel, targetLabel, edgeType, rulePack string) string {
	cypher, err := generic.EdgeRetractCypher(generic.EdgeRetractSpec{
		SourceLabel: sourceLabel,
		TargetLabel: targetLabel,
		EdgeTypes:   []string{edgeType},
		RulePack:    rulePack,
		// Every caller is an embedded pack that opts in to legacy adoption
		// (adopt_legacy_owner in the bundled manifest), so the registry cites
		// the exact retract the rulepack Handler executes.
		AdoptLegacyUnpackedOwner: true,
	})
	if err != nil {
		panic(err)
	}
	return cypher
}

// The single-type registry table lives here rather than in families.go so
// neither file approaches the 500-line cap: this table is where every new
// one-relationship-type family registration lands, while families.go keeps
// the materializedEdgeFamily type, the identity declarations, and the
// accessors. materializedEdgeFamily is defined in families.go (same package).

// singleTypeMaterializedEdgeFamilies indexes the one-relationship-type families
// by their reducer domain constant value.
//
// Each type below is corroborated by three independent sources: the write
// template's MERGE, the retract alternation, and the domain's own producer.
// codeowners_ownership_edges and submodule_pin_edges are the two whose MERGE is
// assembled at runtime rather than written as a literal in the template file, so
// for those the retract is the load-bearing confirmation.
var singleTypeMaterializedEdgeFamilies = map[string]materializedEdgeFamily{
	"shell_exec": {
		EdgeTypes:      map[string]string{"EXECUTES_SHELL": "shell invocation edge (BatchCanonicalShellExecUpsertCypher)"},
		RetractCypher:  edgewriter.RetractShellExecEdgesCypher,
		IdentityCypher: edgewriter.BatchCanonicalShellExecUpsertCypher,
	},
	"workload_dependency": {
		EdgeTypes:          map[string]string{"DEPENDS_ON": "workload-to-workload dependency (BatchCanonicalWorkloadDependencyUpsertCypher)"},
		RetractCypher:      sourcecypher.RetractWorkloadDependencyEdgesCypher,
		IdentityCypher:     sourcecypher.BatchCanonicalWorkloadDependencyUpsertCypher,
		IdentityProperties: []string{"identity_key"},
	},
	"deployable_unit_edges": {
		EdgeTypes:      map[string]string{"CORRELATES_DEPLOYABLE_UNIT": "deployable-unit correlation (BatchCanonicalDeployableUnitCorrelationUpsertCypher)"},
		RetractCypher:  node.RetractDeployableUnitCorrelationEdgesCypher,
		IdentityCypher: node.BatchCanonicalDeployableUnitCorrelationUpsertCypher,
	},
	"handles_route": {
		EdgeTypes:      map[string]string{"HANDLES_ROUTE": "handler-to-route binding (BatchCanonicalHandlesRouteEdgeUpsertCypher)"},
		RetractCypher:  node.RetractHandlesRouteEdgesCypher,
		IdentityCypher: node.BatchCanonicalHandlesRouteEdgeUpsertCypher,
	},
	"runs_in": {
		EdgeTypes:      map[string]string{"RUNS_IN": "entity-runs-in-workload edge (BatchCanonicalRunsInEdgeUpsertCypher)"},
		RetractCypher:  node.RetractRunsInEdgesCypher,
		IdentityCypher: node.BatchCanonicalRunsInEdgeUpsertCypher,
	},
	"invokes_cloud_action": {
		EdgeTypes:      map[string]string{"INVOKES_CLOUD_ACTION": "code-to-cloud-action invocation (BatchCanonicalInvokesCloudActionUpsertCypher)"},
		RetractCypher:  node.RetractInvokesCloudActionEdgesCypher,
		IdentityCypher: node.BatchCanonicalInvokesCloudActionUpsertCypher,
	},
	"codeowners_ownership_edges": {
		EdgeTypes: map[string]string{
			"DECLARES_CODEOWNER": "CODEOWNERS ownership declaration (rule pack codeowners_ownership via GenericEdgeWriter)",
		},
		RetractCypher: mustGenericEdgeRetractCypher("Repository", "CodeownerTeam", "DECLARES_CODEOWNER", "codeowners_ownership"),
		RetractVariants: []string{
			node.RetractCodeownersOwnershipEdgesCypher,
		},
		IdentityCypher: mustGenericEdgeUpsertSpecCypher(generic.EdgeWriteSpec{
			SourceLabel:              "Repository",
			TargetLabel:              "CodeownerTeam",
			SourceIdentityKeys:       []string{"id"},
			TargetIdentityKeys:       []string{"ref"},
			EdgeType:                 "DECLARES_CODEOWNER",
			RelationshipIdentityKeys: []string{"pattern", "source_path"},
		}),
		IdentityProperties: []string{"pattern", "source_path"},
	},
	"submodule_pin_edges": {
		EdgeTypes:          map[string]string{"PINS_SUBMODULE": "submodule commit pin (BatchCanonicalSubmodulePinEdgeCypher)"},
		RetractCypher:      node.RetractSubmodulePinEdgesCypher,
		IdentityCypher:     node.BatchCanonicalSubmodulePinEdgeCypher,
		IdentityProperties: []string{"path"},
	},
	"rationale_edges": {
		EdgeTypes:      map[string]string{"EXPLAINS": "rationale-to-entity edge (BatchCanonicalRationaleExplainsEdgeCypher)"},
		RetractCypher:  node.RetractRationaleEdgesCypher,
		IdentityCypher: node.BatchCanonicalRationaleExplainsEdgeCypher,
	},
	// The fifteen DIRECT-materialization families registered here (#6228;
	// #8359 for semantic_entity_containment).
	// Unlike every entry above them, these reach the graph straight from their
	// own reducer port with no shared-projection intent row in between, so
	// reducer.DirectMaterializedEdgeFamilies() enumerates them rather than
	// reducer.MaterializedEdgeFamilies().
	//
	// All three types below are read off the Cypher the port executes, never off
	// the port's name and never off its statement-metadata label. That is the
	// #6181 rule, and all three families are cases where the shortcut would have
	// produced the wrong answer:
	//
	//   - kubernetes_namespace_environment's port is named
	//     WriteKubernetesNamespaceNodes and MERGEs a relationship.
	//   - iam_instance_profile_role's statement-metadata label is
	//     iamInstanceProfileRoleEdgeLabel ("IAM_INSTANCE_PROFILE_HAS_ROLE"),
	//     which is NOT a graph relationship type; the type its template MERGEs
	//     is HAS_ROLE.
	//   - workload_cloud_relationship's statement-metadata label is
	//     workloadCloudRelationshipEdgeLabel ("WORKLOAD_USES_CLOUD_RESOURCE"),
	//     which is NOT a graph relationship type; the type its template MERGEs
	//     is USES.
	//
	// Since #6309 nine of the fifteen carry coverage rows:
	// kubernetes_namespace_environment, iam_instance_profile_role,
	// iam_can_assume, iam_can_perform, ec2_uses_profile, s3_logs_to,
	// iam_escalation, authenticates_vault_role, and uses_vault_policy.
	// Registering a family here makes `eshu-ifa assert-edges -domain <family>`
	// addressable and lets its vacuity guard resolve; it does not assert that
	// any live matrix drives it. workload_cloud_relationship,
	// kubernetes_correlation, code_taint_evidence, semantic_entity_containment,
	// security_group_rule_endpoint, s3_external_principal_grant, and
	// uses_service_account still carry their waiver rows in
	// specs/ifa-materialized-edge-coverage-direct.v1.yaml for that reason.
	//
	// kubernetes_namespace_environment's write template MERGEs the Environment
	// node with a property map and the relationship without one, so the
	// identity scan (which only matches a property map on a relationship
	// MERGE, `-[rel:TYPE {...}]`) correctly reports no identity properties:
	// this edge keys on its two endpoint nodes alone.
	"kubernetes_namespace_environment": {
		EdgeTypes:      map[string]string{"TARGETS_ENVIRONMENT": "namespace-to-environment binding (CanonicalKubernetesNamespaceWithEnvironmentUpsertCypher)"},
		RetractCypher:  k8snodewriter.RetractKubernetesNamespaceStaleTargetsEnvironmentCypher,
		IdentityCypher: k8snodewriter.CanonicalKubernetesNamespaceWithEnvironmentUpsertCypher,
	},
	// iam_instance_profile_role's IdentityCypher holds the %s FORMAT const
	// itself, unformatted. The token substituted into it comes from
	// iamInstanceProfileRoleRelationshipVocabulary, a closed single-member set
	// screened per row by validateIAMInstanceProfileRoleRelationshipType, so
	// HAS_ROLE is the only type this writer can emit. The template MERGEs on
	// its two endpoint nodes alone, so the identity scan yields nothing
	// whether or not the %s has been substituted.
	"iam_instance_profile_role": {
		EdgeTypes:      map[string]string{"HAS_ROLE": "IAM instance-profile to role attachment (rule pack iam_instance_profile_role via GenericEdgeWriter)"},
		RetractCypher:  mustGenericEdgeRetractCypher("CloudResource", "CloudResource", "HAS_ROLE", "iam_instance_profile_role"),
		IdentityCypher: mustGenericEdgeUpsertCypher("CloudResource", "CloudResource", "HAS_ROLE"),
	},
	// workload_cloud_relationship follows the same single-vocabulary shape:
	// IdentityCypher holds the %s FORMAT const unformatted, and the token
	// substituted into it comes from workloadCloudRelationshipVocabulary, a
	// closed single-member set screened per row by
	// validateWorkloadCloudRelationshipType, so USES is the only type this
	// writer can emit. The template MERGEs on its two endpoint nodes alone
	// (the WorkloadInstance is matched, not merged), so the identity scan
	// yields nothing whether or not the %s has been substituted.
	// workloadCloudRelationshipEdgeLabel ("WORKLOAD_USES_CLOUD_RESOURCE") is
	// statement metadata carried beside the query, not a graph relationship
	// type -- the same #6181-shaped trap iam_instance_profile_role documents
	// one level below the port name.
	"workload_cloud_relationship": {
		EdgeTypes:      map[string]string{"USES": "workload-instance to cloud-resource attachment (WorkloadCloudRelationshipUpsertCypherFormat)"},
		RetractCypher:  relationship.RetractWorkloadCloudRelationshipEdgesCypher,
		IdentityCypher: relationship.WorkloadCloudRelationshipUpsertCypherFormat,
	},
	// iam_can_assume is written by the bundled iam_can_assume rule pack through
	// GenericEdgeWriter. The pack keys the relationship MERGE on writer_key
	// (edge_identity_keys in the pack YAML) so a Tier-3 reducer plugin's
	// CAN_ASSUME edge on the same endpoint pair, keyed by the extension host on
	// the plugin's producer id, stays a separate relationship. The identity is
	// therefore (source, CAN_ASSUME, target, writer_key), and IdentityCypher is
	// the keyed statement the pack runs.
	"iam_can_assume": {
		EdgeTypes:     map[string]string{"CAN_ASSUME": "assuming-principal to role trust attachment (rule pack iam_can_assume via GenericEdgeWriter)"},
		RetractCypher: mustGenericEdgeRetractCypher("CloudResource", "CloudResource", "CAN_ASSUME", "iam_can_assume"),
		IdentityCypher: mustGenericEdgeUpsertSpecCypher(generic.EdgeWriteSpec{
			SourceLabel:              "CloudResource",
			TargetLabel:              "CloudResource",
			SourceIdentityKeys:       []string{"uid"},
			TargetIdentityKeys:       []string{"uid"},
			EdgeType:                 "CAN_ASSUME",
			RelationshipIdentityKeys: []string{"writer_key"},
		}),
		IdentityProperties: []string{"writer_key"},
	},
	// iam_can_perform follows the same single-vocabulary shape as the three
	// entries above it, minus the %s: CanonicalIAMCanPerformEdgeUpsertCypher
	// bakes the static CAN_PERFORM token directly into the MERGE (the granted
	// action set lives in rel.actions, never in the relationship type), so
	// CAN_PERFORM is still the only type this writer can emit. The template
	// MERGEs on its two endpoint nodes alone (both are MATCHed, never
	// merged), so IdentityProperties stays nil — the identity scan yields
	// nothing. iamCanPerformEdgeLabel IS "CAN_PERFORM" here (the const
	// doubles as the relationship type and the statement-metadata tag);
	// "IAM_CAN_PERFORM" appears nowhere in code, so the type is read off the
	// template, never derived from the port or family name.
	"iam_can_perform": {
		EdgeTypes:      map[string]string{"CAN_PERFORM": "principal to resource effective-permission attachment (CanonicalIAMCanPerformEdgeUpsertCypher)"},
		RetractCypher:  iam.RetractIAMCanPerformEdgesCypher,
		IdentityCypher: iam.CanonicalIAMCanPerformEdgeUpsertCypher,
	},
	// iam_escalation follows the same static-token shape as iam_can_perform:
	// CanonicalIAMEscalationEdgeUpsertCypher bakes the static
	// CAN_ESCALATE_TO token directly into the MERGE (the merged primitive
	// set lives in rel.primitives, never in the relationship type), so
	// CAN_ESCALATE_TO is still the only type this writer can emit. The
	// template MERGEs on its two endpoint nodes alone (both are MATCHed,
	// never merged, on the uid index), so IdentityProperties stays nil —
	// the identity scan yields nothing. iamEscalationEdgeLabel IS
	// "CAN_ESCALATE_TO" here (the const doubles as the relationship type
	// and the statement-metadata tag); "IAM_ESCALATION" appears nowhere in
	// code, so the type is read off the template, never derived from the
	// port or family name.
	"iam_escalation": {
		EdgeTypes:      map[string]string{"CAN_ESCALATE_TO": "principal to target privilege-escalation attachment (CanonicalIAMEscalationEdgeUpsertCypher)"},
		RetractCypher:  iam.RetractIAMEscalationEdgesCypher,
		IdentityCypher: iam.CanonicalIAMEscalationEdgeUpsertCypher,
	},
	// ec2_uses_profile follows the same single-vocabulary shape as
	// iam_instance_profile_role: IdentityCypher holds the %s FORMAT const
	// unformatted, and the token substituted into it comes from
	// ec2UsesProfileRelationshipVocabulary, a closed single-member set
	// screened per row by validateEC2UsesProfileRelationshipType, so
	// USES_PROFILE is the only type this writer can emit. The template
	// MERGEs on its two endpoint nodes alone (both are MATCHed, never
	// merged), so the identity scan yields nothing whether or not the %s
	// has been substituted.
	// ec2UsesProfileEdgeLabel ("EC2_USES_PROFILE") is statement metadata
	// carried beside the query, not a graph relationship type -- the same
	// #6181-shaped trap iam_instance_profile_role documents one level
	// below the port name.
	"ec2_uses_profile": {
		EdgeTypes:      map[string]string{"USES_PROFILE": "EC2-instance to IAM instance-profile attachment (rule pack ec2_uses_profile via GenericEdgeWriter)"},
		RetractCypher:  mustGenericEdgeRetractCypher("CloudResource", "CloudResource", "USES_PROFILE", "ec2_uses_profile"),
		IdentityCypher: mustGenericEdgeUpsertCypher("CloudResource", "CloudResource", "USES_PROFILE"),
	},
	// s3_logs_to follows the same single-vocabulary shape as
	// iam_instance_profile_role: IdentityCypher holds the %s FORMAT const
	// unformatted, and the token substituted into it comes from
	// s3LogsToRelationshipVocabulary, a closed single-member set screened
	// per row by validateS3LogsToRelationshipType, so LOGS_TO is the only
	// type this writer can emit. The template MERGEs on its two endpoint
	// nodes alone (both are MATCHed, never merged), so the identity scan
	// yields nothing whether or not the %s has been substituted.
	// s3LogsToEdgeLabel ("S3_LOGS_TO") is statement metadata carried beside
	// the query, not a graph relationship type -- the same #6181-shaped
	// trap iam_instance_profile_role documents one level below the port
	// name.
	"s3_logs_to": {
		EdgeTypes:      map[string]string{"LOGS_TO": "S3-bucket and unified AWS log delivery attachment (rule pack s3_logs_to via GenericEdgeWriter)"},
		RetractCypher:  mustGenericEdgeRetractCypher("CloudResource", "CloudResource", "LOGS_TO", "s3_logs_to"),
		IdentityCypher: mustGenericEdgeUpsertCypher("CloudResource", "CloudResource", "LOGS_TO"),
	},
	// kubernetes_correlation follows the same single-vocabulary shape as
	// s3_logs_to with one fewer substitution: IdentityCypher holds the %s
	// FORMAT const unformatted, and the one hole fills per row from the
	// closed OCI source vocabulary (screened per row by
	// kubernetesCorrelationEdgeSourceLabel, so only OciImageManifest,
	// OciImageIndex, and OciImageDescriptor can reach the node-label
	// position). RUNS_IMAGE needs no vocabulary: it is a static token in
	// the template, kept out of the MERGE property map, so no row content
	// can change the type this writer emits. The template MERGEs on its
	// two endpoint nodes alone (both are MATCHed, never merged), so the
	// identity scan yields nothing whether or not the %s has been
	// substituted.
	// kubernetesCorrelationEdgeLabel ("RUNS_IMAGE") is statement metadata
	// carried beside the query that happens to spell the graph
	// relationship type — the same #6181-shaped trap
	// iam_instance_profile_role documents one level below the port name,
	// kept honest here by reading the type off the template instead.
	"kubernetes_correlation": {
		EdgeTypes:      map[string]string{"RUNS_IMAGE": "Kubernetes-workload to digest-addressed OCI source image attachment (CanonicalKubernetesCorrelationEdgeUpsertCypherFormat)"},
		RetractCypher:  cypherk8scorrwriter.RetractKubernetesCorrelationEdgesCypher,
		IdentityCypher: cypherk8scorrwriter.CanonicalKubernetesCorrelationEdgeUpsertCypherFormat,
	},
	// code_taint_evidence is the first evidenceNodeDetach family (#6228 split
	// verdict, kind A). Its edges hang off private CodeTaintEvidence nodes no
	// other production writer MERGEs (pinned by the sole-creator census in
	// go/internal/storage/cypher), so the retract reaps the nodes with
	// DETACH DELETE and the edges cascade. The edge type is still declared
	// here so the resolver scopes assert-edges to it; the drift guard derives
	// it from the held write template rather than trusting this literal.
	"code_taint_evidence": {
		EdgeTypes:     map[string]string{"HAS_TAINT_EVIDENCE": "taint finding edge (CodeTaintEvidenceWriter in edge/writer/code/evidence/taint.go)"},
		RetractKind:   retractKindEvidenceNodeDetach,
		RetractCypher: cyphercodeevidencewriter.RetractCodeTaintEvidenceCypher,
		RetractVariants: []string{
			cyphercodeevidencewriter.RetractStaleCodeTaintEvidenceCypher,
			cyphercodeevidencewriter.RetractCodeTaintEvidenceByUIDsCypher,
			cyphercodeevidencewriter.RetractStaleCodeTaintEvidenceByUIDsCypher,
		},
		IdentityCypher: cyphercodeevidencewriter.CodeTaintEvidenceUpsertCypher,
	},
	// semantic_entity_containment shares its CONTAINS type with the canonical
	// node writer, so it registers only since #8359 gave it a dedicated
	// edge retract (the #6228 verdict excluded its old shared-node DETACH
	// DELETE). RetractCypher holds the stamped-edge retract; the node-scoped
	// and delta variants join RetractVariants — the drift guard pins every
	// held variant's alternation against CONTAINS. Edgeless-node reaps stay
	// unheld (they delete nodes, never edges). Endpoint labels plus the rel
	// stamp fence the canonical population out — see endpoints.go.
	"semantic_entity_containment": {
		EdgeTypes:     map[string]string{"CONTAINS": "file/impl-block to semantic entity containment (semantic entity writer templates in semantic/entity/statements.go)"},
		RetractCypher: entity.RetractSemanticEntityContainmentEdgesCypher,
		RetractVariants: []string{
			entity.RetractSemanticEntityContainmentNodeScopedEdgesCypher,
			entity.RetractSemanticEntityContainmentDeltaEdgesCypher,
			entity.RetractSemanticEntityContainmentDeltaNodeScopedEdgesCypher,
		},
		IdentityCypher: entity.SemanticEntityContainmentUpsertCypher,
	},
	// security_group_rule_endpoint is the single-type TO sibling of the
	// multi-type security_group_sg_rule family (#6228): the rule -> endpoint
	// edge MERGEs the static TO token while the target-node LABEL varies per
	// row over the closed endpoint vocabulary screened by
	// validateSecurityGroupEndpointLabel. The label fills a MATCH node-label
	// position, never the relationship-type position, so TO is still the only
	// type this writer can emit. IdentityCypher holds the FORMAT const
	// unformatted; the template MERGEs on its two endpoint nodes alone, so
	// IdentityProperties stays nil. The ledger-anchored ByUIDs variant joins
	// RetractVariants so the drift guard pins both.
	"security_group_rule_endpoint": {
		EdgeTypes:     map[string]string{"TO": "rule-to-endpoint attachment (CanonicalSecurityGroupToEdgeUpsertCypherFormat)"},
		RetractCypher: group.RetractSecurityGroupToEdgesCypher,
		RetractVariants: []string{
			group.RetractSecurityGroupToEdgesByUIDsCypher,
		},
		IdentityCypher: group.CanonicalSecurityGroupToEdgeUpsertCypherFormat,
	},
	// s3_external_principal_grant follows the same single-vocabulary shape as
	// iam_instance_profile_role: IdentityCypher holds the %s FORMAT const
	// unformatted, and the token substituted into it comes from
	// s3ExternalPrincipalGrantRelationshipVocabulary, a closed single-member
	// set screened per row by
	// validateS3ExternalPrincipalGrantRelationshipType, so GRANTS_ACCESS_TO
	// is the only type this writer can emit. The template MERGEs the
	// relationship on its two endpoint nodes alone, so IdentityProperties
	// stays nil.
	"s3_external_principal_grant": {
		EdgeTypes:      map[string]string{"GRANTS_ACCESS_TO": "bucket-to-external-principal grant (rule pack s3_external_principal_grant via GenericEdgeWriter)"},
		RetractCypher:  mustGenericEdgeRetractCypher("CloudResource", "ExternalPrincipal", "GRANTS_ACCESS_TO", "s3_external_principal_grant"),
		IdentityCypher: mustGenericEdgeUpsertCypher("CloudResource", "ExternalPrincipal", "GRANTS_ACCESS_TO"),
	},
	// The five SECRETS_IAM_* families below follow the same static-token
	// shape as iam_can_perform: each writer template bakes its static
	// relationship token directly into the MERGE on its two endpoint nodes
	// alone (both MATCHed by uid, never merged), so IdentityProperties
	// stays nil. Since #13587 every one is a relAlternation family: several
	// scopes share the same SecretsIAM* node uids, so the old
	// evidenceNodeDetach retract (DETACH DELETE on the node) wiped other
	// scopes' edges. RetractScope now deletes each scope's edges
	// explicitly by scope_id + evidence_source before pruning orphaned
	// nodes, and each held retract below is that explicit edge retract.
	// The per-scope (not IN-list) predicate shape holds because the
	// single-type drift guard pins the type alternation, not the scope
	// predicate shape.
	"uses_service_account": {
		EdgeTypes:      map[string]string{"SECRETS_IAM_USES_SERVICE_ACCOUNT": "workload-to-service-account attachment (CanonicalSecretsIAMUsesServiceAccountEdgeUpsertCypher)"},
		RetractCypher:  iam.RetractSecretsIAMUsesServiceAccountEdgeCypher,
		IdentityCypher: iam.CanonicalSecretsIAMUsesServiceAccountEdgeUpsertCypher,
	},
	"assumes_iam_role": {
		// #nosec G101 -- registry entry: the key is a graph relationship type and the description names a Cypher-template identifier, not a credential
		EdgeTypes:      map[string]string{"SECRETS_IAM_ASSUMES_IAM_ROLE": "service-account to IAM-role CloudResource assumption (SecretsIAMAssumesIAMRoleEdgeUpsertCypher in cloud/aws/iam/secrets_graph_cypher.go)"},
		RetractCypher:  iam.RetractSecretsIAMAssumesIAMRoleEdgeCypher,
		IdentityCypher: iam.SecretsIAMAssumesIAMRoleEdgeUpsertCypher,
	},
	// authenticates_vault_role holds both SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE
	// anchors: the ServiceAccount-anchored primary and, as a variant, the
	// CloudResource-anchored Vault cloud bridge retract (#12263). Both name
	// the same relationship type, so each held variant satisfies the
	// alternation guard on its own.
	"authenticates_vault_role": {
		EdgeTypes:     map[string]string{"SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE": "service-account to Vault-role authentication (SecretsIAMAuthenticatesVaultRoleEdgeUpsertCypher in cloud/aws/iam/secrets_graph_cypher.go)"},
		RetractCypher: iam.RetractSecretsIAMAuthenticatesVaultRoleEdgeCypher,
		RetractVariants: []string{
			iam.RetractSecretsIAMCloudAuthenticatesVaultRoleEdgeCypher,
		},
		IdentityCypher: iam.SecretsIAMAuthenticatesVaultRoleEdgeUpsertCypher,
	},
	"uses_vault_policy": {
		// #nosec G101 -- registry entry: the key is a graph relationship type and the description names a Cypher-template identifier, not a credential
		EdgeTypes:      map[string]string{"SECRETS_IAM_USES_VAULT_POLICY": "Vault-role to Vault-policy use (SecretsIAMUsesVaultPolicyEdgeUpsertCypher in cloud/aws/iam/secrets_graph_cypher.go)"},
		RetractCypher:  iam.RetractSecretsIAMUsesVaultPolicyEdgeCypher,
		IdentityCypher: iam.SecretsIAMUsesVaultPolicyEdgeUpsertCypher,
	},
	"grants_secret_read": {
		// #nosec G101 -- registry entry: the key is a graph relationship type and the description names a Cypher-template identifier, not a credential
		EdgeTypes:      map[string]string{"SECRETS_IAM_GRANTS_SECRET_READ": "Vault-policy to secret-path grant (SecretsIAMGrantsSecretReadEdgeUpsertCypher in cloud/aws/iam/secrets_graph_cypher.go)"},
		RetractCypher:  iam.RetractSecretsIAMGrantsSecretReadEdgeCypher,
		IdentityCypher: iam.SecretsIAMGrantsSecretReadEdgeUpsertCypher,
	},
	// built_from is the first single-type family whose relationship MERGE
	// keys on more than its two endpoint nodes: the template MERGEs
	// `-[rel:BUILT_FROM {scope_id, evidence_source}]->`, so the canonical
	// identity includes both and IdentityProperties declares them (the
	// identity scan reads them straight out of the held const). Two
	// writers share this type — container-image-identity and the exact
	// workflow-image slice of ci_cd_run_correlation — but both MERGE the
	// same identity shape with their own evidence_source, so one row
	// covers both; the retract scopes by scope+evidence_source per
	// writer. The PUBLISHES twin below shares the shape.
	"built_from": {
		EdgeTypes:          map[string]string{"BUILT_FROM": "container image to builder repository (CanonicalProvenanceBuiltFromCypher)"},
		RetractCypher:      cypherprovenancewriter.RetractProvenanceBuiltFromEdgesCypher,
		IdentityCypher:     cypherprovenancewriter.CanonicalProvenanceBuiltFromCypher,
		IdentityProperties: []string{"evidence_source", "scope_id"},
	},
	// publishes shares built_from's property-keyed MERGE shape on both its
	// templates: the Package and PackageVersion upserts MERGE the identical
	// `-[rel:PUBLISHES {scope_id, evidence_source}]->` identity, so one
	// held const plus this comment covers both and IdentityProperties
	// declares them once. The Package template stands as the held const;
	// its twin (CanonicalProvenancePublishesPackageVersionCypher) is named
	// here so a future divergence between the two has somewhere to land
	// instead of silently changing half the family's identity.
	"publishes": {
		EdgeTypes:          map[string]string{"PUBLISHES": "repository to owned package or published version (CanonicalProvenancePublishesPackageCypher, twin CanonicalProvenancePublishesPackageVersionCypher)"},
		RetractCypher:      cypherprovenancewriter.RetractProvenancePublishesEdgesCypher,
		IdentityCypher:     cypherprovenancewriter.CanonicalProvenancePublishesPackageCypher,
		IdentityProperties: []string{"evidence_source", "scope_id"},
	},
	// derived_from shares built_from's property-keyed MERGE shape: the
	// template MERGEs `-[rel:DERIVED_FROM {scope_id, evidence_source}]->`,
	// so the canonical identity includes both and IdentityProperties
	// declares them. attribution_basis rides SET-only beside the MERGE and
	// is a fixture pin, never identity.
	"derived_from": {
		EdgeTypes:          map[string]string{"DERIVED_FROM": "built container image to Dockerfile-declared base image (CanonicalProvenanceDerivedFromCypher)"},
		RetractCypher:      cypherprovenancewriter.RetractProvenanceDerivedFromEdgesCypher,
		IdentityCypher:     cypherprovenancewriter.CanonicalProvenanceDerivedFromCypher,
		IdentityProperties: []string{"evidence_source", "scope_id"},
	},
	// code_interproc_evidence follows the same static-token shape as
	// iam_can_perform: CodeInterprocEvidenceUpsertCypher bakes the static
	// TAINT_FLOWS_TO token directly into the MERGE, so TAINT_FLOWS_TO is the
	// only type this writer can emit. Unlike its endpoint-only siblings the
	// MERGE keys on evidence_uid besides the two endpoint Function nodes
	// (the edge is keyed on its evidence uid so a re-projection is
	// idempotent and distinct flows between the same pair stay separate),
	// so IdentityProperties declares it and the identity drift guard
	// extracts the same property map out of the held write template.
	// codeInterprocEvidenceRelType (string(edgetype.TaintFlowsTo)) is the
	// const the writer stamps beside the query; the type is read off the
	// template's MERGE, never derived from the port or family name.
	"code_interproc_evidence": {
		EdgeTypes:     map[string]string{"TAINT_FLOWS_TO": "cross-function value-flow finding edge (CodeInterprocEvidenceUpsertCypher)"},
		RetractCypher: cyphercodeevidencewriter.RetractCodeInterprocEvidenceCypher,
		RetractVariants: []string{
			cyphercodeevidencewriter.RetractCodeInterprocEvidenceSourceCypher,
			cyphercodeevidencewriter.RetractStaleCodeInterprocEvidenceCypher,
			cyphercodeevidencewriter.RetractCodeInterprocEvidenceByUIDsCypher,
			cyphercodeevidencewriter.RetractCodeInterprocEvidenceSourceByUIDsCypher,
			cyphercodeevidencewriter.RetractStaleCodeInterprocEvidenceByUIDsCypher,
		},
		IdentityCypher:     cyphercodeevidencewriter.CodeInterprocEvidenceUpsertCypher,
		IdentityProperties: []string{"evidence_uid"},
	},
	"indirect_exposure": {
		EdgeTypes:     map[string]string{"EXPOSED_VIA": "indirect public exposure edge (IndirectExposureEdgeUpsertCypher)"},
		RetractKind:   retractKindRelAlternation,
		RetractCypher: exposure.RetractIndirectExposureEdgesCypher,
		RetractVariants: []string{
			exposure.RetractScopeIndirectExposureEdgesCypher,
		},
		IdentityCypher: exposure.IndirectExposureEdgeUpsertCypher,
	},
	"iam_broad_grant": {
		EdgeTypes:     map[string]string{"CAN_PERFORM_BROAD": "broad/wildcard IAM grant edge (WildcardScopeUpsertCypher)"},
		RetractKind:   retractKindEvidenceNodeDetach,
		RetractCypher: iambroad.RetractIAMBroadGrantsCypher,
		RetractVariants: []string{
			iambroad.RetractScopeIAMBroadGrantsCypher,
		},
		IdentityCypher: iambroad.WildcardScopeUpsertCypher,
	},
}
