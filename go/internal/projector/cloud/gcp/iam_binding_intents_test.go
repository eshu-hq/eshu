// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcp

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// TestBuildIAMBindingReadModelReducerIntent proves an IAM-only generation
// enqueues one gcp_iam_binding_read_model intent anchored on the earliest
// observation, without also triggering resource materialization.
func TestBuildIAMBindingReadModelReducerIntent(t *testing.T) {
	t.Parallel()

	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactID: "warning", FactKind: cloud.GCPCollectionWarningFactKind},
		{FactID: "iam-first", FactKind: cloud.GCPIAMPolicyObservationFactKind, CollectorKind: " gcp-collector "},
		{FactID: "iam-later", FactKind: cloud.GCPIAMPolicyObservationFactKind},
	})
	got, ok := BuildIAMBindingReadModelReducerIntent("scope-iam", "generation-1", lookup)
	if !ok {
		t.Fatal("IAM-only generation enqueued no gcp_iam_binding_read_model intent")
	}
	if got.Domain != reducer.DomainGCPIAMBindingReadModel || got.EntityKey != "gcp_iam_binding_read_model:scope-iam" {
		t.Fatalf("intent = %#v", got)
	}
	if got.FactID != "iam-first" || got.SourceSystem != "gcp-collector" || got.Reason != "gcp iam policy observation facts observed" {
		t.Fatalf("intent = %#v, want earliest observation anchor", got)
	}
	if got.ScopeID != "scope-iam" || got.GenerationID != "generation-1" {
		t.Fatalf("scope generation = %q/%q", got.ScopeID, got.GenerationID)
	}
	if _, ok := BuildResourceMaterializationReducerIntent("scope-iam", "generation-1", lookup); ok {
		t.Fatal("IAM-only generation triggered gcp_resource_materialization")
	}
}

// TestBuildIAMBindingReadModelReducerIntentSkipsOtherKinds proves a resource
// generation, or a warning alone, enqueues no IAM binding intent.
func TestBuildIAMBindingReadModelReducerIntentSkipsOtherKinds(t *testing.T) {
	t.Parallel()

	for name, envelopes := range map[string][]facts.Envelope{
		"resource only": {{FactID: "r1", FactKind: cloud.GCPCloudResourceFactKind}},
		"warning only":  {{FactID: "w1", FactKind: cloud.GCPCollectionWarningFactKind}},
		"empty":         nil,
	} {
		if got, ok := BuildIAMBindingReadModelReducerIntent("scope", "generation", projectorintent.NewFactLookup(envelopes)); ok {
			t.Fatalf("%s: intent = %#v, want none", name, got)
		}
	}
}
