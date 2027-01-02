// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"errors"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
)

func TestExtractPagerDutyTopologyRowsAcceptsCanonicalObservedKinds(t *testing.T) {
	t.Parallel()

	svc := pdServiceEnvelope()
	svc.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
	svc.FactID = "f-canon-svc"

	pol := pdPolicyEnvelope()
	pol.FactKind = factsincident.IncidentRoutingObservedEscalationPolicyFactKind
	pol.FactID = "f-canon-pol"

	sched := pdScheduleEnvelope()
	sched.FactKind = factsincident.IncidentRoutingObservedScheduleFactKind
	sched.FactID = "f-canon-sched"

	dep := pdEnvelope("f-canon-dep", factsincident.IncidentRoutingObservedServiceDependencyFactKind, map[string]any{
		"provider":              "pagerduty",
		"dependency_id":         "DEP1",
		"dependent_service_id":  "P123",
		"supporting_service_id": "P123",
	})

	nodes, edges, _, quarantined, err := ExtractPagerDutyTopologyRows(
		nil,
		[]facts.Envelope{svc, pol, sched, dep, pdIncidentEnvelope()},
	)
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows() error = %v", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %d, want 0", len(quarantined))
	}
	if got := len(pdFindNodes(nodes, topologyLabelPagerDutyService)); got != 1 {
		t.Fatalf("service nodes = %d, want 1", got)
	}
	if got := len(pdFindNodes(nodes, topologyLabelEscalationPolicy)); got != 1 {
		t.Fatalf("escalation policy nodes = %d, want 1", got)
	}
	if got := len(pdFindNodes(nodes, topologyLabelOnCallSchedule)); got != 1 {
		t.Fatalf("schedule nodes = %d, want 1", got)
	}
	if got := len(pdFindEdges(edges, "ESCALATES_VIA")); got != 1 {
		t.Fatalf("ESCALATES_VIA edges = %d, want 1", got)
	}
	if got := len(pdFindEdges(edges, "ROUTES_TO_SCHEDULE")); got != 1 {
		t.Fatalf("ROUTES_TO_SCHEDULE edges = %d, want 1", got)
	}
	if got := len(pdFindEdges(edges, "DEPENDS_ON_SERVICE")); got != 1 {
		t.Fatalf("DEPENDS_ON_SERVICE edges = %d, want 1", got)
	}
}

func TestBuildIncidentRoutingEvidenceInputsDualEmissionConvergesWithoutFalseAmbiguity(t *testing.T) {
	t.Parallel()

	legacy := pdServiceEnvelope()
	canonical := pdServiceEnvelope()
	canonical.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
	canonical.FactID = "f-canon-svc"

	inputs, quarantined, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
		Facts: []facts.Envelope{pdIncidentEnvelope(), legacy, canonical},
	})
	if err != nil {
		t.Fatalf("buildIncidentRoutingEvidenceInputs() error = %v", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %d, want 0", len(quarantined))
	}
	if len(inputs) != 1 {
		t.Fatalf("len(inputs) = %d, want 1", len(inputs))
	}
	if got := len(inputs[0].Observed); got != 1 {
		t.Fatalf("len(inputs[0].Observed) = %d, want 1 (dual-emitted legacy+canonical mirrors must converge)", got)
	}
	rows, _ := ExtractIncidentRoutingEvidenceRows(inputs[0])
	if len(rows) != 1 {
		t.Fatalf("ExtractIncidentRoutingEvidenceRows() rows = %d, want 1 exact live-only row", len(rows))
	}
}

