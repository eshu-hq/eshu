// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materialization

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func buildIntent(t *testing.T, envelopes []facts.Envelope) (projectorintent.ReducerIntent, bool) {
	t.Helper()
	lookup := projectorintent.NewFactLookup(envelopes)
	return BuildObservabilityCoverageMaterializationReducerIntent(
		scope.IngestionScope{ScopeID: "scope-1"},
		scope.ScopeGeneration{GenerationID: "gen-1"},
		lookup,
	)
}

func TestMaterializationIntentFiresOnObservabilityFacts(t *testing.T) {
	t.Parallel()

	intent, ok := buildIntent(t, []facts.Envelope{{
		FactID: "f-dash", FactKind: facts.ObservabilityObservedDashboardFactKind,
		SchemaVersion: "1.0.0",
		Payload:       map[string]any{"source_instance_id": "graf-1", "provider_object_uid": "dash-1"},
	}})
	if !ok {
		t.Fatal("observability.* generation must trigger materialization (#12236)")
	}
	if intent.FactID != "f-dash" {
		t.Fatalf("intent anchor = %q, want f-dash", intent.FactID)
	}
	if intent.EntityKey != "aws_resource_materialization:scope-1" {
		t.Fatalf("entity key drifted: %q", intent.EntityKey)
	}
}

func TestMaterializationIntentFiresOnSourceInstanceOnly(t *testing.T) {
	t.Parallel()

	// A lone source_instance still materializes an ObservabilitySource
	// node, unlike the correlation trigger which requires a coverage
	// signal.
	_, ok := buildIntent(t, []facts.Envelope{{
		FactID: "f-src", FactKind: facts.ObservabilitySourceInstanceFactKind,
		SchemaVersion: "1.0.0",
		Payload:       map[string]any{"source_instance_id": "graf-1"},
	}})
	if !ok {
		t.Fatal("source_instance generation must trigger materialization")
	}
}

func TestMaterializationIntentSilentWithoutObservabilityFacts(t *testing.T) {
	t.Parallel()

	_, ok := buildIntent(t, []facts.Envelope{{
		FactID: "f-repo", FactKind: "repository", Payload: map[string]any{},
	}})
	if ok {
		t.Fatal("unrelated facts must not trigger materialization")
	}
}
