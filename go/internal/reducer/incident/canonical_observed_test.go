// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"testing"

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
