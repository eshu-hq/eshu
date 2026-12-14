// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// TestBuildProjectionQueuesGCPIAMBindingReadModel proves an IAM-policy shard
// generation reaches the gcp_iam_binding_read_model domain through the
// shared dispatcher (#12262) and does not also queue
// gcp_resource_materialization.
func TestBuildProjectionQueuesGCPIAMBindingReadModel(t *testing.T) {
	t.Parallel()
	scopeValue := scope.IngestionScope{ScopeID: "gcp:project:demo:iam_policy", SourceSystem: "gcp"}
	generation := scope.ScopeGeneration{ScopeID: scopeValue.ScopeID, GenerationID: "gcp-gen-1"}
	intents := appendScopeGenerationReducerIntents(nil, scopeValue, generation, []facts.Envelope{{
		FactID: "iam-1", ScopeID: scopeValue.ScopeID, GenerationID: generation.GenerationID,
		FactKind: cloud.GCPIAMPolicyObservationFactKind, SchemaVersion: cloud.GCPIAMPolicyObservationSchemaVersion,
	}})
	var matched int
	for _, intent := range intents {
		switch intent.Domain {
		case reducer.DomainGCPIAMBindingReadModel:
			matched++
			if intent.FactID != "iam-1" || intent.EntityKey != "gcp_iam_binding_read_model:"+scopeValue.ScopeID {
				t.Fatalf("intent = %+v", intent)
			}
		case reducer.DomainGCPResourceMaterialization:
			t.Fatalf("IAM-only generation queued %+v", intent)
		}
	}
	if matched != 1 {
		t.Fatalf("gcp_iam_binding_read_model intents = %d, want 1 (all intents: %+v)", matched, intents)
	}
}
