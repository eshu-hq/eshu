// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"slices"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// fakeFindingGraph serves canned linked-finding rows (respecting
// allowed_scope_ids when present) and records the query it was asked to run.
type fakeFindingGraph struct {
	calls  int
	cypher string
	params map[string]any
	rows   []map[string]any
}

func (f *fakeFindingGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	f.calls++
	f.cypher, f.params = cypher, params
	rows := f.rows
	if rows == nil {
		rows = []map[string]any{{
			"finding_uid": "cloud-security-finding:f1", "finding_id": "id1",
			"title": "GuardDuty sample", "severity_label": "HIGH", "source_service": "guardduty",
			"account_id": "123456789012", "region": "us-east-1",
			"finding_type":      "Trojan:EC2/DNSDataExfiltration",
			"resolution_method": "finding_arn_exact", "source_confidence": "exact",
			"_scope_id": "aws:allowed",
		}}
	}
	allowed, hasAllowed := params["allowed_scope_ids"].([]string)
	if !hasAllowed {
		return rows, nil
	}
	var filtered []map[string]any
	for _, row := range rows {
		if slices.Contains(allowed, stringValue(row["_scope_id"])) {
			filtered = append(filtered, row)
		}
	}
	return filtered, nil
}

// TestGraphFindingLinkEnricher proves the enricher anchors on the derived
// incident uid, bounds the read, and decodes the compact ref.
func TestGraphFindingLinkEnricher(t *testing.T) {
	t.Parallel()
	graph := &fakeFindingGraph{}
	got, err := NewGraphFindingLinkEnricher(graph).ForIncident(context.Background(), "P1", querycontract.RepositoryAccessFilter{AllScopes: true})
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
	if strings.Contains(graph.cypher, "allowed_scope_ids") {
		t.Fatalf("unscoped cypher should not filter allowed_scope_ids:\n%s", graph.cypher)
	}
}

// TestGraphFindingLinkEnricherScopedIsolation proves scoped tokens push
// allowed_scope_ids onto f:CloudSecurityFinding, exclude unauthorized findings,
// and short-circuit with zero graph reads on empty scoped grants.
func TestGraphFindingLinkEnricherScopedIsolation(t *testing.T) {
	t.Parallel()
	rows := []map[string]any{
		{
			"finding_uid": "cloud-security-finding:allowed", "finding_id": "id-ok",
			"title": "Allowed finding", "severity_label": "HIGH", "source_service": "guardduty",
			"account_id": "111111111111", "region": "us-east-1",
			"finding_type":      "Trojan:EC2/DNSDataExfiltration",
			"resolution_method": "finding_arn_exact", "source_confidence": "exact",
			"_scope_id": "aws:allowed",
		},
		{
			"finding_uid": "cloud-security-finding:forbidden", "finding_id": "id-secret",
			"title": "Secret finding", "severity_label": "CRITICAL", "source_service": "guardduty",
			"account_id": "999999999999", "region": "us-east-1",
			"finding_type":      "Backdoor:EC2/C&CActivity.B",
			"resolution_method": "finding_arn_exact", "source_confidence": "exact",
			"_scope_id": "aws:other",
		},
	}

	// Empty scoped grant short-circuits with zero graph calls.
	emptyGraph := &fakeFindingGraph{rows: rows}
	emptyAccess := querycontract.RepositoryAccessFilter{}
	gotEmpty, err := NewGraphFindingLinkEnricher(emptyGraph).ForIncident(context.Background(), "P1", emptyAccess)
	if err != nil || gotEmpty != nil || emptyGraph.calls != 0 {
		t.Fatalf("empty grant = %v err=%v calls=%d, want nil/nil/0", gotEmpty, err, emptyGraph.calls)
	}

	// Scoped grant filters findings to allowed_scope_ids and excludes aws:other.
	scopedGraph := &fakeFindingGraph{rows: rows}
	scopedAccess := querycontract.RepositoryAccessFilter{AllowedScopeIDs: []string{"pd:svc-1", "aws:allowed"}}
	got, err := NewGraphFindingLinkEnricher(scopedGraph).ForIncident(context.Background(), "P1", scopedAccess)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scopedGraph.cypher, "WHERE (f.scope_id IN $allowed_scope_ids OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))") {
		t.Fatalf("scoped cypher missing finding scope filter:\n%s", scopedGraph.cypher)
	}
	if len(got) != 1 || got[0].FindingUID != "cloud-security-finding:allowed" {
		t.Fatalf("scoped linked findings = %+v, want only cloud-security-finding:allowed", got)
	}
}

type recordingFindingEnricher struct {
	calls int
}

func (r *recordingFindingEnricher) ForIncident(_ context.Context, _ string, _ querycontract.RepositoryAccessFilter) ([]model.IncidentContextLinkedFinding, error) {
	r.calls++
	return nil, nil
}

// TestIncidentHandlerGatesSecurityFindingsOnPagerDutyProvider proves non-
// PagerDuty incidents do not invoke the PagerDuty-keyed SecurityFindings lookup.
func TestIncidentHandlerGatesSecurityFindingsOnPagerDutyProvider(t *testing.T) {
	t.Parallel()
	enricher := &recordingFindingEnricher{}
	h := &IncidentHandler{SecurityFindings: enricher}
	var resp model.IncidentContextResponse
	h.attachIncidentContextEnrichments(
		context.Background(),
		trace.SpanFromContext(context.Background()),
		model.IncidentContextSnapshot{
			Incident: model.IncidentContextIncident{Provider: "opsgenie", ProviderIncidentID: "OG-1"},
		},
		&resp,
	)
	if enricher.calls != 0 {
		t.Fatalf("SecurityFindings called %d times for non-pagerduty provider, want 0", enricher.calls)
	}
}

// TestGraphFindingLinkEnricherNilGraph proves a missing graph reads as no
// linkage instead of an error.
func TestGraphFindingLinkEnricherNilGraph(t *testing.T) {
	t.Parallel()
	got, err := NewGraphFindingLinkEnricher(nil).ForIncident(context.Background(), "P1", querycontract.RepositoryAccessFilter{AllScopes: true})
	if err != nil || got != nil {
		t.Fatalf("linked = %v err = %v, want nil", got, err)
	}
}
