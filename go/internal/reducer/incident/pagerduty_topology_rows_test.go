// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
)

func pdEnvelope(id, kind string, payload map[string]any) facts.Envelope {
	return facts.Envelope{FactID: id, FactKind: kind, SchemaVersion: "1.0.0", Payload: payload}
}

func pdFindNodes(nodes []map[string]any, label string) []map[string]any {
	var out []map[string]any
	for _, node := range nodes {
		if node["label"] == label {
			out = append(out, node)
		}
	}
	return out
}

func pdFindEdges(edges []map[string]any, relType string) []map[string]any {
	var out []map[string]any
	for _, edge := range edges {
		if edge["relationship_type"] == relType {
			out = append(out, edge)
		}
	}
	return out
}

func pdServiceEnvelope() facts.Envelope {
	return pdEnvelope("f-svc", factsincident.IncidentRoutingObservedPagerDutyServiceFactKind, map[string]any{
		"provider":               "pagerduty",
		"source_class":           "observed",
		"source_kind":            "pagerduty",
		"outcome":                "observed",
		"resource_class":         "service",
		"provider_object_id":     "P123",
		"scope_id":               "scope-1",
		"declared_match_state":   "matched",
		"redaction_state":        "sanitized",
		"service_id":             "P123",
		"name":                   "Checkout API",
		"status":                 "active",
		"escalation_policy_id":   "EP9",
		"escalation_policy_name": "Payments Escalation",
	})
}

func pdPolicyEnvelope() facts.Envelope {
	return pdEnvelope("f-pol", factsincident.IncidentRoutingObservedPagerDutyEscalationPolicyFactKind, map[string]any{
		"provider":    "pagerduty",
		"policy_id":   "EP9",
		"name":        "Payments Escalation",
		"service_ids": []any{"P123"},
	})
}

func pdScheduleEnvelope() facts.Envelope {
	return pdEnvelope("f-sched", factsincident.IncidentRoutingObservedPagerDutyScheduleFactKind, map[string]any{
		"provider":              "pagerduty",
		"schedule_id":           "SCH1",
		"name":                  "Payments On-Call",
		"escalation_policy_ids": []any{"EP9"},
		"current_on_calls": []any{
			map[string]any{"user_id": "U1", "user_email": "private@example.com"},
		},
	})
}

func pdIncidentEnvelope() facts.Envelope {
	return pdEnvelope("f-inc", factsincident.IncidentRecordFactKind, map[string]any{
		"provider":             "pagerduty",
		"provider_incident_id": "INC1",
		"title":                "Checkout 5xx spike",
		"status":               "resolved",
		"service_id":           "P123",
		"service_name":         "Checkout API",
		"triggered_by_rule":    "CheckoutHigh5xx",
	})
}

func TestExtractPagerDutyTopologyRowsServicePolicyScheduleIncident(t *testing.T) {
	t.Parallel()

	factsIn := []facts.Envelope{pdServiceEnvelope(), pdPolicyEnvelope(), pdScheduleEnvelope(), pdIncidentEnvelope()}
	nodes, edges, _, _, err := ExtractPagerDutyTopologyRows(nil, factsIn)
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	if got := pdFindNodes(nodes, "PagerDutyService"); len(got) != 1 || got[0]["provider_id"] != "P123" || got[0]["name"] != "Checkout API" {
		t.Fatalf("PagerDutyService nodes = %v", got)
	}
	if got := pdFindNodes(nodes, "EscalationPolicy"); len(got) != 1 {
		t.Fatalf("EscalationPolicy nodes = %v", got)
	}
	if got := pdFindNodes(nodes, "OnCallSchedule"); len(got) != 1 {
		t.Fatalf("OnCallSchedule nodes = %v", got)
	} else {
		// Redaction invariant: on-call contact details never reach a node.
		for key, value := range got[0] {
			if key == "current_on_calls" {
				t.Fatalf("schedule node carries current_on_calls: %v", value)
			}
			if s, ok := value.(string); ok && s == "private@example.com" {
				t.Fatalf("schedule node leaks a private email under key %q", key)
			}
		}
	}
	if got := pdFindEdges(edges, "ESCALATES_VIA"); len(got) != 1 {
		t.Fatalf("ESCALATES_VIA edges = %v", got)
	}
	if got := pdFindEdges(edges, "ROUTES_TO_SCHEDULE"); len(got) != 1 {
		t.Fatalf("ROUTES_TO_SCHEDULE edges = %v", got)
	}
	if got := pdFindEdges(edges, "AFFECTS_SERVICE"); len(got) != 1 {
		t.Fatalf("AFFECTS_SERVICE edges = %v", got)
	}
	pages := pdFindEdges(edges, "PAGES_SERVICE")
	if len(pages) != 1 || pages[0]["source_key"] != "CheckoutHigh5xx" || pages[0]["target_key"] != "P123" || pages[0]["source_match_kind"] != "name" {
		t.Fatalf("PAGES_SERVICE must join exact rule name to exact service id: %v", pages)
	}
	triggered := pdFindEdges(edges, "TRIGGERED_BY_RULE")
	if len(triggered) != 1 || triggered[0]["target_key"] != "CheckoutHigh5xx" {
		t.Fatalf("TRIGGERED_BY_RULE edges = %v", triggered)
	}
}

