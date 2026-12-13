// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package service

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

func TestBuildServiceStoryResponseReturnsCompleteDossier(t *testing.T) {
	t.Parallel()

	workloadContext := testutil.SampleServiceDossierContext()

	got := BuildServiceStoryResponse("workload:sample-service-api", workloadContext)

	identity := querycontract.MapValue(got, "service_identity")
	if got, want := querycontract.StringVal(identity, "service_id"), "workload:sample-service-api"; got != want {
		t.Fatalf("service_identity.service_id = %q, want %q", got, want)
	}
	if got, want := querycontract.StringVal(identity, "repo_id"), "repo-sample-service-api"; got != want {
		t.Fatalf("service_identity.repo_id = %q, want %q", got, want)
	}

	apiSurface := querycontract.MapValue(got, "api_surface")
	if got, want := querycontract.IntVal(apiSurface, "endpoint_count"), 2; got != want {
		t.Fatalf("api_surface.endpoint_count = %d, want %d", got, want)
	}
	endpoints := querycontract.MapSliceValue(apiSurface, "endpoints")
	if len(endpoints) != 2 {
		t.Fatalf("len(api_surface.endpoints) = %d, want 2", len(endpoints))
	}

	lanes := querycontract.MapSliceValue(got, "deployment_lanes")
	if len(lanes) != 2 {
		t.Fatalf("len(deployment_lanes) = %d, want dual deployment lanes: %#v", len(lanes), lanes)
	}
	gotLaneTypes := []string{querycontract.StringVal(lanes[0], "lane_type"), querycontract.StringVal(lanes[1], "lane_type")}
	wantLaneTypes := []string{"ecs_terraform", "k8s_gitops"}
	if !reflect.DeepEqual(gotLaneTypes, wantLaneTypes) {
		t.Fatalf("deployment lane types = %#v, want %#v", gotLaneTypes, wantLaneTypes)
	}

	upstream := querycontract.MapSliceValue(got, "upstream_dependencies")
	if len(upstream) != 4 {
		t.Fatalf("len(upstream_dependencies) = %d, want 4", len(upstream))
	}
	if got, want := querycontract.StringVal(upstream[0], "resolved_id"), "resolved-gitops"; got != want {
		t.Fatalf("upstream_dependencies[0].resolved_id = %q, want %q", got, want)
	}

	downstream := querycontract.MapValue(got, "downstream_consumers")
	if got, want := querycontract.IntVal(downstream, "graph_dependent_count"), 1; got != want {
		t.Fatalf("downstream_consumers.graph_dependent_count = %d, want %d", got, want)
	}
	if got, want := querycontract.IntVal(downstream, "content_consumer_count"), 1; got != want {
		t.Fatalf("downstream_consumers.content_consumer_count = %d, want %d", got, want)
	}

	graph := querycontract.MapValue(got, "evidence_graph")
	edges := querycontract.MapSliceValue(graph, "edges")
	if len(edges) != 4 {
		t.Fatalf("len(evidence_graph.edges) = %d, want 2 deployment and 2 runtime edges", len(edges))
	}
	deploymentEdges := 0
	runtimeEdges := 0
	for _, edge := range edges {
		if querycontract.StringVal(edge, "relationship_type") == "RUNS_AS" {
			runtimeEdges++
			continue
		}
		deploymentEdges++
		if querycontract.StringVal(edge, "resolved_id") == "" {
			t.Fatalf("evidence_graph edge missing resolved_id: %#v", edge)
		}
	}
	if deploymentEdges != 2 || runtimeEdges != 2 {
		t.Fatalf("evidence graph edge roles = deployment:%d runtime:%d, want 2/2", deploymentEdges, runtimeEdges)
	}

	limits := querycontract.MapValue(got, "result_limits")
	if got, want := limits["truncated"], false; got != want {
		t.Fatalf("result_limits.truncated = %#v, want false", got)
	}
}

