// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"strings"
	"testing"
)

// fakeFindingGraph serves one canned linked-finding row and records the
// query it was asked to run.
type fakeFindingGraph struct {
	cypher string
	params map[string]any
}

// Run records the call and returns the canned row.
func (f *fakeFindingGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	f.cypher, f.params = cypher, params
	return []map[string]any{{
		"finding_uid": "cloud-security-finding:f1", "finding_id": "id1",
		"title": "GuardDuty sample", "severity_label": "HIGH", "source_service": "guardduty",
		"account_id": "123456789012", "region": "us-east-1",
		"finding_type":      "Trojan:EC2/DNSDataExfiltration",
		"resolution_method": "finding_arn_exact", "source_confidence": "exact",
	}}, nil
}

// TestGraphFindingLinkEnricher proves the enricher anchors on the derived
// incident uid, bounds the read, and decodes the compact ref.
func TestGraphFindingLinkEnricher(t *testing.T) {
	t.Parallel()
	graph := &fakeFindingGraph{}
	got, err := NewGraphFindingLinkEnricher(graph).ForIncident(context.Background(), "P1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].FindingUID != "cloud-security-finding:f1" || got[0].ResolutionMethod != "finding_arn_exact" {
		t.Fatalf("linked = %+v, want the canned finding", got)
	}
	if graph.params["incident_uid"] != pagerdutyIncidentUID("P1") || graph.params["limit"] != maxLinkedFindingsPerIncident {
		t.Fatalf("params = %v, want derived incident uid and the bound", graph.params)
	}
	if !strings.Contains(graph.cypher, "TRIGGERED_BY_FINDING") || !strings.Contains(graph.cypher, "LIMIT $limit") {
		t.Fatalf("cypher = %s, want bounded TRIGGERED_BY_FINDING read", graph.cypher)
	}
}

// TestGraphFindingLinkEnricherNilGraph proves a missing graph reads as no
// linkage instead of an error.
func TestGraphFindingLinkEnricherNilGraph(t *testing.T) {
	t.Parallel()
	got, err := NewGraphFindingLinkEnricher(nil).ForIncident(context.Background(), "P1")
	if err != nil || got != nil {
		t.Fatalf("linked = %v err = %v, want nil", got, err)
	}
}