func TestExtractPagerDutyTopologyRowsDependency(t *testing.T) {
	t.Parallel()

	dep := pdEnvelope("f-dep", factsincident.IncidentRoutingObservedPagerDutyServiceDependencyFactKind, map[string]any{
		"provider":              "pagerduty",
		"dependency_id":         "DEP1",
		"dependent_service_id":  "P123",
		"supporting_service_id": "P999",
	})
	supporting := pdServiceEnvelope()
	supporting.FactID = "f-svc-2"
	supporting.Payload["service_id"] = "P999"
	supporting.Payload["provider_object_id"] = "P999"
	supporting.Payload["name"] = "Payments DB"

	_, edges, _, _, err := ExtractPagerDutyTopologyRows(nil, []facts.Envelope{pdServiceEnvelope(), supporting, dep})
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	if got := pdFindEdges(edges, "DEPENDS_ON_SERVICE"); len(got) != 1 {
		t.Fatalf("DEPENDS_ON_SERVICE edges = %v", got)
	}

	// Without the supporting service node in the generation, the edge
	// fails closed instead of fabricating the supporting service.
	_, edges, _, _, err = ExtractPagerDutyTopologyRows(nil, []facts.Envelope{pdServiceEnvelope(), dep})
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	if got := pdFindEdges(edges, "DEPENDS_ON_SERVICE"); len(got) != 0 {
		t.Fatalf("dependency to absent service must fail closed, got %v", got)
	}
}

func TestExtractPagerDutyTopologyRowsConflictingServiceNameAmbiguous(t *testing.T) {
	t.Parallel()

	second := pdServiceEnvelope()
	second.FactID = "f-svc-b"
	second.Payload["name"] = "Renamed API"
	nodes, _, tally, _, err := ExtractPagerDutyTopologyRows(nil, []facts.Envelope{pdServiceEnvelope(), second})
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	if got := pdFindNodes(nodes, "PagerDutyService"); len(got) != 0 {
		t.Fatalf("conflicting service identity must drop the node, got %v", got)
	}
	if tally.ambiguous == 0 {
		t.Fatal("conflict must be counted ambiguous")
	}
}

func TestExtractPagerDutyTopologyRowsOwnedByRepoFromExactConvergence(t *testing.T) {
	t.Parallel()

	inputs := []IncidentRoutingEvidenceInput{{
		Incident: IncidentRoutingIncident{
			Provider: "pagerduty", ProviderIncidentID: "INC1",
			ServiceID: "P123", ServiceName: "Checkout API", EvidenceFactID: "f-inc",
		},
		Declared: []IncidentRoutingDeclaredEvidence{{
			EntityID: "decl-1", RepoID: "repo-checkout", ServiceName: "Checkout API",
			ServiceNameResolution: "literal", Outcome: "exact",
		}},
		Applied: []IncidentRoutingAppliedEvidence{{
			FactID: "f-applied", ProviderObjectID: "P123", Outcome: "exact",
		}},
		Observed: []IncidentRoutingObservedEvidence{{
			FactID: "f-obs", ServiceID: "P123", ProviderObjectID: "P123", Outcome: "exact",
		}},
	}}
	_, edges, _, _, err := ExtractPagerDutyTopologyRows(inputs, []facts.Envelope{pdServiceEnvelope()})
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	owned := pdFindEdges(edges, "OWNED_BY_REPO")
	if len(owned) != 1 || owned[0]["target_key"] != "repo-checkout" {
		t.Fatalf("OWNED_BY_REPO edges = %v", owned)
	}
	supports := pdFindEdges(edges, "SUPPORTS_WORKLOAD")
	if len(supports) != 1 || supports[0]["target_key"] != "Checkout API" || supports[0]["repo_id"] != "repo-checkout" {
		t.Fatalf("SUPPORTS_WORKLOAD must key on exact name inside the owning repo: %v", supports)
	}
}

