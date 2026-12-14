// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestBuildDocumentationFactsSQLUsesFleetLateralForUnscopedSearchAndMetadata(t *testing.T) {
	t.Parallel()

	updatedSince := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name           string
		filter         documentationFactFilter
		wantInnerLimit int
		wantOuterLimit int
		wantOffset     int
		wantContains   []string
	}{
		{
			name:           "unscoped query search",
			filter:         documentationFactFilter{Query: "runbook", Limit: 3},
			wantInnerLimit: 4,
			wantOuterLimit: 4,
			wantOffset:     0,
			wantContains:   []string{"LOWER(", "ESCAPE '\\'"},
		},
		{
			name:           "unscoped query search with offset pagination",
			filter:         documentationFactFilter{Query: "runbook", Limit: 3, Offset: 6},
			wantInnerLimit: 10,
			wantOuterLimit: 4,
			wantOffset:     6,
		},
		{
			name:           "large offset clamps inner limit without overflow",
			filter:         documentationFactFilter{Query: "runbook", Limit: 3, Offset: math.MaxInt},
			wantInnerLimit: math.MaxInt,
			wantOuterLimit: 4,
			wantOffset:     math.MaxInt,
		},
		{
			name:           "source_system metadata search",
			filter:         documentationFactFilter{SourceSystem: "confluence", Limit: 10},
			wantInnerLimit: 11,
			wantOuterLimit: 11,
			wantOffset:     0,
			wantContains:   []string{"fact_records.source_system = $1 OR fact_records.payload->>'source_system' = $1"},
		},
		{
			name:           "space_key metadata search",
			filter:         documentationFactFilter{SpaceKey: "OPS", Limit: 10},
			wantInnerLimit: 11,
			wantOuterLimit: 11,
			wantOffset:     0,
			wantContains:   []string{"fact_records.payload->>'space_key' = $1"},
		},
		{
			name:           "document_class metadata search",
			filter:         documentationFactFilter{DocumentClass: "runbook", Limit: 10},
			wantInnerLimit: 11,
			wantOuterLimit: 11,
			wantOffset:     0,
			wantContains:   []string{"fact_records.payload->>'document_class' = $1"},
		},
		{
			name: "scoped token query with metadata and updated_since",
			filter: documentationFactFilter{
				Query:                "runbook",
				SourceSystem:         "confluence",
				SpaceKey:             "OPS",
				DocumentClass:        "runbook",
				UpdatedSince:         &updatedSince,
				AllowedRepositoryIDs: []string{"repository:r_allowed"},
				AllowedScopeIDs:      []string{"scope:doc-allowed"},
				Limit:                5,
				Offset:               2,
			},
			wantInnerLimit: 8,
			wantOuterLimit: 6,
			wantOffset:     2,
			wantContains: []string{
				"fact_records.observed_at >= $",
				"fact_records.scope_id IN (",
				"ingestion_scopes.payload->>'repo' IN (",
				"ingestion_scopes.payload->>'repo_id' IN (",
				"fact_records.payload->'linked_entities'",
			},
		},
	}

	requiredStructural := []string{
		"SELECT matched.payload",
		"FROM ingestion_scopes",
		"ingestion_scopes.active_generation_id IS NOT NULL",
		"ingestion_scopes.scope_kind IN ('documentation_source', 'documentation', 'repository')",
		"ORDER BY (ingestion_scopes.scope_kind IN ('documentation_source', 'documentation')) DESC,",
		"ingestion_scopes.scope_id DESC",
		") AS ingestion_scopes",
		"CROSS JOIN LATERAL (",
		"fact_records.scope_id = ingestion_scopes.scope_id",
		"fact_records.generation_id = ingestion_scopes.active_generation_id",
		"ORDER BY fact_records.observed_at DESC, fact_records.fact_id DESC",
		") AS matched",
	}
	forbiddenUngrantedCols := []string{
		"ingestion_scopes.observed_at",
		"ingestion_scopes.source_system",
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sqlText, args := buildDocumentationFactsSQL(tc.filter)
			for _, frag := range requiredStructural {
				if !strings.Contains(sqlText, frag) {
					t.Fatalf("fleet lateral SQL missing %q:\n%s", frag, sqlText)
				}
			}
			for _, frag := range tc.wantContains {
				if !strings.Contains(sqlText, frag) {
					t.Fatalf("fleet lateral SQL missing filter %q:\n%s", frag, sqlText)
				}
			}
			for _, forbidden := range forbiddenUngrantedCols {
				if strings.Contains(sqlText, forbidden) {
					t.Fatalf("fleet lateral SQL references ungranted column %q:\n%s", forbidden, sqlText)
				}
			}
			if len(args) < 3 {
				t.Fatalf("args len = %d, want at least 3 trailing pagination args: %#v", len(args), args)
			}
			gotInner, gotOuter, gotOffset := args[len(args)-3], args[len(args)-2], args[len(args)-1]
			if gotInner != tc.wantInnerLimit || gotOuter != tc.wantOuterLimit || gotOffset != tc.wantOffset {
				t.Fatalf("pagination args (inner, outer, offset) = (%v, %v, %v), want (%d, %d, %d)",
					gotInner, gotOuter, gotOffset, tc.wantInnerLimit, tc.wantOuterLimit, tc.wantOffset)
			}
		})
	}
}

func TestBuildDocumentationFactsSQLKeepsNonFleetShapesUntouched(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		filter documentationFactFilter
	}{
		{"active_scope with query", documentationFactFilter{ScopeID: "scope:a", Query: "runbook", Limit: 10}},
		{"explicit generation with query", documentationFactFilter{GenerationID: "gen:1", Query: "runbook", Limit: 10}},
		{"active_probe source listing", documentationFactFilter{FactKind: "documentation_source", Limit: 10}},
		{"target-ref repository with query", documentationFactFilter{Repository: "repository:r_1", Query: "runbook", Limit: 10}},
		{"source_id only active_join", documentationFactFilter{SourceID: "doc-source:1", Limit: 10}},
		{"scoped kind-only active_join", documentationFactFilter{FactKind: "documentation_section", AllowedScopeIDs: []string{"scope:a"}, Limit: 10}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sqlText, _ := buildDocumentationFactsSQL(tc.filter)
			if strings.Contains(sqlText, "CROSS JOIN LATERAL") {
				t.Fatalf("%s unexpectedly used CROSS JOIN LATERAL:\n%s", tc.name, sqlText)
			}
		})
	}
}
