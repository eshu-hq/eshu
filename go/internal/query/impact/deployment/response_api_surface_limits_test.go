// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deployment

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func traceAPIListValues(key string, n int) []string {
	values := make([]string, 0, n)
	for i := 0; i < n; i++ {
		values = append(values, fmt.Sprintf("%s-%03d", key, i))
	}
	return values
}

// TestBuildDeploymentTraceResponseCapsAPISurfaceAndEvidenceRows proves the
// trace response cuts api_surface.endpoints and its string lists, plus the
// content-derived deployment_evidence row lists, to ContextStoryItemLimit and
// names each cut on the object that carries it: detail_truncated for the
// endpoints, lists_truncated for the string lists, and raw_limits for the
// evidence rows. The workload context the builder reads is never written.
func TestBuildDeploymentTraceResponseCapsAPISurfaceAndEvidenceRows(t *testing.T) {
	t.Parallel()

	const total = 130
	surface := map[string]any{"endpoint_count": total, "endpoints": traceLimitRows("endpoint", total)}
	for _, key := range []string{"hostnames", "docs_routes", "spec_paths", "spec_versions", "api_versions"} {
		surface[key] = traceAPIListValues(key, total)
	}
	evidence := map[string]any{
		"artifacts":           traceLimitRows("artifact", total),
		"delivery_paths":      traceLimitRows("path", total),
		"delivery_workflows":  traceLimitRows("workflow", total),
		"shared_config_paths": traceLimitRows("config", total),
	}
	ctx := map[string]any{
		"id": "workload-1", "name": "payments-api", "kind": "service", "repo_id": "repo-1", "repo_name": "payments",
		"api_surface":         surface,
		"deployment_evidence": evidence,
	}

	got := BuildDeploymentTraceResponse("payments-api", ctx, map[string]any{})

	shipped := querycontract.MapValue(got, "api_surface")
	if n := len(querycontract.MapSliceValue(shipped, "endpoints")); n != querycontract.ContextStoryItemLimit {
		t.Fatalf("api_surface.endpoints len = %d, want %d", n, querycontract.ContextStoryItemLimit)
	}
	if !querycontract.BoolVal(shipped, "detail_truncated") || querycontract.IntVal(shipped, "detail_limit") != querycontract.ContextStoryItemLimit {
		t.Fatalf("api_surface detail markers = %#v, want truncated at %d", shipped, querycontract.ContextStoryItemLimit)
	}
	if n := querycontract.IntVal(shipped, "endpoint_count"); n != total {
		t.Fatalf("api_surface.endpoint_count = %d, want %d", n, total)
	}
	for _, key := range []string{"hostnames", "docs_routes", "spec_paths", "spec_versions", "api_versions"} {
		if n := len(querycontract.StringSliceVal(shipped, key)); n != querycontract.ContextStoryItemLimit {
			t.Fatalf("api_surface.%s len = %d, want %d", key, n, querycontract.ContextStoryItemLimit)
		}
		if n := len(querycontract.StringSliceVal(surface, key)); n != total {
			t.Fatalf("source api_surface.%s len = %d, want %d", key, n, total)
		}
	}
	if !querycontract.BoolVal(shipped, "lists_truncated") {
		t.Fatal("api_surface.lists_truncated = false next to cut lists, want true")
	}

	shippedEvidence := querycontract.MapValue(got, "deployment_evidence")
	for _, key := range []string{"delivery_paths", "delivery_workflows", "shared_config_paths"} {
		if n := len(querycontract.MapSliceValue(shippedEvidence, key)); n != querycontract.ContextStoryItemLimit {
			t.Fatalf("deployment_evidence.%s len = %d, want %d", key, n, querycontract.ContextStoryItemLimit)
		}
		raw := querycontract.MapValue(querycontract.MapValue(shippedEvidence, "raw_limits"), key)
		if querycontract.IntVal(raw, "count") != total || !querycontract.BoolVal(raw, "truncated") {
			t.Fatalf("deployment_evidence.raw_limits.%s = %#v, want count %d truncated", key, raw, total)
		}
		if n := len(querycontract.MapSliceValue(evidence, key)); n != total {
			t.Fatalf("source deployment_evidence.%s len = %d, want %d", key, n, total)
		}
	}
}

// TestBuildDeploymentTraceResponseKeepsAPISurfaceUnderCap proves a surface and
// evidence set at the cap ships unchanged with no truncation markers.
func TestBuildDeploymentTraceResponseKeepsAPISurfaceUnderCap(t *testing.T) {
	t.Parallel()

	n := querycontract.ContextStoryItemLimit
	ctx := map[string]any{
		"id": "workload-1", "name": "payments-api", "kind": "service", "repo_id": "repo-1", "repo_name": "payments",
		"api_surface": map[string]any{
			"endpoint_count": n, "endpoints": traceLimitRows("endpoint", n), "hostnames": traceAPIListValues("host", n),
		},
		"deployment_evidence": map[string]any{"delivery_paths": traceLimitRows("path", n)},
	}

	got := BuildDeploymentTraceResponse("payments-api", ctx, map[string]any{})

	shipped := querycontract.MapValue(got, "api_surface")
	for _, key := range []string{"lists_truncated", "detail_truncated", "detail_limit"} {
		if _, set := shipped[key]; set {
			t.Fatalf("api_surface.%s set at the cap, want absent", key)
		}
	}
	if _, set := querycontract.MapValue(got, "deployment_evidence")["raw_limits"]; set {
		t.Fatal("deployment_evidence.raw_limits set at the cap, want absent")
	}
}