func TestExtractPagerDutyTopologyRowsNoConvergenceNoRepoBridge(t *testing.T) {
	t.Parallel()

	// Declared evidence alone (no applied/observed convergence) must not
	// produce a repository bridge.
	inputs := []IncidentRoutingEvidenceInput{{
		Incident: IncidentRoutingIncident{Provider: "pagerduty", ProviderIncidentID: "INC1", ServiceID: "P123", ServiceName: "Checkout API"},
		Declared: []IncidentRoutingDeclaredEvidence{{
			EntityID: "decl-1", RepoID: "repo-checkout", ServiceName: "Checkout API", ServiceNameResolution: "literal",
		}},
	}}
	_, edges, _, _, err := ExtractPagerDutyTopologyRows(inputs, []facts.Envelope{pdServiceEnvelope()})
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	if got := pdFindEdges(edges, "OWNED_BY_REPO"); len(got) != 0 {
		t.Fatalf("declared-only evidence must not bridge to a repository: %v", got)
	}
}

// TestExtractPagerDutyTopologyRowsConflictingBridgeKeysFailClosed is the
// re-review P1 regression: single-valued bridge keys that live only on
// edges (escalation_policy_id, triggered_by_rule) must fail closed when two
// facts for one service/incident disagree, not bridge to both targets.
func TestExtractPagerDutyTopologyRowsConflictingBridgeKeysFailClosed(t *testing.T) {
	t.Parallel()

	other := pdServiceEnvelope()
	other.FactID = "f-svc-2"
	other.Payload = clonePayload(other.Payload)
	other.Payload["escalation_policy_id"] = "EP-OTHER"
	_, edges, tally, _, err := ExtractPagerDutyTopologyRows(nil, []facts.Envelope{pdServiceEnvelope(), other, pdPolicyEnvelope()})
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	if got := pdFindEdges(edges, "ESCALATES_VIA"); len(got) != 0 {
		t.Fatalf("conflicting escalation_policy_id must emit no ESCALATES_VIA, got %v", got)
	}
	if tally.ambiguous == 0 {
		t.Fatal("conflicting bridge keys must be counted ambiguous")
	}

	incidentA := pdIncidentEnvelope()
	incidentB := pdIncidentEnvelope()
	incidentB.FactID = "f-inc-2"
	incidentB.Payload = clonePayload(incidentB.Payload)
	incidentB.Payload["triggered_by_rule"] = "BillingHighLatency"
	_, edges, tally, _, err = ExtractPagerDutyTopologyRows(nil, []facts.Envelope{incidentA, incidentB})
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	if got := pdFindEdges(edges, "TRIGGERED_BY_RULE"); len(got) != 0 {
		t.Fatalf("conflicting triggered_by_rule must emit no TRIGGERED_BY_RULE, got %v", got)
	}
	if got := pdFindEdges(edges, "PAGES_SERVICE"); len(got) != 0 {
		t.Fatalf("conflicting triggered_by_rule must emit no PAGES_SERVICE, got %v", got)
	}
	if tally.ambiguous == 0 {
		t.Fatal("conflicting incident bridge keys must be counted ambiguous")
	}
}

// TestExtractPagerDutyTopologyRowsCleanIncidentSupportsPagesService proves
// an ambiguous incident does not erase a PAGES_SERVICE pair that another
// clean incident supports with the same exact rule and service.
func TestExtractPagerDutyTopologyRowsCleanIncidentSupportsPagesService(t *testing.T) {
	t.Parallel()

	ambiguousB := pdIncidentEnvelope()
	ambiguousB.FactID = "f-inc-ambiguous-b"
	ambiguousB.Payload = clonePayload(ambiguousB.Payload)
	ambiguousB.Payload["triggered_by_rule"] = "BillingHighLatency"

	clean := pdIncidentEnvelope()
	clean.FactID = "f-inc-clean"
	clean.Payload = clonePayload(clean.Payload)
	clean.Payload["provider_incident_id"] = "INC2"

	_, edges, _, _, err := ExtractPagerDutyTopologyRows(nil, []facts.Envelope{
		pdServiceEnvelope(), pdIncidentEnvelope(), ambiguousB, clean,
	})
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	got := pdFindEdges(edges, "PAGES_SERVICE")
	if len(got) != 1 || got[0]["source_key"] != "CheckoutHigh5xx" || got[0]["target_key"] != "P123" {
		t.Fatalf("clean incident must preserve its PAGES_SERVICE pair, got %v", got)
	}
}