func TestBuildServiceStoryResponseKeepsEmptyDossierSections(t *testing.T) {
	t.Parallel()

	got := BuildServiceStoryResponse("empty-service", map[string]any{
		"id":        "workload:empty-service",
		"name":      "empty-service",
		"kind":      "service",
		"repo_id":   "repo-empty",
		"repo_name": "empty-service",
		"instances": []map[string]any{},
	})

	for _, key := range []string{
		"service_identity",
		"api_surface",
		"deployment_lanes",
		"upstream_dependencies",
		"downstream_consumers",
		"evidence_graph",
		"result_limits",
	} {
		if _, ok := got[key]; !ok {
			t.Fatalf("response missing empty dossier key %q: %#v", key, got)
		}
	}
	if got, want := querycontract.IntVal(querycontract.MapValue(got, "api_surface"), "endpoint_count"), 0; got != want {
		t.Fatalf("empty api_surface.endpoint_count = %d, want %d", got, want)
	}
	if lanes := querycontract.MapSliceValue(got, "deployment_lanes"); len(lanes) != 0 {
		t.Fatalf("empty deployment_lanes = %#v, want none", lanes)
	}
}

func TestBuildServiceStoryResponseHandlesSingleDeploymentLane(t *testing.T) {
	t.Parallel()

	got := BuildServiceStoryResponse("payments-api", map[string]any{
		"id":        "workload:payments-api",
		"name":      "payments-api",
		"kind":      "service",
		"repo_id":   "repo-payments-api",
		"repo_name": "payments-api",
		"instances": []map[string]any{
			{
				"instance_id":   "workload-instance:payments-api:prod",
				"platform_name": "payments-prod",
				"platform_kind": "argocd_application",
				"environment":   "production",
			},
		},
	})

	lanes := querycontract.MapSliceValue(got, "deployment_lanes")
	if len(lanes) != 1 {
		t.Fatalf("len(deployment_lanes) = %d, want 1: %#v", len(lanes), lanes)
	}
	if got, want := querycontract.StringVal(lanes[0], "lane_type"), "k8s_gitops"; got != want {
		t.Fatalf("deployment_lanes[0].lane_type = %q, want %q", got, want)
	}
}

func TestBuildServiceStoryResponseCarriesLiveKubernetesBlock(t *testing.T) {
	t.Parallel()

	live := map[string]any{"status": "attached", "count": 1}
	withLive := BuildServiceStoryResponse("svc", map[string]any{
		"id": "workload:svc", "name": "svc", "kind": "service", "repo_id": "repo-a",
		"live_kubernetes": live,
	})
	if got := querycontract.MapValue(withLive, "live_kubernetes"); !reflect.DeepEqual(got, live) {
		t.Fatalf("live_kubernetes = %#v, want the workload context block %#v", got, live)
	}
	without := BuildServiceStoryResponse("svc", map[string]any{"id": "workload:svc", "name": "svc", "kind": "service"})
	if _, ok := without["live_kubernetes"]; ok {
		t.Fatalf("live_kubernetes present without a workload context block: %#v", without["live_kubernetes"])
	}
}

func TestBuildServiceStoryResponseCarriesObservabilityAndIncidentsBlocks(t *testing.T) {
	t.Parallel()

	obs := map[string]any{"status": "attached", "count": 2, "firing_alert_count": 1}
	inc := map[string]any{"status": "attached", "count": 1}
	withBlocks := BuildServiceStoryResponse("svc", map[string]any{
		"id": "workload:svc", "name": "svc", "kind": "service", "repo_id": "repo-a",
		"observability": obs,
		"incidents":     inc,
	})
	if got := querycontract.MapValue(withBlocks, "observability"); !reflect.DeepEqual(got, obs) {
		t.Fatalf("observability = %#v, want %#v", got, obs)
	}
	if got := querycontract.MapValue(withBlocks, "incidents"); !reflect.DeepEqual(got, inc) {
		t.Fatalf("incidents = %#v, want %#v", got, inc)
	}
	without := BuildServiceStoryResponse("svc", map[string]any{"id": "workload:svc", "name": "svc", "kind": "service"})
	if _, ok := without["observability"]; ok {
		t.Fatalf("observability present without workload context block: %#v", without["observability"])
	}
	if _, ok := without["incidents"]; ok {
		t.Fatalf("incidents present without workload context block: %#v", without["incidents"])
	}
}

