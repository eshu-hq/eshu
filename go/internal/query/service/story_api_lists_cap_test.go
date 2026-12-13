// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package service

import (
	"context"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func apiListFixture(key string, n int) []string {
	values := make([]string, 0, n)
	for i := 0; i < n; i++ {
		values = append(values, fmt.Sprintf("%s-%03d", key, i))
	}
	return values
}

// TestBuildServiceDocumentationOverviewCapsAPISpecPaths proves
// documentation_overview.api_spec_paths is cut to the story item limit with an
// api_spec_paths_truncated flag, while api_spec_count keeps the total.
func TestBuildServiceDocumentationOverviewCapsAPISpecPaths(t *testing.T) {
	t.Parallel()

	const total = 140
	evidence := QueryEvidence{}
	for _, path := range apiListFixture("docs/spec", total) {
		evidence.APISpecs = append(evidence.APISpecs, APISpecEvidence{RelativePath: path})
	}

	overview := buildServiceDocumentationOverview(context.Background(), nil, map[string]any{"repo_id": "repo-1", "repo_name": "svc"}, evidence)

	paths := querycontract.StringSliceVal(overview, "api_spec_paths")
	if len(paths) != serviceStoryItemLimit || paths[0] != "docs/spec-000" {
		t.Fatalf("api_spec_paths len = %d first %q, want %d starting docs/spec-000", len(paths), paths[0], serviceStoryItemLimit)
	}
	if !querycontract.BoolVal(overview, "api_spec_paths_truncated") {
		t.Fatal("api_spec_paths_truncated = false next to a cut list, want true")
	}
	if got := querycontract.IntVal(overview, "api_spec_count"); got != total {
		t.Fatalf("api_spec_count = %d, want %d (the total is not rewritten)", got, total)
	}

	evidence.APISpecs = evidence.APISpecs[:serviceStoryItemLimit]
	under := buildServiceDocumentationOverview(context.Background(), nil, map[string]any{"repo_id": "repo-1"}, evidence)
	if _, set := under["api_spec_paths_truncated"]; set {
		t.Fatal("api_spec_paths_truncated set at the limit, want absent")
	}
}

// TestBuildServiceStoryResponseCapsAPISurfaceStringLists proves the service
// story ships the api_surface string lists cut to the story item limit,
// reports lists_truncated plus result_limits.truncated, and keeps the spec
// total derived from the uncut spec_paths.
func TestBuildServiceStoryResponseCapsAPISurfaceStringLists(t *testing.T) {
	t.Parallel()

	const total = 120
	surface := map[string]any{"endpoint_count": 2}
	for _, key := range []string{"hostnames", "docs_routes", "spec_paths", "spec_versions", "api_versions"} {
		surface[key] = apiListFixture(key, total)
	}
	workloadContext := map[string]any{"id": "workload:svc", "name": "svc", "api_surface": surface}

	response := BuildServiceStoryResponse("svc", workloadContext)

	shipped := querycontract.MapValue(response, "api_surface")
	for _, key := range []string{"hostnames", "docs_routes", "spec_paths", "spec_versions", "api_versions"} {
		if got := len(querycontract.StringSliceVal(shipped, key)); got != serviceStoryItemLimit {
			t.Fatalf("api_surface.%s len = %d, want %d", key, got, serviceStoryItemLimit)
		}
		if got := len(querycontract.StringSliceVal(surface, key)); got != total {
			t.Fatalf("source api_surface.%s len = %d, want %d (cut must not write the workload context)", key, got, total)
		}
	}
	if !querycontract.BoolVal(shipped, "lists_truncated") {
		t.Fatal("api_surface.lists_truncated = false next to cut lists, want true")
	}
	if got := querycontract.IntVal(shipped, "spec_count"); got != total {
		t.Fatalf("api_surface.spec_count = %d, want %d (derived before the cut)", got, total)
	}
	if !querycontract.BoolVal(querycontract.MapValue(response, "result_limits"), "truncated") {
		t.Fatal("result_limits.truncated = false next to cut api_surface lists, want true")
	}
	overview := querycontract.MapValue(querycontract.MapValue(response, "deployment_overview"), "api_surface")
	if got := len(querycontract.StringSliceVal(overview, "spec_paths")); got != serviceStoryItemLimit {
		t.Fatalf("deployment_overview.api_surface.spec_paths len = %d, want %d", got, serviceStoryItemLimit)
	}
}

// TestBuildServiceStoryResponseNamesDocumentationSpecPathCut proves a cut
// documentation_overview.api_spec_paths folds into result_limits.truncated.
func TestBuildServiceStoryResponseNamesDocumentationSpecPathCut(t *testing.T) {
	t.Parallel()

	workloadContext := map[string]any{"id": "workload:svc", "name": "svc", "documentation_overview": map[string]any{
		"api_spec_paths":           apiListFixture("spec", serviceStoryItemLimit),
		"api_spec_paths_truncated": true,
	}}

	response := BuildServiceStoryResponse("svc", workloadContext)

	if !querycontract.BoolVal(querycontract.MapValue(response, "result_limits"), "truncated") {
		t.Fatal("result_limits.truncated = false next to a cut documentation_overview.api_spec_paths, want true")
	}
}