func TestExtractPagerDutyTopologyRowsCanonicalUnsupportedMajorAttributesCanonicalKind(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		factKind string
		env      func() facts.Envelope
	}{
		{
			name:     "observed_service",
			factKind: factsincident.IncidentRoutingObservedServiceFactKind,
			env:      pdServiceEnvelope,
		},
		{
			name:     "observed_escalation_policy",
			factKind: factsincident.IncidentRoutingObservedEscalationPolicyFactKind,
			env:      pdPolicyEnvelope,
		},
		{
			name:     "observed_schedule",
			factKind: factsincident.IncidentRoutingObservedScheduleFactKind,
			env:      pdScheduleEnvelope,
		},
		{
			name:     "observed_service_dependency",
			factKind: factsincident.IncidentRoutingObservedServiceDependencyFactKind,
			env: func() facts.Envelope {
				return pdEnvelope("f-canon-dep-v2", factsincident.IncidentRoutingObservedServiceDependencyFactKind, map[string]any{
					"provider":              "pagerduty",
					"dependency_id":         "DEP1",
					"dependent_service_id":  "P123",
					"supporting_service_id": "P123",
				})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := tc.env()
			env.FactKind = tc.factKind
			env.SchemaVersion = "2.0.0"

			_, _, _, _, err := ExtractPagerDutyTopologyRows(nil, []facts.Envelope{env})
			if !errors.Is(err, factschema.ErrUnsupportedSchemaMajor) {
				t.Fatalf("ExtractPagerDutyTopologyRows() err = %v, want ErrUnsupportedSchemaMajor", err)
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

func TestBuildIncidentRoutingEvidenceInputsCanonicalOnlyAndDecodeFailures(t *testing.T) {
	t.Parallel()

	t.Run("canonical_only_valid", func(t *testing.T) {
		t.Parallel()

		canonical := pdServiceEnvelope()
		canonical.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
		canonical.FactID = "f-canon-only"

		inputs, quarantined, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), canonical},
		})
		if err != nil {
			t.Fatalf("buildIncidentRoutingEvidenceInputs() error = %v", err)
		}
		if len(quarantined) != 0 {
			t.Fatalf("quarantined = %d, want 0", len(quarantined))
		}
		if len(inputs) != 1 || len(inputs[0].Observed) != 1 {
			t.Fatalf("inputs = %+v, want 1 incident with 1 observed service", inputs)
		}
	})

	t.Run("canonical_malformed_quarantined", func(t *testing.T) {
		t.Parallel()

		malformed := pdEnvelope("f-canon-bad", factsincident.IncidentRoutingObservedServiceFactKind, map[string]any{
			"provider": "pagerduty",
		})
		inputs, quarantined, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), malformed},
		})
		if err != nil {
			t.Fatalf("buildIncidentRoutingEvidenceInputs() error = %v", err)
		}
		if len(quarantined) != 1 || quarantined[0].FactID != "f-canon-bad" {
			t.Fatalf("quarantined = %+v, want 1 entry for f-canon-bad", quarantined)
		}
		if len(inputs) != 1 || len(inputs[0].Observed) != 0 {
			t.Fatalf("inputs = %+v, want 1 incident with 0 observed services", inputs)
		}
	})

	t.Run("canonical_unsupported_major_fatal", func(t *testing.T) {
		t.Parallel()

		v2 := pdServiceEnvelope()
		v2.FactKind = factsincident.IncidentRoutingObservedServiceFactKind
		v2.FactID = "f-canon-v2"
		v2.SchemaVersion = "2.0.0"

		_, _, err := buildIncidentRoutingEvidenceInputs(IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdIncidentEnvelope(), v2},
		})
		if !errors.Is(err, factschema.ErrUnsupportedSchemaMajor) {
			t.Fatalf("buildIncidentRoutingEvidenceInputs() err = %v, want ErrUnsupportedSchemaMajor", err)
		}
		var decErr *factschema.DecodeError
		if !errors.As(err, &decErr) {
			t.Fatalf("err %T does not unwrap to *factschema.DecodeError", err)
		}
		if decErr.FactKind != factsincident.IncidentRoutingObservedServiceFactKind {
			t.Fatalf("DecodeError.FactKind = %q, want %q", decErr.FactKind, factsincident.IncidentRoutingObservedServiceFactKind)
		}
	})
}