// TestExtractPagerDutyTopologyRowsDroppedIncidentEmitsNoPagesService is
// the round-3 P1 regression: when an incident node drops for an identity
// conflict, its derived PAGES_SERVICE edge must drop with it, including in
// blank-first fact order.
func TestExtractPagerDutyTopologyRowsDroppedIncidentEmitsNoPagesService(t *testing.T) {
	t.Parallel()

	withService := func(id, serviceID string) facts.Envelope {
		env := pdIncidentEnvelope()
		env.FactID = id
		env.Payload = clonePayload(env.Payload)
		env.Payload["service_id"] = serviceID
		return env
	}
	for _, tc := range []struct {
		name  string
		facts []facts.Envelope
	}{
		{"service conflict", []facts.Envelope{pdServiceEnvelope(), withService("f-inc-a", "P123"), withService("f-inc-b", "P999")}},
		{"blank first", []facts.Envelope{pdServiceEnvelope(), withService("f-inc-blank", ""), withService("f-inc-a", "P123"), withService("f-inc-b", "P999")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			nodes, edges, _, _, err := ExtractPagerDutyTopologyRows(nil, tc.facts)
			if err != nil {
				t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
			}
			if got := pdFindNodes(nodes, "Incident"); len(got) != 0 {
				t.Fatalf("conflicting incident facts must drop the node, got %v", got)
			}
			if got := pdFindEdges(edges, "PAGES_SERVICE"); len(got) != 0 {
				t.Fatalf("dropped incident must emit no PAGES_SERVICE, got %v", got)
			}
			if got := pdFindEdges(edges, "TRIGGERED_BY_RULE"); len(got) != 0 {
				t.Fatalf("dropped incident must emit no TRIGGERED_BY_RULE, got %v", got)
			}
			if got := pdFindEdges(edges, "AFFECTS_SERVICE"); len(got) != 0 {
				t.Fatalf("dropped incident must emit no AFFECTS_SERVICE, got %v", got)
			}
		})
	}
}

// TestExtractPagerDutyTopologyRowsUrgencyOnlyDifferenceConverges covers
// the round-3 P2: urgency is volatile state beside severity/status, so two
// facts for one incident that differ only in urgency keep the node.
func TestExtractPagerDutyTopologyRowsUrgencyOnlyDifferenceConverges(t *testing.T) {
	t.Parallel()

	high := pdIncidentEnvelope()
	high.Payload = clonePayload(high.Payload)
	high.Payload["urgency"] = "high"
	low := pdIncidentEnvelope()
	low.FactID = "f-inc-low"
	low.Payload = clonePayload(low.Payload)
	low.Payload["urgency"] = "low"
	nodes, edges, _, _, err := ExtractPagerDutyTopologyRows(nil, []facts.Envelope{pdServiceEnvelope(), high, low})
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	if got := pdFindNodes(nodes, "Incident"); len(got) != 1 {
		t.Fatalf("urgency-only difference must keep one Incident node, got %v", got)
	}
	if got := pdFindEdges(edges, "PAGES_SERVICE"); len(got) != 1 {
		t.Fatalf("urgency-only difference must keep one PAGES_SERVICE, got %v", got)
	}
}

// TestExtractPagerDutyTopologyRowsAmbiguousOwnerSuppressesSupports covers
// the paired repo-scoped bridge: when one service has two converged owning
// repositories, neither OWNED_BY_REPO nor its repo-scoped
// SUPPORTS_WORKLOAD edges may ship.
func TestExtractPagerDutyTopologyRowsAmbiguousOwnerSuppressesSupports(t *testing.T) {
	t.Parallel()

	input := func(repoID, entityID string) IncidentRoutingEvidenceInput {
		return IncidentRoutingEvidenceInput{
			Incident: IncidentRoutingIncident{
				Provider: "pagerduty", ProviderIncidentID: "INC1",
				ServiceID: "P123", ServiceName: "Checkout API", EvidenceFactID: "f-inc",
			},
			Declared: []IncidentRoutingDeclaredEvidence{{
				EntityID: entityID, RepoID: repoID, ServiceName: "Checkout API",
				ServiceNameResolution: "literal", Outcome: "exact",
			}},
			Applied: []IncidentRoutingAppliedEvidence{{
				FactID: "f-applied-" + entityID, ProviderObjectID: "P123", Outcome: "exact",
			}},
			Observed: []IncidentRoutingObservedEvidence{{
				FactID: "f-obs-" + entityID, ServiceID: "P123", ProviderObjectID: "P123", Outcome: "exact",
			}},
		}
	}
	_, edges, _, _, err := ExtractPagerDutyTopologyRows(
		[]IncidentRoutingEvidenceInput{input("repo-checkout", "decl-1"), input("repo-billing", "decl-2")},
		[]facts.Envelope{pdServiceEnvelope()},
	)
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	if got := pdFindEdges(edges, "OWNED_BY_REPO"); len(got) != 0 {
		t.Fatalf("ambiguous owner must emit no OWNED_BY_REPO, got %v", got)
	}
	if got := pdFindEdges(edges, "SUPPORTS_WORKLOAD"); len(got) != 0 {
		t.Fatalf("ambiguous owner must emit no SUPPORTS_WORKLOAD, got %v", got)
	}
}

func clonePayload(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