func TestBuildServiceStoryOverviewDerivesLiveAndDeploymentEvidenceTruthfully(t *testing.T) {
	t.Parallel()

	// Target workload's own live Kubernetes object (map form) derives runtime_confirmed.
	liveOwned := BuildServiceStoryResponse("payments", map[string]any{
		"id":      "workload:payments",
		"name":    "payments",
		"kind":    "service",
		"repo_id": "repository:r_1",
		"live_kubernetes": map[string]any{
			"status": "attached",
			"count":  1,
			"objects": []map[string]any{
				{"workload_id": "workload:payments", "name": "payments-deploy"},
			},
		},
	})
	overview := querycontract.MapValue(liveOwned, "deployment_overview")
	if got := querycontract.StringVal(overview, "deployment_truth_tier"); got != "runtime_confirmed" {
		t.Fatalf("owned live_kubernetes deployment_truth_tier = %q, want runtime_confirmed (overview=%#v)", got, overview)
	}

	// Typed kubernetes.ResourceRow slice (as LiveSection.Map() emits in production) also derives runtime_confirmed.
	liveTyped := BuildServiceStoryResponse("payments", map[string]any{
		"id":      "workload:payments",
		"name":    "payments",
		"kind":    "service",
		"repo_id": "repository:r_1",
		"live_kubernetes": map[string]any{
			"status": "attached",
			"count":  1,
			"objects": []kubernetes.ResourceRow{
				{WorkloadID: "workload:payments", Name: "payments"},
			},
		},
	})
	if got := querycontract.StringVal(querycontract.MapValue(liveTyped, "deployment_overview"), "deployment_truth_tier"); got != "runtime_confirmed" {
		t.Fatalf("typed live_kubernetes deployment_truth_tier = %q, want runtime_confirmed", got)
	}

	// Sibling live workload in the same repo MUST NOT promote this service to runtime_confirmed (P2-6).
	siblingLive := BuildServiceStoryResponse("payments", map[string]any{
		"id":      "workload:payments",
		"name":    "payments",
		"kind":    "service",
		"repo_id": "repository:r_1",
		"live_kubernetes": map[string]any{
			"status": "attached",
			"count":  2,
			"objects": []kubernetes.ResourceRow{
				{WorkloadID: "workload:billing-sibling", Name: "billing-sibling"},
			},
		},
	})
	if got := querycontract.StringVal(querycontract.MapValue(siblingLive, "deployment_overview"), "deployment_truth_tier"); got == "runtime_confirmed" {
		t.Fatalf("sibling live workload must not claim runtime_confirmed: %#v", siblingLive["deployment_overview"])
	}

	// Count-only live_kubernetes without matching target objects must not claim runtime_confirmed.
	unscopedLive := BuildServiceStoryResponse("payments", map[string]any{
		"id":              "workload:payments",
		"name":            "payments",
		"kind":            "service",
		"repo_id":         "repository:r_1",
		"live_kubernetes": map[string]any{"status": "attached", "count": 2},
	})
	if got := querycontract.StringVal(querycontract.MapValue(unscopedLive, "deployment_overview"), "deployment_truth_tier"); got == "runtime_confirmed" {
		t.Fatalf("unscoped live_kubernetes without matching target object must not claim runtime_confirmed: %#v", unscopedLive["deployment_overview"])
	}

	// Run-only CI correlations (no deployments) MUST NOT claim hasDeploymentSources / config_only (P2-6).
	runOnlyCI := BuildServiceStoryResponse("payments", map[string]any{
		"id":      "workload:payments",
		"name":    "payments",
		"kind":    "service",
		"repo_id": "repository:r_1",
		"ci_cd_evidence": map[string]any{
			"live_run_correlations": map[string]any{"state": "present", "count": 3},
		},
	})
	if got := querycontract.StringVal(querycontract.MapValue(runOnlyCI, "deployment_overview"), "deployment_truth_tier"); got != "" {
		t.Fatalf("run-only ci_cd_evidence deployment_truth_tier = %q, want empty (not config_only)", got)
	}

	// Actual ci.deployment_event deployments derive config_only when no instances exist.
	deployEvents := BuildServiceStoryResponse("payments", map[string]any{
		"id":      "workload:payments",
		"name":    "payments",
		"kind":    "service",
		"repo_id": "repository:r_1",
		"ci_cd_evidence": map[string]any{
			"deployments": []map[string]any{{"deployment_id": "dep-1", "environment": "prod"}},
		},
	})
	depOverview := querycontract.MapValue(deployEvents, "deployment_overview")
	if got := querycontract.StringVal(depOverview, "deployment_truth_tier"); got != "config_only" {
		t.Fatalf("ci_cd_evidence deployments deployment_truth_tier = %q, want config_only (overview=%#v)", got, depOverview)
	}

	// Neither live nor deployment sources nor instances -> no tier (never hardcoded true).
	none := BuildServiceStoryResponse("payments", map[string]any{
		"id":      "workload:payments",
		"name":    "payments",
		"kind":    "service",
		"repo_id": "repository:r_1",
	})
	noneOverview := querycontract.MapValue(none, "deployment_overview")
	if got := querycontract.StringVal(noneOverview, "deployment_truth_tier"); got == "runtime_confirmed" {
		t.Fatalf("empty service must not claim runtime_confirmed: %#v", noneOverview)
	}
}

