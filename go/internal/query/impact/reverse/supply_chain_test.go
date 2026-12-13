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
	params  []map[string]any
	rules   []stubSupplyRule
}

func (s *stubSupplyGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	s.queries = append(s.queries, cypher)
	s.params = append(s.params, params)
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

func TestSupplyChainCypherPreLimitGrantsRealEdgesAndFailClosedEmptyOwner(t *testing.T) {
	t.Parallel()

	access := querycontract.RepositoryAccessFilter{
		AllowedRepositoryIDs: []string{"repository:r_a"},
		AllowedScopeIDs:      []string{"scope:a"},
	}

	// P1-3: Package selector, ownership, and trace Cypher use real written edges, never unwritten ones.
	pkgSelector := SupplyChainSelectorAccessClause("Package", access)
	for _, forbidden := range []string{"PUBLISHES_PACKAGE", "OWNS_PACKAGE"} {
		if strings.Contains(pkgSelector, forbidden) {
			t.Fatalf("Package selector clause contains unwritten edge %q:\n%s", forbidden, pkgSelector)
		}
	}
	for _, want := range []string{"<-[:PUBLISHES]-", ":PackageDependency", ":DECLARES_DEPENDENCY", ":DEPENDS_ON_PACKAGE"} {
		if !strings.Contains(pkgSelector, want) {
			t.Fatalf("Package selector clause missing %q:\n%s", want, pkgSelector)
		}
	}

	// P2-5: Ownership admission pushes grant predicates inside every UNION branch before LIMIT.
	for _, label := range []string{"ContainerImage", "Package", "SBOMDocument", "AdvisoryGroup"} {
		graph := &stubSupplyGraph{}
		if _, err := AdmittedSupplyChainAnchorKeys(context.Background(), graph, access, label, []string{"anchor-1"}); err != nil {
			t.Fatalf("%s AdmittedSupplyChainAnchorKeys error = %v", label, err)
		}
		if len(graph.queries) != 1 {
			t.Fatalf("%s queries = %d, want 1", label, len(graph.queries))
		}
		cypher := graph.queries[0]
		for _, forbidden := range []string{"PUBLISHES_PACKAGE", "OWNS_PACKAGE"} {
			if strings.Contains(cypher, forbidden) {
				t.Fatalf("%s owner Cypher contains unwritten edge %q:\n%s", label, forbidden, cypher)
			}
		}
		limitIdx := strings.Index(cypher, "LIMIT $row_limit")
		if limitIdx < 0 {
			t.Fatalf("%s owner Cypher missing LIMIT $row_limit:\n%s", label, cypher)
		}
		preLimit := cypher[:limitIdx]
		if !strings.Contains(preLimit, "$allowed_repository_ids") || !strings.Contains(preLimit, "$allowed_scope_ids") {
			t.Fatalf("%s owner Cypher missing pre-LIMIT grant predicate:\n%s", label, cypher)
		}
		if !querycontract.GraphParamContains(graph.params[0], "allowed_repository_ids", "repository:r_a") {
			t.Fatalf("%s owner query missing allowed_repository_ids param: %#v", label, graph.params[0])
		}
	}

	// P0-1 & P2-3: Trace Cypher pushes grants before LIMIT in every UNION branch,
	// and Go post-check fails closed on empty repo_id rows for scoped callers.
	for _, label := range []string{"ContainerImage", "Package", "SBOMDocument", "AdvisoryGroup"} {
		graph := &stubSupplyGraph{
			rules: []stubSupplyRule{
				{needle: "MATCH (", rows: []map[string]any{
					{"kind": "repo", "id": "repository:r_a", "name": "tenant-a", "repo_id": "repository:r_a", "rel_type": "PUBLISHES", "depth": 1},
					{"kind": "sbom", "id": "sbom-tenant-b", "name": "sbom-b", "repo_id": "", "rel_type": "HAS_SBOM", "depth": 2},
					{"kind": "workload", "id": "workload:unowned", "name": "unowned", "repo_id": "", "rel_type": "RUNS_IMAGE", "depth": 2},
					{"kind": "sbom", "id": "sbom-tenant-a", "name": "sbom-a", "repo_id": "repository:r_a", "rel_type": "HAS_SBOM", "depth": 2},
				}},
			},
		}
		res, err := LoadSupplyChainTraceProvenance(context.Background(), graph, access, label, "anchor-1", 10)
		if err != nil {
			t.Fatalf("%s LoadSupplyChainTraceProvenance error = %v", label, err)
		}
		cypher := graph.queries[0]
		for _, forbidden := range []string{"PUBLISHES_PACKAGE", "OWNS_PACKAGE"} {
			if strings.Contains(cypher, forbidden) {
				t.Fatalf("%s trace Cypher contains unwritten edge %q:\n%s", label, forbidden, cypher)
			}
		}
		callStart := strings.Index(cypher, "CALL {")
		callEnd := strings.LastIndex(cypher, "\n}")
		if callStart < 0 || callEnd <= callStart {
			t.Fatalf("%s trace Cypher missing CALL { ... } block:\n%s", label, cypher)
		}
		callBody := cypher[callStart:callEnd]
		outer := cypher[callEnd:]
		if !strings.Contains(outer, "[0..$limit]") {
			t.Fatalf("%s trace Cypher outer query missing per-kind [0..$limit] quota:\n%s", label, cypher)
		}
		if !strings.Contains(outer, "ORDER BY CASE kind WHEN 'repo' THEN 0 WHEN 'workload' THEN 1 ELSE 2 END") {
			t.Fatalf("%s trace Cypher missing repo/workload priority ordering:\n%s", label, cypher)
		}
		branches := strings.Split(callBody, "UNION")
		for idx, branch := range branches {
			if !strings.Contains(branch, "$allowed_repository_ids") {
				t.Fatalf("%s trace UNION branch %d missing pre-LIMIT grant filter:\n%s", label, idx, branch)
			}
			if !strings.Contains(branch, "WITH kind, id,") {
				t.Fatalf("%s trace UNION branch %d missing per-(kind,id) collapse before LIMIT:\n%s", label, idx, branch)
			}
			if !strings.Contains(branch, "collect(DISTINCT extra)") {
				t.Fatalf("%s trace UNION branch %d must collect distinct extras instead of min(extra):\n%s", label, idx, branch)
			}
			if !strings.Contains(branch, "LIMIT $limit") {
				t.Fatalf("%s trace UNION branch %d missing per-branch LIMIT $limit:\n%s", label, idx, branch)
			}
		}
		if len(res.Workloads) != 0 {
			t.Fatalf("%s scoped caller leaked empty-repo_id workload: %#v", label, res.Workloads)
		}
		sboms, _ := res.SupplyChainContext["sboms"].([]map[string]any)
		if len(sboms) != 1 || sboms[0]["id"] != "sbom-tenant-a" {
			t.Fatalf("%s scoped caller sboms = %#v, want only sbom-tenant-a (empty-owner sbom must be denied)", label, sboms)
		}
	}
}

func TestLoadSupplyChainTraceProvenancePreservesMultiExtrasAndPerEntityQuota(t *testing.T) {
	t.Parallel()

	graph := &stubSupplyGraph{
		rules: []stubSupplyRule{
			{needle: "MATCH (img:ContainerImage", rows: []map[string]any{
				{
					"kind": "workload", "id": "workload:w_1", "name": "checkout-api",
					"repo_id": "repository:r_1", "rel_type": "RUNS_IMAGE", "depth": 1,
					"extras": []any{"staging", "dev", "prod", "dev", ""},
				},
				{
					"kind": "workload", "id": "workload:w_2", "name": "billing-api",
					"repo_id": "repository:r_1", "rel_type": "RUNS_IMAGE", "depth": 1,
					"extras": []any{},
				},
				{
					"kind": "workload", "id": "workload:w_3", "name": "overflow-api",
					"repo_id": "repository:r_1", "rel_type": "RUNS_IMAGE", "depth": 1,
					"extra": "prod",
				},
				{
					"kind": "sbom", "id": "sbom-1", "name": "sbom-1",
					"repo_id": "repository:r_1", "rel_type": "HAS_SBOM", "depth": 1,
					"extras": []any{"sha256:bbb", "sha256:aaa", "sha256:aaa"},
				},
				{
					"kind": "attestation", "id": "att-1", "name": "slsa",
					"repo_id": "repository:r_1", "rel_type": "HAS_ATTESTATION", "depth": 1,
					"extra": "verified",
				},
			}},
		},
	}
	access := querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{"repository:r_1"}}

	// Limit=2 admits 2 distinct workloads (w_1 with 3 envs + w_2 with empty env)
	// and marks Truncated=true because distinct workload w_3 exceeds limit=2.
	res, err := LoadSupplyChainTraceProvenance(context.Background(), graph, access, "ContainerImage", "img-1", 2)
	if err != nil {
		t.Fatalf("LoadSupplyChainTraceProvenance error = %v", err)
	}
	if !res.Truncated {
		t.Fatalf("expected Truncated=true when 3 distinct workloads exceed limit=2")
	}
	if len(res.Workloads) != 4 {
		t.Fatalf("workloads len = %d, want 4 (3 envs for w_1 + 1 empty-env entry for w_2): %#v", len(res.Workloads), res.Workloads)
	}
	wantPairs := []string{"workload:w_1=dev", "workload:w_1=prod", "workload:w_1=staging", "workload:w_2="}
	gotPairs := make([]string, 0, len(res.Workloads))
	for _, w := range res.Workloads {
		gotPairs = append(gotPairs, querycontract.StringVal(w, "workload_id")+"="+querycontract.StringVal(w, "environment"))
	}
	if strings.Join(gotPairs, ",") != strings.Join(wantPairs, ",") {
		t.Fatalf("workload (id=env) = %v, want %v", gotPairs, wantPairs)
	}
	if _, hasEnv := res.Workloads[3]["environment"]; hasEnv {
		t.Fatalf("expected empty environment key omitted on w_2: %#v", res.Workloads[3])
	}

	sboms, _ := res.SupplyChainContext["sboms"].([]map[string]any)
	if len(sboms) != 1 || querycontract.StringVal(sboms[0], "detail") != "sha256:aaa, sha256:bbb" {
		t.Fatalf("sboms = %#v, want deterministic sorted multi-extra detail", sboms)
	}
	atts, _ := res.SupplyChainContext["attestations"].([]map[string]any)
	if len(atts) != 1 || querycontract.StringVal(atts[0], "detail") != "verified" {
		t.Fatalf("attestations = %#v, want fallback single extra detail 'verified'", atts)
	}

	// With limit=3 all 3 distinct workloads fit (including single-extra fallback w_3) and Truncated=false.
	resAll, err := LoadSupplyChainTraceProvenance(context.Background(), graph, access, "ContainerImage", "img-1", 3)
	if err != nil {
		t.Fatalf("LoadSupplyChainTraceProvenance(limit=3) error = %v", err)
	}
	if resAll.Truncated {
		t.Fatalf("expected Truncated=false at limit=3 for 3 distinct workloads (5 workload entries)")
	}
	if len(resAll.Workloads) != 5 {
		t.Fatalf("limit=3 workloads len = %d, want 5: %#v", len(resAll.Workloads), resAll.Workloads)
	}
	if querycontract.StringVal(resAll.Workloads[4], "workload_id") != "workload:w_3" || querycontract.StringVal(resAll.Workloads[4], "environment") != "prod" {
		t.Fatalf("w_3 fallback single extra = %#v, want workload:w_3 env=prod", resAll.Workloads[4])
	}
}
