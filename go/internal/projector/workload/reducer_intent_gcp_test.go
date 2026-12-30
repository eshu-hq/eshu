// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// TestBuildReducerIntentQueuesGCPLabelAnchors proves a gcp_cloud_resource
// generation enqueues the USES intent under the GCP CloudResource
// materialization entity key, so the readiness gate waits for the GCP nodes
// (#12263).
func TestBuildReducerIntentQueuesGCPLabelAnchors(t *testing.T) {
	t.Parallel()
	const scope = "gcp:project:p1"
	lookup := projectorintent.NewFactLookup([]facts.Envelope{{
		FactID: "gcp-1", FactKind: cloud.GCPCloudResourceFactKind, CollectorKind: "gcp_cloud",
		ObservedAt: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC), SourceRef: facts.Ref{SourceSystem: "gcp"},
	}})
	got, ok := BuildReducerIntent(scope, "gen-1", lookup)
	if !ok {
		t.Fatal("ok = false, want true")
	}
	want := projectorintent.ReducerIntent{
		ScopeID: scope, GenerationID: "gen-1",
		Domain:    reducer.DomainWorkloadCloudRelationshipMaterialization,
		EntityKey: "gcp_resource_materialization:" + scope,
		Reason:    "gcp resource workload label anchors observed",
		FactID:    "gcp-1", SourceSystem: "gcp",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("intent = %#v, want %#v", got, want)
	}
}
