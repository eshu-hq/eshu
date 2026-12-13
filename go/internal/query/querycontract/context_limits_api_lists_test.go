// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package querycontract

import (
	"fmt"
	"slices"
	"testing"
)

func apiListValues(key string, n int) []string {
	values := make([]string, 0, n)
	for i := 0; i < n; i++ {
		values = append(values, fmt.Sprintf("%s-%03d", key, i))
	}
	return values
}

// apiSurfaceWithLists builds a content-fallback api_surface whose string lists
// all sit past ContextStoryItemLimit.
func apiSurfaceWithLists(n int) map[string]any {
	surface := map[string]any{"endpoint_count": 3, "spec_count": n}
	for _, key := range apiSurfaceStringListKeys {
		surface[key] = apiListValues(key, n)
	}
	return surface
}

// TestWorkloadContextResultLimitsCapsAPISurfaceStringLists proves the
// api_surface string lists the content fallback builds are cut to the row
// limit on the context routes, each cut is named in limitations (which
// ContextPartialReasons promotes), result_limits.truncated is set, and the
// builder's source lists are never written.
func TestWorkloadContextResultLimitsCapsAPISurfaceStringLists(t *testing.T) {
	t.Parallel()

	const total = 130
	source := apiSurfaceWithLists(total)
	ctx := map[string]any{"api_surface": source}

	limits := WorkloadContextResultLimits(ctx, "workload:svc", "context")

	surface := MapValue(ctx, "api_surface")
	for _, key := range apiSurfaceStringListKeys {
		if got := len(StringSliceVal(surface, key)); got != ContextStoryItemLimit {
			t.Fatalf("api_surface.%s len = %d, want %d", key, got, ContextStoryItemLimit)
		}
		if got := len(StringSliceVal(source, key)); got != total {
			t.Fatalf("source api_surface.%s len = %d, want %d (cut must not write the source map)", key, got, total)
		}
		if first := StringSliceVal(surface, key)[0]; first != key+"-000" {
			t.Fatalf("api_surface.%s[0] = %q, want the first row kept", key, first)
		}
		reason := "api_surface_" + key + "_truncated"
		if !slices.Contains(ContextPartialReasons(ctx), reason) {
			t.Fatalf("partial_reasons = %v, want %s", ContextPartialReasons(ctx), reason)
		}
	}
	if !BoolVal(surface, "lists_truncated") {
		t.Fatal("api_surface.lists_truncated = false next to cut lists, want true")
	}
	if !BoolVal(limits, "truncated") {
		t.Fatal("result_limits.truncated = false next to cut api_surface lists, want true")
	}
	if got := IntVal(surface, "spec_count"); got != total {
		t.Fatalf("api_surface.spec_count = %d, want %d (the total is not rewritten)", got, total)
	}
}

// TestWorkloadContextResultLimitsLeavesAPISurfaceListsUnderCap proves a
// surface at or under the cap ships unchanged and reports no truncation.
func TestWorkloadContextResultLimitsLeavesAPISurfaceListsUnderCap(t *testing.T) {
	t.Parallel()

	ctx := map[string]any{"api_surface": apiSurfaceWithLists(ContextStoryItemLimit)}

	limits := WorkloadContextResultLimits(ctx, "workload:svc", "context")

	surface := MapValue(ctx, "api_surface")
	for _, key := range apiSurfaceStringListKeys {
		if got := len(StringSliceVal(surface, key)); got != ContextStoryItemLimit {
			t.Fatalf("api_surface.%s len = %d, want %d", key, got, ContextStoryItemLimit)
		}
	}
	if _, set := surface["lists_truncated"]; set {
		t.Fatal("api_surface.lists_truncated set under the cap, want absent")
	}
	if BoolVal(limits, "truncated") || len(StringSliceVal(ctx, "limitations")) != 0 {
		t.Fatalf("result_limits.truncated = %v limitations = %v, want a clean read", limits["truncated"], ctx["limitations"])
	}
}

