// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcp

import (
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// BuildIAMBindingReadModelReducerIntent returns one
// DomainGCPIAMBindingReadModel reducer intent when the scope generation
// carries any gcp_iam_policy_observation fact (eshu-hq/eshu#12262), so an IAM
// policy shard populates gcp_iam_bindings_current without operator action.
// The anchor is the earliest observation in original generation order, so the
// reducer claim is stable across reprojections. A gcp_collection_warning
// alone never triggers: the reducer reads it only to mark a generation
// partial. The entity key uses its own gcp_iam_binding_read_model:<scope>
// namespace, so the trigger never runs the CloudResource node retract of
// gcp_resource_materialization on an IAM-only generation.
func BuildIAMBindingReadModelReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstOfKind(cloud.GCPIAMPolicyObservationFactKind)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainGCPIAMBindingReadModel,
		EntityKey:    "gcp_iam_binding_read_model:" + scopeID,
		Reason:       "gcp iam policy observation facts observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}
