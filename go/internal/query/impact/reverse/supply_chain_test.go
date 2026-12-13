// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type stubSupplyRule struct {
	needle string
	rows   []map[string]any
}

type stubSupplyGraph struct {
	queries []string
	rules   []stubSupplyRule
}

func (s *stubSupplyGraph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	s.queries = append(s.queries, cypher)
	for _, r := range s.rules {
		if strings.Contains(cypher, r.needle) {
			return r.rows, nil
		}
	}
	return nil, nil
}

func (s *stubSupplyGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := s.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func TestSupplyChainAnchorHelpersAndAccessClauses(t *testing.T) {
	t.Parallel()

	labels := []string{"ContainerImage", "Package", "SBOMDocument", "AdvisoryGroup"}
	for _, lbl := range labels {
		if !IsSupplyChainAnchorLabel(lbl) {
			t.Fatalf("IsSupplyChainAnchorLabel(%q) = false, want true", lbl)
		}
		if len(SupplyChainSelectorPredicates(lbl, true)) == 0 {
			t.Fatalf("exact predicates empty for %q", lbl)
		}
		if len(SupplyChainSelectorPredicates(lbl, false)) == 0 {
			t.Fatalf("fuzzy predicates empty for %q", lbl)
		}
		if got := SupplyChainSelectorAccessClause(lbl, querycontract.RepositoryAccessFilter{AllScopes: true}); got != "" {
			t.Fatalf("unscoped access clause for %q = %q, want empty", lbl, got)
		}
		scoped := SupplyChainSelectorAccessClause(lbl, querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{"repository:r_1"}})
		if !strings.Contains(scoped, "n.repo_id IN $allowed_repository_ids") || !strings.Contains(scoped, "EXISTS {") {
			t.Fatalf("scoped access clause for %q missing grant predicate:\n%s", lbl, scoped)
		}
	}
	if IsSupplyChainAnchorLabel("CloudResource") {
		t.Fatal("CloudResource must not be classified as supply-chain anchor")
	}
	if got := SupplyChainAnchorKey("SBOMDocument", "uid-1", "doc-1"); got != "doc-1" {
		t.Fatalf("SBOMDocument key = %q, want doc-1", got)
	}
	if got := SupplyChainAnchorKey("AdvisoryGroup", "uid-1", "CVE-2026-1"); got != "CVE-2026-1" {
		t.Fatalf("AdvisoryGroup key = %q, want CVE-2026-1", got)
	}
	if got := SupplyChainAnchorKey("Package", "pkg-uid", "pkg-id"); got != "pkg-uid" {
		t.Fatalf("Package key = %q, want pkg-uid", got)
	}
}

func TestAdmittedSupplyChainAnchorKeysFiltersByGrant(t *testing.T) {
	t.Parallel()

	graph := &stubSupplyGraph{
		rules: []stubSupplyRule{
			{needle: "MATCH (p:Package", rows: []map[string]any{{"anchor_key": "pkg-1", "repo_id": "repository:allowed"}}},
			{needle: "MATCH (d:SBOMDocument", rows: []map[string]any{{"anchor_key": "sbom-1", "repo_id": "repository:allowed"}}},
			{needle: "MATCH (g:AdvisoryGroup", rows: []map[string]any{{"anchor_key": "CVE-2026-1", "repo_id": "repository:allowed"}}},
			{needle: ":ContainerImage", rows: []map[string]any{
				{"anchor_key": "img-1", "uid": "img-1", "repo_id": "repository:allowed"},
				{"anchor_key": "img-2", "uid": "img-2", "repo_id": "repository:denied"},
			}},
		},
	}
	access := querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{"repository:allowed"}}

	set, err := AdmittedSupplyChainAnchorKeys(context.Background(), graph, access, "ContainerImage", []string{"img-1", "img-2"})
	if err != nil {
		t.Fatalf("ContainerImage admit: %v", err)
	}
	if _, ok := set["img-1"]; !ok {
		t.Fatal("expected img-1 admitted")
	}
	if _, ok := set["img-2"]; ok {
		t.Fatal("img-2 belongs to denied repo and must not be admitted")
	}

	for _, tc := range []struct {
		label string
		key   string
	}{
		{"Package", "pkg-1"},
		{"SBOMDocument", "sbom-1"},
		{"AdvisoryGroup", "CVE-2026-1"},
	} {
		got, err := AdmittedSupplyChainAnchorKeys(context.Background(), graph, access, tc.label, []string{tc.key})
		if err != nil {
			t.Fatalf("%s admit: %v", tc.label, err)
		}
		if _, ok := got[tc.key]; !ok {
			t.Fatalf("%s expected %q admitted", tc.label, tc.key)
		}
	}

	// Empty grant returns empty set with zero graph calls.
	before := len(graph.queries)
	emptySet, err := AdmittedSupplyChainAnchorKeys(context.Background(), graph, querycontract.RepositoryAccessFilter{}, "Package", []string{"pkg-1"})
	if err != nil || len(emptySet) != 0 || len(graph.queries) != before {
		t.Fatalf("empty grant = (%v, %v), queries %d->%d", emptySet, err, before, len(graph.queries))
	}
}

