// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// BuildOwnershipCorrelationReducerIntent enqueues one scope-keyed reducer
// intent for DomainCloudResourceOwnershipCorrelation whenever an AWS scope
// generation carries aws_resource facts (#12462).
//
// Triggering persistently on aws_resource presence (rather than filtering to
// ECR/Lambda resources) mirrors the #5450 retract-safety invariant: a
// generation where ECR repositories or Lambda functions disappear still runs
// the reducer handler so stale DERIVED_OWNED_BY edges retract cleanly.
//
// The entity key intentionally matches aws_resource_materialization:<scope> so
// the reducer's cloud_resource_uid canonical_nodes_committed readiness gate
// aligns with DomainAWSResourceMaterialization.
func BuildOwnershipCorrelationReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstOfKind(cloud.AWSResourceFactKind)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducercontract.DomainCloudResourceOwnershipCorrelation,
		EntityKey:    "aws_resource_materialization:" + scopeID,
		Reason:       "aws cloud resource facts observed for derived ownership correlation",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}
