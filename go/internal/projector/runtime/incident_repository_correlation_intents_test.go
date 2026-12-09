// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestBuildProjectionQueuesIncidentRepositoryCorrelationForTerraformStateAndPagerDuty(t *testing.T) {
	t.Parallel()

	t.Run("terraform state pagerduty resource generation enqueues incident_repository_correlation", func(t *testing.T) {
		t.Parallel()
		scopeValue := scope.IngestionScope{
			ScopeID:      "tfstate:s3:prod/pagerduty.tfstate",
			SourceSystem: "terraform_state",
		}
		generation := scope.ScopeGeneration{
			ScopeID:      scopeValue.ScopeID,
			GenerationID: "tfstate-gen-1",
		}
		projection, err := buildProjection(scopeValue, generation, []facts.Envelope{{
			FactID:        "tfstate-pd-res-1",
			ScopeID:       scopeValue.ScopeID,
			GenerationID:  generation.GenerationID,
			FactKind:      cloud.TerraformStateResourceFactKind,
			SchemaVersion: cloud.TerraformStateResourceSchemaVersion,
			ObservedAt:    time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
			SourceRef:     facts.Ref{SourceSystem: "terraform_state"},
			Payload: map[string]any{
				"address":  "pagerduty_service.checkout",
				"type":     "pagerduty_service",
				"name":     "checkout",
				"mode":     "managed",
				"provider": `provider["registry.terraform.io/pagerduty/pagerduty"]`,
			},
		}})
		if err != nil {
			t.Fatalf("buildProjection() error = %v, want nil", err)
		}
		intent := requireIncidentRepositoryCorrelationIntent(t, projection.reducerIntents)
		if intent.ScopeID != scopeValue.ScopeID || intent.GenerationID != generation.GenerationID {
			t.Fatalf("intent scope/gen = (%q, %q), want (%q, %q)", intent.ScopeID, intent.GenerationID, scopeValue.ScopeID, generation.GenerationID)
		}
		if intent.FactID != "tfstate-pd-res-1" {
			t.Fatalf("FactID = %q, want tfstate-pd-res-1", intent.FactID)
		}
	})

	t.Run("terraform state applied pagerduty resource generation enqueues incident_repository_correlation", func(t *testing.T) {
		t.Parallel()
		scopeValue := scope.IngestionScope{
			ScopeID:      "tfstate:s3:prod/pagerduty.tfstate",
			SourceSystem: "terraform_state",
		}
		generation := scope.ScopeGeneration{
			ScopeID:      scopeValue.ScopeID,
			GenerationID: "tfstate-gen-2",
		}
		projection, err := buildProjection(scopeValue, generation, []facts.Envelope{{
			FactID:        "applied-pd-1",
			ScopeID:       scopeValue.ScopeID,
			GenerationID:  generation.GenerationID,
			FactKind:      factsincident.IncidentRoutingAppliedPagerDutyResourceFactKind,
			SchemaVersion: factsincident.IncidentRoutingSchemaVersionV1,
			ObservedAt:    time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
			SourceRef:     facts.Ref{SourceSystem: "terraform_state"},
			Payload: map[string]any{
				"resource_class":     "service",
				"provider_object_id": "PSVC1",
				"backend_kind":       "s3",
				"locator_hash":       "abc123",
			},
		}})
		if err != nil {
			t.Fatalf("buildProjection() error = %v, want nil", err)
		}
		intent := requireIncidentRepositoryCorrelationIntent(t, projection.reducerIntents)
		if intent.FactID != "applied-pd-1" {
			t.Fatalf("FactID = %q, want applied-pd-1", intent.FactID)
		}
	})

	t.Run("pagerduty routing generation enqueues incident_repository_correlation", func(t *testing.T) {
		t.Parallel()
		scopeValue := scope.IngestionScope{
			ScopeID:      "pagerduty:account:prod",
			SourceSystem: "pagerduty",
		}
		generation := scope.ScopeGeneration{
			ScopeID:      scopeValue.ScopeID,
			GenerationID: "pd-gen-1",
		}
		projection, err := buildProjection(scopeValue, generation, []facts.Envelope{{
			FactID:        "pd-svc-1",
			ScopeID:       scopeValue.ScopeID,
			GenerationID:  generation.GenerationID,
			FactKind:      factsincident.IncidentRoutingObservedPagerDutyServiceFactKind,
			SchemaVersion: factsincident.IncidentRoutingSchemaVersionV1,
			ObservedAt:    time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
			SourceRef:     facts.Ref{SourceSystem: "pagerduty"},
			Payload: map[string]any{
				"provider":   "pagerduty",
				"service_id": "PSVC1",
			},
		}})
		if err != nil {
			t.Fatalf("buildProjection() error = %v, want nil", err)
		}
		intent := requireIncidentRepositoryCorrelationIntent(t, projection.reducerIntents)
		if intent.FactID != "pd-svc-1" {
			t.Fatalf("FactID = %q, want pd-svc-1", intent.FactID)
		}
		if intent.SourceSystem != "pagerduty" {
			t.Fatalf("SourceSystem = %q, want pagerduty", intent.SourceSystem)
		}
	})

	t.Run("non-pagerduty terraform state generation does not enqueue incident_repository_correlation", func(t *testing.T) {
		t.Parallel()
		scopeValue := scope.IngestionScope{
			ScopeID:      "tfstate:s3:prod/aws.tfstate",
			SourceSystem: "terraform_state",
		}
		generation := scope.ScopeGeneration{
			ScopeID:      scopeValue.ScopeID,
			GenerationID: "tfstate-aws-1",
		}
		projection, err := buildProjection(scopeValue, generation, []facts.Envelope{{
			FactID:        "tfstate-aws-res-1",
			ScopeID:       scopeValue.ScopeID,
			GenerationID:  generation.GenerationID,
			FactKind:      cloud.TerraformStateResourceFactKind,
			SchemaVersion: cloud.TerraformStateResourceSchemaVersion,
			ObservedAt:    time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
			SourceRef:     facts.Ref{SourceSystem: "terraform_state"},
			Payload: map[string]any{
				"address":  "aws_s3_bucket.logs",
				"type":     "aws_s3_bucket",
				"name":     "logs",
				"mode":     "managed",
				"provider": `provider["registry.terraform.io/hashicorp/aws"]`,
			},
		}})
		if err != nil {
			t.Fatalf("buildProjection() error = %v, want nil", err)
		}
		for _, intent := range projection.reducerIntents {
			if intent.Domain == reducer.DomainIncidentRepositoryCorrelation {
				t.Fatalf("unexpected incident_repository_correlation intent: %#v", intent)
			}
		}
	})
}

func requireIncidentRepositoryCorrelationIntent(t *testing.T, intents []ReducerIntent) ReducerIntent {
	t.Helper()
	for _, intent := range intents {
		if intent.Domain == reducer.DomainIncidentRepositoryCorrelation {
			return intent
		}
	}
	t.Fatalf("expected %q intent, got %#v", reducer.DomainIncidentRepositoryCorrelation, intents)
	return ReducerIntent{}
}
