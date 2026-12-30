// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func buildMaterializationIntent(t *testing.T, envelopes []facts.Envelope) (projectorintent.ReducerIntent, bool) {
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

	intent, ok := buildMaterializationIntent(t, []facts.Envelope{{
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
	if intent.Reason != "observability source facts observed" {
		t.Fatalf("reason = %q, want %q", intent.Reason, "observability source facts observed")
	}
	if intent.EntityKey != "observability_topology:scope-1" {
		t.Fatalf("entity key = %q, want %q", intent.EntityKey, "observability_topology:scope-1")
	}
}

func TestMaterializationIntentFiresOnSourceInstanceOnly(t *testing.T) {
	t.Parallel()

	// A lone source_instance still materializes an ObservabilitySource
	// node, unlike the correlation trigger which requires a coverage
	// signal.
	_, ok := buildMaterializationIntent(t, []facts.Envelope{{
		FactID: "f-src", FactKind: facts.ObservabilitySourceInstanceFactKind,
		SchemaVersion: "1.0.0",
		Payload:       map[string]any{"source_instance_id": "graf-1"},
	}})
	if !ok {
		t.Fatal("source_instance generation must trigger materialization")
	}
}

func awsResourceEnvelope(resourceType string) facts.Envelope {
	return facts.Envelope{
		FactID:        "f-aws",
		ScopeID:       "scope-1",
		GenerationID:  "gen-1",
		FactKind:      cloud.AWSResourceFactKind,
		SchemaVersion: cloud.AWSResourceSchemaVersion,
		CollectorKind: "aws_cloud",
		ObservedAt:    time.Date(2026, 5, 14, 10, 0, 0, 0, time.UTC),
		SourceRef:     facts.Ref{SourceSystem: "aws"},
		Payload: map[string]any{
			"account_id":    "123456789012",
			"arn":           "arn:aws:cloudwatch:us-east-1:123456789012:alarm:cpu-high",
			"region":        "us-east-1",
			"resource_id":   "cpu-high",
			"resource_type": resourceType,
		},
	}
}

// TestMaterializationIntentFiresOnAWSObservabilityResource proves the
// aws_resource candidate branch: a closed-set observability resource type
// triggers with the AWS reason, and any other AWS resource type does not.
func TestMaterializationIntentFiresOnAWSObservabilityResource(t *testing.T) {
	t.Parallel()

	intent, ok := buildMaterializationIntent(t, []facts.Envelope{awsResourceEnvelope("aws_cloudwatch_alarm")})
	if !ok {
		t.Fatal("aws_cloudwatch_alarm must trigger materialization")
	}
	if intent.Reason != "aws observability resource facts observed" {
		t.Fatalf("reason = %q, want the AWS observability reason", intent.Reason)
	}
	if intent.EntityKey != "aws_resource_materialization:scope-1" {
		t.Fatalf("entity key = %q, want %q", intent.EntityKey, "aws_resource_materialization:scope-1")
	}
	if _, ok := buildMaterializationIntent(t, []facts.Envelope{awsResourceEnvelope("aws_s3_bucket")}); ok {
		t.Fatal("non-observability AWS resource must not trigger materialization")
	}
	if awsObservabilityResourceTriggerFact(facts.Envelope{
		FactKind: "repository",
		Payload:  map[string]any{"resource_type": "aws_cloudwatch_alarm"},
	}) {
		t.Fatal("non-aws_resource envelope must not match awsObservabilityResourceTriggerFact")
	}
}

// TestMaterializationIntentHybridPrefersAWSObservabilityResource proves that a
// hybrid scope carrying both observability.* facts and an AWS observability
// aws_resource fact still anchors to the AWS observability resource with
// aws_resource_materialization:<scope>, regardless of input order, so the
// canonical-nodes readiness gate still holds COVERS edge projection (#12876).
func TestMaterializationIntentHybridPrefersAWSObservabilityResource(t *testing.T) {
	t.Parallel()

	intent, ok := buildMaterializationIntent(t, []facts.Envelope{
		{
			FactID: "f-dash", FactKind: facts.ObservabilityObservedDashboardFactKind,
			SchemaVersion: "1.0.0",
			Payload:       map[string]any{"source_instance_id": "graf-1", "provider_object_uid": "dash-1"},
		},
		awsResourceEnvelope("aws_cloudwatch_alarm"),
	})
	if !ok {
		t.Fatal("hybrid observability + AWS generation must trigger materialization")
	}
	if intent.FactID != "f-aws" {
		t.Fatalf("intent anchor = %q, want f-aws", intent.FactID)
	}
	if intent.Reason != "aws observability resource facts observed" {
		t.Fatalf("reason = %q, want %q", intent.Reason, "aws observability resource facts observed")
	}
	if intent.EntityKey != "aws_resource_materialization:scope-1" {
		t.Fatalf("entity key = %q, want %q", intent.EntityKey, "aws_resource_materialization:scope-1")
	}
}

func TestMaterializationIntentSilentWithoutObservabilityFacts(t *testing.T) {
	t.Parallel()

	_, ok := buildMaterializationIntent(t, []facts.Envelope{{
		FactID: "f-repo", FactKind: "repository", Payload: map[string]any{},
	}})
	if ok {
		t.Fatal("unrelated facts must not trigger materialization")
	}
}
