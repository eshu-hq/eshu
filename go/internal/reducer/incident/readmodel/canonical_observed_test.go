// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
)

func TestProjectorAcceptsVendorNeutralIncidentRoutingObservedKinds(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writer := &recordingWriter{}
	projector := NewProjector(writer, nil)

	res, err := projector.Project(context.Background(), Request{
		ScopeID:           "incident_routing:opsgenie:prod",
		GenerationID:      "gen-canon-1",
		ReconcileComplete: true,
		Envelopes: []facts.Envelope{
			{
				FactID: "f-svc", FactKind: factsincident.IncidentRoutingObservedServiceFactKind,
				SchemaVersion: "1.0.0", FencingToken: 7, ObservedAt: now,
				Payload: map[string]any{
					"provider": "opsgenie", "source_class": "observed", "source_kind": "opsgenie_api",
					"outcome": "observed", "resource_class": "service", "provider_object_id": "OSVC1",
					"scope_id": "incident_routing:opsgenie:prod", "declared_match_state": "matched",
					"redaction_state": "redacted", "service_id": "OSVC1", "name": "Checkout API",
				},
			},
			{
				FactID: "f-int", FactKind: factsincident.IncidentRoutingObservedIntegrationFactKind,
				SchemaVersion: "1.0.0", FencingToken: 7, ObservedAt: now,
				Payload: map[string]any{
					"provider": "opsgenie", "source_class": "observed", "source_kind": "opsgenie_api",
					"outcome": "observed", "resource_class": "service_integration", "provider_object_id": "OINT1",
					"scope_id": "incident_routing:opsgenie:prod", "declared_match_state": "matched",
					"redaction_state": "redacted", "integration_id": "OINT1",
					"service_reference": "OSVC1", "name": "Datadog",
				},
			},
			{
				FactID: "f-ep", FactKind: factsincident.IncidentRoutingObservedEscalationPolicyFactKind,
				SchemaVersion: "1.0.0", FencingToken: 7, ObservedAt: now,
				Payload: map[string]any{
					"provider": "opsgenie", "policy_id": "OEP1", "name": "Payments Escalation",
				},
			},
			{
				FactID: "f-sched", FactKind: factsincident.IncidentRoutingObservedScheduleFactKind,
				SchemaVersion: "1.0.0", FencingToken: 7, ObservedAt: now,
				Payload: map[string]any{
					"provider": "opsgenie", "schedule_id": "OSCH1", "name": "Payments On-Call", "time_zone": "UTC",
				},
			},
			{
				FactID: "f-dep", FactKind: factsincident.IncidentRoutingObservedServiceDependencyFactKind,
				SchemaVersion: "1.0.0", FencingToken: 7, ObservedAt: now,
				Payload: map[string]any{
					"provider": "opsgenie", "dependency_id": "ODEP1",
					"dependent_service_id": "OBIZ1", "supporting_service_id": "OSVC1",
					"dependency_type": "business_service_dependency",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if len(res.Quarantined) != 0 {
		t.Fatalf("Quarantined = %+v, want none", res.Quarantined)
	}
	if !res.Complete {
		t.Fatal("Complete = false, want true")
	}
	if res.EntitiesBuilt != 5 {
		t.Fatalf("EntitiesBuilt = %d, want 5", res.EntitiesBuilt)
	}
}

func TestProjectorCanonicalObservedUnsupportedMajorAttributesCanonicalKind(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		factKind string
		payload  map[string]any
	}{
		{
			name:     "observed_service",
			factKind: factsincident.IncidentRoutingObservedServiceFactKind,
			payload:  map[string]any{"provider": "opsgenie", "service_id": "OSVC1"},
		},
		{
			name:     "observed_integration",
			factKind: factsincident.IncidentRoutingObservedIntegrationFactKind,
			payload:  map[string]any{"provider": "opsgenie", "integration_id": "OINT1"},
		},
		{
			name:     "observed_escalation_policy",
			factKind: factsincident.IncidentRoutingObservedEscalationPolicyFactKind,
			payload:  map[string]any{"provider": "opsgenie", "policy_id": "OEP1"},
		},
		{
			name:     "observed_schedule",
			factKind: factsincident.IncidentRoutingObservedScheduleFactKind,
			payload:  map[string]any{"provider": "opsgenie", "schedule_id": "OSCH1"},
		},
		{
			name:     "observed_service_dependency",
			factKind: factsincident.IncidentRoutingObservedServiceDependencyFactKind,
			payload: map[string]any{
				"provider": "opsgenie", "dependency_id": "ODEP1",
				"dependent_service_id": "OBIZ1", "supporting_service_id": "OSVC1",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			writer := &recordingWriter{}
			projector := NewProjector(writer, nil)
			_, err := projector.Project(context.Background(), Request{
				ScopeID:      "incident_routing:opsgenie:prod",
				GenerationID: "gen-canon-v2",
				Envelopes: []facts.Envelope{{
					FactID:        "f-" + tc.name,
					FactKind:      tc.factKind,
					SchemaVersion: "2.0.0",
					FencingToken:  7,
					ObservedAt:    now,
					Payload:       tc.payload,
				}},
			})
			if !errors.Is(err, factschema.ErrUnsupportedSchemaMajor) {
				t.Fatalf("Project() err = %v, want ErrUnsupportedSchemaMajor", err)
			}
			var decErr *factschema.DecodeError
			if !errors.As(err, &decErr) {
				t.Fatalf("err %T does not unwrap to *factschema.DecodeError", err)
			}
			if decErr.FactKind != tc.factKind {
				t.Fatalf("DecodeError.FactKind = %q, want %q", decErr.FactKind, tc.factKind)
			}
		})
	}
}
