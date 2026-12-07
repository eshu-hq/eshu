// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// BuildTerraformStateCloudMaterializationReducerIntent enqueues one reducer
// intent for DomainTerraformStateCloudMaterialization whenever an AWS scope
// generation contains aws_resource or ec2_instance_posture facts. Triggering on
// persistent AWS inventory presence ensures prior-generation APPLIED_AS edges
// still retract cleanly when state ownership disappears.
func BuildTerraformStateCloudMaterializationReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	if envelope, ok := lookup.FirstOfKind(cloud.AWSResourceFactKind); ok {
		return projectorintent.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainTerraformStateCloudMaterialization,
			EntityKey:    "aws_resource_materialization:" + scopeID,
			Reason:       "aws runtime resource facts observed for terraform state cloud join",
			FactID:       envelope.FactID,
			SourceSystem: projectorintent.SourceSystem(envelope),
		}, true
	}
	if envelope, ok := lookup.FirstOfKind(cloud.EC2InstancePostureFactKind); ok {
		return projectorintent.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainTerraformStateCloudMaterialization,
			EntityKey:    "ec2_instance_node_materialization:" + scopeID,
			Reason:       "ec2 instance posture facts observed for terraform state cloud join",
			FactID:       envelope.FactID,
			SourceSystem: projectorintent.SourceSystem(envelope),
		}, true
	}
	return projectorintent.ReducerIntent{}, false
}
