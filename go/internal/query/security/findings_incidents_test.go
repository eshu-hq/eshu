// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestParsePagedFilter proves paged accepts only true or false and stays
// unset when absent.
func TestParsePagedFilter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		url     string
		want    *bool
		wantErr bool
	}{
		{url: "/api/v0/security/findings", want: nil},
		{url: "/api/v0/security/findings?paged=true", want: boolPtr(true)},
		{url: "/api/v0/security/findings?paged=false", want: boolPtr(false)},
		{url: "/api/v0/security/findings?paged=yes", wantErr: true},
	} {
		pq, err := parseFindingsQueryParams(httptest.NewRequest("GET", tc.url, nil))
		if tc.wantErr {
			if err == nil {
				t.Fatalf("%s: err = nil, want invalid paged rejected", tc.url)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: err = %v", tc.url, err)
		}
		if (pq.Filters.Paged == nil) != (tc.want == nil) || (tc.want != nil && *pq.Filters.Paged != *tc.want) {
			t.Fatalf("%s: Paged = %v, want %v", tc.url, pq.Filters.Paged, tc.want)
		}
	}
}

// boolPtr returns a pointer to b for table literals.
func boolPtr(b bool) *bool { return &b }

// TestPagedPredicateInFindingsQuery proves both paged values land as
// existence predicates in the list and count queries alike, and when scoped
// restrict Incident nodes to $allowed_scope_ids so unauthorized incidents
// never leak through paged=true|false.
func TestPagedPredicateInFindingsQuery(t *testing.T) {
	t.Parallel()
	unscoped := querycontract.RepositoryAccessFilter{AllScopes: true}
	for _, paged := range []bool{true, false} {
		pq := parsedFindingsQuery{Limit: 10, Filters: SecurityFindingsFilters{Status: "ACTIVE", Paged: &paged}}
		listQuery, _ := buildCloudSecurityFindingsQuery(unscoped, pq)
		countQuery, _ := buildCloudSecurityFindingsCountQuery(unscoped, pq)
		want := pagedPredicate(unscoped, paged)
		if !strings.Contains(listQuery, want) || !strings.Contains(countQuery, want) {
			t.Fatalf("unscoped paged=%v: predicate %q missing from list or count query", paged, want)
		}
		if strings.Contains(want, "allowed_scope_ids") {
			t.Fatalf("unscoped paged=%v should not filter allowed_scope_ids: %s", paged, want)
		}
	}

	scoped := querycontract.RepositoryAccessFilter{AllowedScopeIDs: []string{"aws:acct-1", "pd:svc-1"}}
	for _, paged := range []bool{true, false} {
		pq := parsedFindingsQuery{Limit: 10, Filters: SecurityFindingsFilters{Status: "ACTIVE", Paged: &paged}}
		listQuery, listParams := buildCloudSecurityFindingsQuery(scoped, pq)
		countQuery, countParams := buildCloudSecurityFindingsCountQuery(scoped, pq)
		want := pagedPredicate(scoped, paged)
		if !strings.Contains(want, "i.scope_id IN $allowed_scope_ids") {
			t.Fatalf("scoped paged=%v missing incident scope check: %s", paged, want)
		}
		if !strings.Contains(listQuery, want) || !strings.Contains(countQuery, want) {
			t.Fatalf("scoped paged=%v: predicate %q missing from list or count query", paged, want)
		}
		for label, params := range map[string]map[string]any{"list": listParams, "count": countParams} {
			grants, _ := params["allowed_scope_ids"].([]string)
			if !slices.Contains(grants, "pd:svc-1") || !slices.Contains(grants, "aws:acct-1") {
				t.Fatalf("scoped %s params allowed_scope_ids = %v, want grants", label, params["allowed_scope_ids"])
			}
		}
	}
}

type recordedHydrationCall struct {
	cypher string
	params map[string]any
}

type scopedHydrationRunner struct {
	calls        []recordedHydrationCall
	incidentRows []map[string]any
	serviceRows  []map[string]any
}

func (r *scopedHydrationRunner) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	r.calls = append(r.calls, recordedHydrationCall{cypher: cypher, params: params})
	switch {
	case strings.Contains(cypher, "TRIGGERED_BY_FINDING"):
		allowed, hasAllowed := params["allowed_scope_ids"].([]string)
		var out []map[string]any
		for _, row := range r.incidentRows {
			if hasAllowed && !slices.Contains(allowed, stringValue(row["_scope_id"])) {
				continue
			}
			out = append(out, row)
		}
		return out, nil
	case strings.Contains(cypher, "PagerDutyService"):
		allowed, hasAllowed := params["allowed_scope_ids"].([]string)
		var out []map[string]any
		for _, row := range r.serviceRows {
			if hasAllowed && !slices.Contains(allowed, stringValue(row["_scope_id"])) {
				continue
			}
			out = append(out, row)
		}
		return out, nil
	default:
		return nil, nil
	}
}

func (r *scopedHydrationRunner) RunSingle(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return nil, nil
}