func TestBuildServiceStoryResponseSurfacesSupplyChainPosture(t *testing.T) {
	t.Parallel()

	posture := map[string]any{
		"repository_id": "repository:r_1",
		"dependabot_alerts": map[string]any{
			"total": 4,
			"open":  2,
		},
		"code_scanning_alerts": map[string]any{
			"total": 3,
			"open":  1,
		},
		"secret_scanning_alerts": map[string]any{
			"total":         1,
			"open":          1,
			"active":        1,
			"metadata_only": true,
		},
		"cve_impact": map[string]any{
			"total_findings":     5,
			"kev_findings":       1,
			"reachable_findings": 2,
		},
		"package_dependencies": map[string]any{
			"total_components": 42,
		},
	}
	resp := BuildServiceStoryResponse("payments", map[string]any{
		"id":                   "workload:payments",
		"name":                 "payments",
		"kind":                 "service",
		"repo_id":              "repository:r_1",
		"supply_chain_posture": posture,
	})
	gotPosture := querycontract.MapValue(resp, "supply_chain_posture")
	if !reflect.DeepEqual(gotPosture, posture) {
		t.Fatalf("supply_chain_posture = %#v, want %#v", gotPosture, posture)
	}
	secAlerts := querycontract.MapValue(gotPosture, "secret_scanning_alerts")
	if secAlerts["metadata_only"] != true {
		t.Fatalf("secret_scanning_alerts.metadata_only = %v, want true", secAlerts["metadata_only"])
	}
	sections := querycontract.MapSliceValue(resp, "story_sections")
	foundSection := false
	for _, s := range sections {
		if querycontract.StringVal(s, "title") == "supply_chain_posture" {
			foundSection = true
		}
	}
	if !foundSection {
		t.Fatalf("expected supply_chain_posture section in story_sections: %#v", sections)
	}
}
