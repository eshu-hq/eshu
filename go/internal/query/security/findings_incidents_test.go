// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"net/http/httptest"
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
// existence predicates in the list and count queries alike.
func TestPagedPredicateInFindingsQuery(t *testing.T) {
	t.Parallel()
	access := querycontract.RepositoryAccessFilter{}
	for _, paged := range []bool{true, false} {
		pq := parsedFindingsQuery{Limit: 10, Filters: SecurityFindingsFilters{Status: "ACTIVE", Paged: &paged}}
		listQuery, _ := buildCloudSecurityFindingsQuery(access, pq)
		countQuery, _ := buildCloudSecurityFindingsCountQuery(access, pq)
		want := pagedPredicate(paged)
		if !strings.Contains(listQuery, want) || !strings.Contains(countQuery, want) {
			t.Fatalf("paged=%v: predicate %q missing from list or count query", paged, want)
		}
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