// TestHydrateFindingPageEnforcesScopedTokenIsolation proves scoped callers
// push i.scope_id IN $allowed_scope_ids and svc.scope_id IN $allowed_scope_ids
// into incident and PagerDuty service hydration, preventing unauthorized
// incidents from leaking into paged, incident_count, or linked_incidents.
func TestHydrateFindingPageEnforcesScopedTokenIsolation(t *testing.T) {
	t.Parallel()
	runner := &scopedHydrationRunner{
		incidentRows: []map[string]any{
			{
				"finding_uid": "f1", "incident_uid": "inc-allowed", "incident_key": "P1",
				"title": "Allowed incident", "status": "triggered", "service_id": "S1",
				"resolution_method": "finding_arn_exact", "source_confidence": "exact",
				"_scope_id": "pd:allowed",
			},
			{
				"finding_uid": "f1", "incident_uid": "inc-forbidden", "incident_key": "P2",
				"title": "Secret incident", "status": "triggered", "service_id": "S2",
				"resolution_method": "finding_arn_exact", "source_confidence": "exact",
				"_scope_id": "pd:other",
			},
		},
		serviceRows: []map[string]any{
			{"service_id": "S1", "service_name": "Allowed Service", "_scope_id": "pd:allowed"},
			{"service_id": "S2", "service_name": "Secret Service", "_scope_id": "pd:other"},
		},
	}
	h := &Handler{Neo4j: runner}
	access := querycontract.RepositoryAccessFilter{AllowedScopeIDs: []string{"aws:acct-1", "pd:allowed"}}
	rows := []map[string]any{{"uid": "f1"}}

	if err := h.hydrateFindingPage(context.Background(), access, true, rows, []string{"f1"}); err != nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 3 {
		t.Fatalf("hydration calls = %d, want 3 (AFFECTS, incidents, service names)", len(runner.calls))
	}
	if !strings.Contains(runner.calls[1].cypher, "WHERE i.scope_id IN $allowed_scope_ids") {
		t.Fatalf("scoped incident hydration missing scope filter:\n%s", runner.calls[1].cypher)
	}
	if !strings.Contains(runner.calls[2].cypher, "WHERE svc.scope_id IN $allowed_scope_ids") {
		t.Fatalf("scoped service hydration missing scope filter:\n%s", runner.calls[2].cypher)
	}
	item := decodeCloudSecurityFindingRow(rows[0])
	if !item.Paged || item.IncidentCount != 1 || len(item.LinkedIncidents) != 1 {
		t.Fatalf("item paged=%v count=%d refs=%+v, want only 1 allowed incident", item.Paged, item.IncidentCount, item.LinkedIncidents)
	}
	if item.LinkedIncidents[0].IncidentUID != "inc-allowed" || item.LinkedIncidents[0].ServiceName != "Allowed Service" {
		t.Fatalf("linked incident = %+v, want inc-allowed / Allowed Service", item.LinkedIncidents[0])
	}

	// Token granted only AWS scope (no PD scope) must see paged=false, count=0, nil refs.
	runnerAWSOnly := &scopedHydrationRunner{incidentRows: runner.incidentRows, serviceRows: runner.serviceRows}
	hAWS := &Handler{Neo4j: runnerAWSOnly}
	rowsAWS := []map[string]any{{"uid": "f1"}}
	if err := hAWS.hydrateFindingPage(context.Background(), querycontract.RepositoryAccessFilter{AllowedScopeIDs: []string{"aws:acct-1"}}, true, rowsAWS, []string{"f1"}); err != nil {
		t.Fatal(err)
	}
	itemAWS := decodeCloudSecurityFindingRow(rowsAWS[0])
	if itemAWS.Paged || itemAWS.IncidentCount != 0 || len(itemAWS.LinkedIncidents) != 0 {
		t.Fatalf("AWS-only token leaked unauthorized incident: paged=%v count=%d refs=%+v", itemAWS.Paged, itemAWS.IncidentCount, itemAWS.LinkedIncidents)
	}
}

// TestDecodeLinkedIncidentsBoundsRefsButCountsAll proves the item keeps at
// most five refs while the count and paged flag stay exact.
func TestDecodeLinkedIncidentsBoundsRefsButCountsAll(t *testing.T) {
	t.Parallel()
	row := map[string]any{"uid": "f1"}
	var edgeRows []map[string]any
	for i := range 7 {
		edgeRows = append(edgeRows, map[string]any{
			"finding_uid": "f1", "incident_uid": string(rune('a' + i)),
			"incident_key": "P1", "resolution_method": "finding_arn_exact", "source_confidence": "exact",
		})
	}
	attachLinkedIncidents([]map[string]any{row}, edgeRows)
	item := decodeCloudSecurityFindingRow(row)
	if !item.Paged || item.IncidentCount != 7 || len(item.LinkedIncidents) != maxLinkedIncidentsPerFinding {
		t.Fatalf("item paged=%v count=%d refs=%d, want paged with 7 counted and 5 refs", item.Paged, item.IncidentCount, len(item.LinkedIncidents))
	}
	if item.LinkedIncidents[0].IncidentKey != "P1" || item.LinkedIncidents[0].ResolutionMethod != "finding_arn_exact" {
		t.Fatalf("ref = %+v, want the edge proof carried through", item.LinkedIncidents[0])
	}
}

// TestDecodeUnpagedFinding proves a finding with no linkage reads as
// paged=false with an empty ref list.
func TestDecodeUnpagedFinding(t *testing.T) {
	t.Parallel()
	item := decodeCloudSecurityFindingRow(map[string]any{"uid": "f1"})
	if item.Paged || item.IncidentCount != 0 || item.LinkedIncidents != nil {
		t.Fatalf("item = %+v, want unpaged", item)
	}
}
