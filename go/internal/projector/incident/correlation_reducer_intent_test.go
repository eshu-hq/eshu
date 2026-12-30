// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func testEnvelope(factID, factKind, sourceSystem, collectorKind string, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      factKind,
		SchemaVersion: "1.0.0",
		CollectorKind: collectorKind,
		ObservedAt:    time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		SourceRef:     facts.Ref{SourceSystem: sourceSystem},
		Payload:       payload,
	}
}

func TestBuildIncidentCorrelationReducerIntent(t *testing.T) {
	t.Parallel()

	t.Run("queues from pagerduty terraform_state_resource", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			testEnvelope("tf-aws-1", cloud.TerraformStateResourceFactKind, "terraform_state", "terraform_state", map[string]any{
				"address":  "aws_s3_bucket.logs",
				"type":     "aws_s3_bucket",
				"provider": `provider["registry.terraform.io/hashicorp/aws"]`,
			}),
			testEnvelope("tf-pd-1", cloud.TerraformStateResourceFactKind, "terraform_state", "terraform_state", map[string]any{
				"address":  "pagerduty_service.checkout",
				"type":     "pagerduty_service",
				"provider": `provider["registry.terraform.io/pagerduty/pagerduty"]`,
			}),
		})
		got, ok := BuildIncidentCorrelationReducerIntent(testScopeID, testGenerationID, lookup)
		if !ok {
			t.Fatal("ok = false, want true")
		}
		want := projectorintent.ReducerIntent{
			ScopeID:      testScopeID,
			GenerationID: testGenerationID,
			Domain:       reducer.DomainIncidentRepositoryCorrelation,
			EntityKey:    "incident_repository_correlation:" + testScopeID,
			Reason:       "terraform state or pagerduty routing evidence observed",
			FactID:       "tf-pd-1",
			SourceSystem: "terraform_state",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("intent = %#v, want %#v", got, want)
		}
	})

	t.Run("does not queue from non-pagerduty terraform_state_resource", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			testEnvelope("tf-aws-1", cloud.TerraformStateResourceFactKind, "terraform_state", "terraform_state", map[string]any{
				"address":  "aws_s3_bucket.logs",
				"type":     "aws_s3_bucket",
				"provider": `provider["registry.terraform.io/hashicorp/aws"]`,
			}),
		})
		got, ok := BuildIncidentCorrelationReducerIntent(testScopeID, testGenerationID, lookup)
		if ok || !reflect.DeepEqual(got, projectorintent.ReducerIntent{}) {
			t.Fatalf("returned (%#v, %t), want zero intent and false", got, ok)
		}
	})

	t.Run("queues from each incident_routing fact kind", func(t *testing.T) {
		t.Parallel()
		for _, kind := range factsincident.IncidentRoutingFactKinds() {
			lookup := projectorintent.NewFactLookup([]facts.Envelope{
				testEnvelope("pd-fact-1", kind, "pagerduty", "pagerduty", map[string]any{"provider": "pagerduty"}),
			})
			got, ok := BuildIncidentCorrelationReducerIntent(testScopeID, testGenerationID, lookup)
			if !ok {
				t.Fatalf("kind %q: ok = false, want true", kind)
			}
			if got.FactID != "pd-fact-1" || got.Domain != reducer.DomainIncidentRepositoryCorrelation {
				t.Fatalf("kind %q: got %#v", kind, got)
			}
		}
	})

	t.Run("anchors to earliest fact across families in input order", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			testEnvelope("pd-first", factsincident.IncidentRoutingObservedPagerDutyServiceFactKind, "pagerduty", "pagerduty", nil),
			testEnvelope("tf-second", cloud.TerraformStateResourceFactKind, "terraform_state", "terraform_state", map[string]any{
				"address": "pagerduty_service.checkout",
				"type":    "pagerduty_service",
			}),
		})
		got, ok := BuildIncidentCorrelationReducerIntent(testScopeID, testGenerationID, lookup)
		if !ok {
			t.Fatal("ok = false, want true")
		}
		if got.FactID != "pd-first" {
			t.Fatalf("FactID = %q, want pd-first", got.FactID)
		}
	})

	t.Run("queues from provider alone when resource type is absent", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			testEnvelope("tf-pd-provider-only", cloud.TerraformStateResourceFactKind, "terraform_state", "terraform_state", map[string]any{
				"address":  "pagerduty_service.checkout",
				"provider": `provider["registry.terraform.io/pagerduty/pagerduty"]`,
			}),
		})
		got, ok := BuildIncidentCorrelationReducerIntent(testScopeID, testGenerationID, lookup)
		if !ok || got.FactID != "tf-pd-provider-only" {
			t.Fatalf("returned (%#v, %t), want queued from provider match", got, ok)
		}
	})

	t.Run("queues from provider when resource type is not pagerduty", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			testEnvelope("tf-mixed", cloud.TerraformStateResourceFactKind, "terraform_state", "terraform_state", map[string]any{
				"address":  "pagerduty_service.checkout",
				"type":     "aws_s3_bucket",
				"provider": `provider["registry.terraform.io/pagerduty/pagerduty"]`,
			}),
		})
		if _, ok := BuildIncidentCorrelationReducerIntent(testScopeID, testGenerationID, lookup); !ok {
			t.Fatal("ok = false, want true via provider fallback")
		}
	})

	t.Run("matches pagerduty resource type case-insensitively with padding", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			testEnvelope("tf-pd-case", cloud.TerraformStateResourceFactKind, "terraform_state", "terraform_state", map[string]any{
				"address":  "pagerduty_service.checkout",
				"type":     " PagerDuty_Service ",
				"provider": `provider["registry.terraform.io/hashicorp/aws"]`,
			}),
		})
		if _, ok := BuildIncidentCorrelationReducerIntent(testScopeID, testGenerationID, lookup); !ok {
			t.Fatal("ok = false, want true via normalized resource type prefix")
		}
	})

	t.Run("does not queue when pagerduty lacks the underscore prefix boundary", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			testEnvelope("tf-pdfoo", cloud.TerraformStateResourceFactKind, "terraform_state", "terraform_state", map[string]any{
				"address":  "pagerdutyfoo.checkout",
				"type":     "pagerdutyfoo",
				"provider": `provider["registry.terraform.io/hashicorp/aws"]`,
			}),
		})
		got, ok := BuildIncidentCorrelationReducerIntent(testScopeID, testGenerationID, lookup)
		if ok || !reflect.DeepEqual(got, projectorintent.ReducerIntent{}) {
			t.Fatalf("returned (%#v, %t), want zero intent and false", got, ok)
		}
	})

	t.Run("does not queue from undecodable terraform_state_resource", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			testEnvelope("tf-bad", cloud.TerraformStateResourceFactKind, "terraform_state", "terraform_state", map[string]any{
				"type": 12345,
			}),
		})
		got, ok := BuildIncidentCorrelationReducerIntent(testScopeID, testGenerationID, lookup)
		if ok || !reflect.DeepEqual(got, projectorintent.ReducerIntent{}) {
			t.Fatalf("returned (%#v, %t), want zero intent and false", got, ok)
		}
	})

	t.Run("does not queue for unrelated facts", func(t *testing.T) {
		t.Parallel()
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			testEnvelope("aws-1", cloud.AWSResourceFactKind, "aws", "aws_cloud", nil),
		})
		got, ok := BuildIncidentCorrelationReducerIntent(testScopeID, testGenerationID, lookup)
		if ok || !reflect.DeepEqual(got, projectorintent.ReducerIntent{}) {
			t.Fatalf("returned (%#v, %t), want zero intent and false", got, ok)
		}
	})
}
