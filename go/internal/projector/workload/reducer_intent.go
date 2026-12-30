// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// BuildReducerIntent enqueues one reducer intent that promotes exact workload
// anchors on aws_resource facts into WorkloadInstance USES CloudResource graph
// edges. The entity key intentionally matches the CloudResource node
// materialization slice so the reducer can gate on that readiness row. The
// handler then defers, bounded, until the anchored WorkloadInstance nodes
// exist (#6785); the graph writer stays MATCH-only for anything still missing.
// A generation with no aws_resource fact but a gcp_cloud_resource fact
// enqueues the same domain for its eshu-workload labels (#12263).
func BuildReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstOfKind(cloud.AWSResourceFactKind)
	if !ok {
		return buildGCPReducerIntent(scopeID, generationID, lookup)
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainWorkloadCloudRelationshipMaterialization,
		EntityKey:    "aws_resource_materialization:" + scopeID,
		Reason:       "aws resource workload anchors observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}

// buildGCPReducerIntent enqueues the USES intent for gcp_cloud_resource label
// anchors, keyed by the GCP CloudResource materialization entity key so the
// handler's readiness gate waits for the GCP nodes.
func buildGCPReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstOfKind(cloud.GCPCloudResourceFactKind)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainWorkloadCloudRelationshipMaterialization,
		EntityKey:    "gcp_resource_materialization:" + scopeID,
		Reason:       "gcp resource workload label anchors observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}
