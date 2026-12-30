// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materialized

import (
	awslogs "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/logs"
	awslateral "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/security/lateral"
	awstoxic "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/security/toxic"
	cloudownership "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/ownership"
	cloudsecurityfinding "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/security/finding"
	tfstateedge "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/tfstate"
	cypheradvisorywriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/advisory"
	cypherruntimedeclwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/runtime/declaration"
)

// init registers the runtime_declaration family (#8816) in
// singleTypeMaterializedEdgeFamilies from its own file, because
// single_type_families.go already sits past the 500-line cap. The entry is an
// ordinary single-type row: the registry, the drift guards and
// SingleTypeMaterializedEdgeTypes read it exactly as if it were in the table
// literal, since a package-level map is initialized before any init runs.
//
// The family writes one relationship type, DECLARES_RUNTIME, from the owning
// Repository to a RuntimeDeclaration node only this writer MERGEs. Both held
// retract variants name the type in their Repository-anchored expand and
// DETACH DELETE the owned nodes, so the edges go with them; the retracts scope
// by repository id (a node property the writer stamps), not by an edge
// scope_id, which is the pre-contract predicate shape this table permits. The
// edge MERGE carries no property map, so the family has no identity
// properties beyond its two endpoints.
func init() {
	// advisory_group (#10411) shares this init because the port census
	// keys scanned symbols by name: a second init in this package would
	// collide with this one. The family writes one relationship type,
	// AFFECTED_BY, from a Repository to an AdvisoryGroup node only this
	// writer MERGEs, keyed by the edge's package_id identity property.
	// Its stale retract anchors on the group node and complements a
	// $keep pair list; the held variants delete an edgeless group and,
	// for a group with no qualifying winners, delete the node with its
	// edges in the same shape. No evidence_source, scope, or generation
	// stamps exist on node or edge, so no retract scopes by them: the
	// group id anchor is the scope.
	singleTypeMaterializedEdgeFamilies["advisory_group"] = materializedEdgeFamily{
		EdgeTypes: map[string]string{
			"AFFECTED_BY": "repository-to-advisory-group edge (AdvisoryGroupWriter in edge/writer/advisory/group.go)",
		},
		RetractCypher: cypheradvisorywriter.AdvisoryGroupStaleEdgeRetractCypher,
		RetractVariants: []string{
			cypheradvisorywriter.AdvisoryGroupDeleteEdgelessCypher,
			cypheradvisorywriter.AdvisoryGroupEmptyRetractCypher,
		},
		IdentityCypher:     cypheradvisorywriter.AdvisoryGroupEdgeMergeCypher,
		IdentityProperties: []string{"package_id"},
	}

	singleTypeMaterializedEdgeFamilies["runtime_declaration"] = materializedEdgeFamily{
		EdgeTypes: map[string]string{
			"DECLARES_RUNTIME": "repository-to-declaration edge (RuntimeDeclarationWriter in edge/writer/runtime/declaration/writer.go)",
		},
		RetractCypher:   cypherruntimedeclwriter.RetractRuntimeDeclarationsCypher,
		RetractVariants: []string{cypherruntimedeclwriter.RetractRuntimeDeclarationsByPathCypher},
		IdentityCypher:  cypherruntimedeclwriter.RuntimeDeclarationUpsertCypher,
	}

	// tfstate_cloud (#12219) shares this init so no duplicate init symbol is
	// introduced in the package. It writes static endpoint-keyed APPLIED_AS edges
	// from TerraformStateResource to CloudResource.
	singleTypeMaterializedEdgeFamilies["tfstate_cloud"] = materializedEdgeFamily{
		EdgeTypes: map[string]string{
			"APPLIED_AS": "terraform-state-to-cloud-resource exact ARN edge (AppliedAsEdgeWriter in storage/cypher/cloud/tfstate)",
		},
		RetractCypher:  tfstateedge.RetractAppliedAsEdgesCypher,
		IdentityCypher: tfstateedge.UpsertAppliedAsEdgesCypher,
	}

	// Phase 2 cross-stack Terraform and tag-correlation families (#12307) share
	// this single init to register each distinct D3 edge family without duplicating
	// init symbols in the materialized package.
	singleTypeMaterializedEdgeFamilies["tfstate_applied_from_module"] = materializedEdgeFamily{
		EdgeTypes: map[string]string{
			"APPLIED_FROM_MODULE": "terraform state resource to owning TerraformModule cross-stack anchor edge (CrossStackEdgeWriter in storage/cypher/cloud/tfstate)",
		},
		RetractCypher:  tfstateedge.RetractAppliedFromModuleEdgesCypher,
		IdentityCypher: tfstateedge.UpsertAppliedFromModuleEdgesCypher,
	}
	singleTypeMaterializedEdgeFamilies["tfstate_reads_remote_state"] = materializedEdgeFamily{
		EdgeTypes: map[string]string{
			"READS_REMOTE_STATE": "terraform_remote_state state resource to target TerraformBackend edge (CrossStackEdgeWriter in storage/cypher/cloud/tfstate)",
		},
		RetractCypher:  tfstateedge.RetractReadsRemoteStateEdgesCypher,
		IdentityCypher: tfstateedge.UpsertReadsRemoteStateEdgesCypher,
	}
	singleTypeMaterializedEdgeFamilies["tfstate_reads_cloud_resource"] = materializedEdgeFamily{
		EdgeTypes: map[string]string{
			"READS_CLOUD_RESOURCE": "Terraform data source state resource to live CloudResource read edge (CrossStackEdgeWriter in storage/cypher/cloud/tfstate)",
		},
		RetractCypher:  tfstateedge.RetractReadsCloudResourceEdgesCypher,
		IdentityCypher: tfstateedge.UpsertReadsCloudResourceEdgesCypher,
	}
	singleTypeMaterializedEdgeFamilies["tfstate_tag_correlation"] = materializedEdgeFamily{
		EdgeTypes: map[string]string{
			"TAG_CORRELATED_WITH": "Terraform state resource to unique canonical tag-matched CloudResource candidate edge (CrossStackEdgeWriter in storage/cypher/cloud/tfstate)",
		},
		RetractCypher:  tfstateedge.RetractTagCorrelatedWithEdgesCypher,
		IdentityCypher: tfstateedge.UpsertTagCorrelatedWithEdgesCypher,
	}

	singleTypeMaterializedEdgeFamilies["vpc_lateral_reachability"] = materializedEdgeFamily{
		EdgeTypes: map[string]string{
			"CAN_REACH_LATERALLY": "VPC lateral reachability edge (VPCLateralReachabilityWriter in storage/cypher/cloud/aws/security/lateral)",
		},
		RetractCypher:  awslateral.RetractVPCLateralReachabilityEdgesCypher,
		IdentityCypher: awslateral.CanonicalVPCLateralReachabilityEdgeUpsertCypher,
	}

	singleTypeMaterializedEdgeFamilies["unified_logs_to"] = materializedEdgeFamily{
		EdgeTypes: map[string]string{
			"LOGS_TO": "Unified forensic logging edge (UnifiedLogsToWriter in storage/cypher/cloud/aws/logs)",
		},
		RetractCypher:  awslogs.RetractUnifiedLogsToEdgesCypher,
		IdentityCypher: awslogs.CanonicalUnifiedLogsToEdgeUpsertCypher,
	}

	singleTypeMaterializedEdgeFamilies["toxic_combination_finding"] = materializedEdgeFamily{
		EdgeTypes: map[string]string{
			"INVOLVES_RESOURCE": "Phase 3 toxic-combination finding to CloudResource edge (ToxicCombinationWriter in storage/cypher/cloud/aws/security/toxic)",
		},
		RetractKind:   retractKindEvidenceNodeDetach,
		RetractCypher: awstoxic.RetractToxicCombinationFindingsCypher,
		RetractVariants: []string{
			awstoxic.RetractScopeToxicCombinationFindingsCypher,
		},
		IdentityCypher: awstoxic.ToxicCombinationFindingUpsertCypher,
	}

	singleTypeMaterializedEdgeFamilies["cloud_security_finding"] = materializedEdgeFamily{
		EdgeTypes: map[string]string{
			"AFFECTS": "Normalized CloudSecurityFinding to correlated CloudResource edge (GraphWriter in storage/cypher/cloud/security/finding)",
		},
		RetractKind:   retractKindEvidenceNodeDetach,
		RetractCypher: cloudsecurityfinding.RetractFindingsCypher,
		RetractVariants: []string{
			cloudsecurityfinding.RetractScopeFindingsCypher,
		},
		IdentityCypher: cloudsecurityfinding.NodeUpsertCypher,
	}

	singleTypeMaterializedEdgeFamilies["cloud_resource_derived_ownership"] = materializedEdgeFamily{
		EdgeTypes: map[string]string{
			"DERIVED_OWNED_BY": "Derived CloudResource and mirrored OciRegistryRepository to owning Repository edge (EdgeWriter in storage/cypher/cloud/ownership)",
		},
		RetractCypher: cloudownership.RetractDerivedOwnedByCloudResourceCypher,
		RetractVariants: []string{
			cloudownership.RetractDerivedOwnedByOCIRepositoryCypher,
		},
		IdentityCypher:     cloudownership.UpsertDerivedOwnedByCloudResourceCypher,
		IdentityProperties: []string{"evidence_source", "scope_id"},
	}
}