func TestLoadSupplyChainTraceProvenanceTraversesWave2Edges(t *testing.T) {
	t.Parallel()

	graph := &stubSupplyGraph{
		rules: []stubSupplyRule{
			{needle: "MATCH (img:ContainerImage", rows: []map[string]any{
				{"kind": "repo", "id": "repository:r_1", "name": "payments", "repo_id": "repository:r_1", "rel_type": "BUILT_FROM", "depth": 1},
				{"kind": "sbom", "id": "sbom-1", "name": "sbom-payments", "repo_id": "repository:r_1", "rel_type": "HAS_SBOM", "depth": 1},
			}},
			{needle: "MATCH (d:SBOMDocument", rows: []map[string]any{
				{"kind": "repo", "id": "repository:r_1", "name": "payments", "repo_id": "repository:r_1", "rel_type": "HAS_SBOM<-BUILT_FROM", "depth": 2},
			}},
			{needle: "MATCH (p:Package", rows: []map[string]any{
				{"kind": "repo", "id": "repository:r_1", "name": "payments", "repo_id": "repository:r_1", "rel_type": "CONTAINS_COMPONENT<-BUILT_FROM", "depth": 2},
			}},
			{needle: "MATCH (g:AdvisoryGroup", rows: []map[string]any{
				{"kind": "repo", "id": "repository:r_1", "name": "payments", "repo_id": "repository:r_1", "rel_type": "AFFECTED_BY_IMAGE<-BUILT_FROM", "depth": 2},
				{"kind": "repo", "id": "repository:denied", "name": "secret", "repo_id": "repository:denied", "rel_type": "FLAGS_REPOSITORY", "depth": 2},
				{"kind": "workload", "id": "workload:w_1", "name": "payments-svc", "repo_id": "repository:r_1", "rel_type": "AFFECTED_BY_WORKLOAD", "depth": 1},
			}},
		},
	}
	access := querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{"repository:r_1"}}

	cases := []struct {
		label string
		key   string
	}{
		{"ContainerImage", "img-1"},
		{"SBOMDocument", "sbom-1"},
		{"Package", "pkg-1"},
		{"AdvisoryGroup", "CVE-2026-1"},
	}
	for _, tc := range cases {
		res, err := LoadSupplyChainTraceProvenance(context.Background(), graph, access, tc.label, tc.key, 10)
		if err != nil {
			t.Fatalf("%s LoadSupplyChainTraceProvenance error = %v", tc.label, err)
		}
		if len(res.Paths) != 1 {
			t.Fatalf("%s paths len = %d, want 1 (denied repo must be filtered): %+v", tc.label, len(res.Paths), res.Paths)
		}
		if res.Paths[0]["repo_id"] != "repository:r_1" {
			t.Fatalf("%s path = %+v, want repo_id=repository:r_1", tc.label, res.Paths[0])
		}
		if res.SupplyChainContext["anchor_label"] != tc.label || res.SupplyChainContext["anchor_key"] != tc.key {
			t.Fatalf("%s context = %+v", tc.label, res.SupplyChainContext)
		}
	}
}