// TestWorkloadContextResultLimitsNamesDocumentationSpecPathCut proves the
// documentation_overview.api_spec_paths cut the service builder reports on the
// overview reaches partial_reasons and result_limits.truncated.
func TestWorkloadContextResultLimitsNamesDocumentationSpecPathCut(t *testing.T) {
	t.Parallel()

	ctx := map[string]any{"documentation_overview": map[string]any{
		"api_spec_paths":           apiListValues("spec", ContextStoryItemLimit),
		"api_spec_paths_truncated": true,
	}}

	limits := WorkloadContextResultLimits(ctx, "workload:svc", "context")

	if !slices.Contains(ContextPartialReasons(ctx), "documentation_overview_api_spec_paths_truncated") {
		t.Fatalf("partial_reasons = %v, want documentation_overview_api_spec_paths_truncated", ContextPartialReasons(ctx))
	}
	if !BoolVal(limits, "truncated") {
		t.Fatal("result_limits.truncated = false next to a cut documentation_overview.api_spec_paths, want true")
	}
}

// TestCapStringRowsCutsPastLimit pins the shared string-list cut.
func TestCapStringRowsCutsPastLimit(t *testing.T) {
	t.Parallel()

	rows := apiListValues("row", ContextStoryItemLimit+5)
	capped, cut := CapStringRows(rows, ContextStoryItemLimit)
	if !cut || len(capped) != ContextStoryItemLimit || capped[0] != "row-000" {
		t.Fatalf("CapStringRows = len %d cut %v first %q, want %d cut true row-000", len(capped), cut, capped[0], ContextStoryItemLimit)
	}
	same, cut := CapStringRows(rows[:ContextStoryItemLimit], ContextStoryItemLimit)
	if cut || len(same) != ContextStoryItemLimit {
		t.Fatalf("CapStringRows at the limit = len %d cut %v, want %d cut false", len(same), cut, ContextStoryItemLimit)
	}
}

// TestCapDeploymentEvidenceContentRowsLeavesArtifacts proves the trace route's
// content-row cut bounds delivery_paths, delivery_workflows and
// shared_config_paths with raw_limits totals and leaves artifacts untouched.
func TestCapDeploymentEvidenceContentRowsLeavesArtifacts(t *testing.T) {
	t.Parallel()

	const total = 90
	source := map[string]any{
		"artifacts":           budgetRows("artifact", total),
		"delivery_paths":      budgetRows("path", total),
		"delivery_workflows":  budgetRows("workflow", total),
		"shared_config_paths": budgetRows("config", total),
	}

	shaped, cutKeys := CapDeploymentEvidenceContentRows(source)

	if want := []string{"delivery_paths", "delivery_workflows", "shared_config_paths"}; !slices.Equal(cutKeys, want) {
		t.Fatalf("cutKeys = %v, want %v", cutKeys, want)
	}
	for _, key := range cutKeys {
		if got := len(MapSliceValue(shaped, key)); got != ContextStoryItemLimit {
			t.Fatalf("deployment_evidence.%s len = %d, want %d", key, got, ContextStoryItemLimit)
		}
		raw := MapValue(MapValue(shaped, "raw_limits"), key)
		if IntVal(raw, "count") != total || !BoolVal(raw, "truncated") {
			t.Fatalf("raw_limits.%s = %#v, want count %d truncated", key, raw, total)
		}
		if got := len(MapSliceValue(source, key)); got != total {
			t.Fatalf("source %s len = %d, want %d", key, got, total)
		}
	}
	if got := len(MapSliceValue(shaped, "artifacts")); got != total {
		t.Fatalf("artifacts len = %d, want %d (trace does not cut artifacts)", got, total)
	}
	if _, set := shaped["artifacts_truncated"]; set {
		t.Fatal("artifacts_truncated set though artifacts were not cut")
	}
}
