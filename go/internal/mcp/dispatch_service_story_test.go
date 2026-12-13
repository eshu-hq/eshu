// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/answer"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
)

func TestResolveRouteMapsQualifiedServiceIDToServicePath(t *testing.T) {
	t.Parallel()

	route, err := resolveRoute("get_service_context", map[string]any{
		"workload_id": "workload:sample-service-api",
		"environment": "prod",
	})
	if err != nil {
		t.Fatalf("resolveRoute() error = %v, want nil", err)
	}
	if got, want := route.Path, "/api/v0/services/workload:sample-service-api/context"; got != want {
		t.Fatalf("route.Path = %q, want %q", got, want)
	}
	if got, want := route.Query["environment"], "prod"; got != want {
		t.Fatalf("route.Query[environment] = %#v, want %#v", got, want)
	}
}

func TestResolveRouteMapsServiceStoryQualifiedIDToExactSelector(t *testing.T) {
	t.Parallel()

	route, err := resolveRoute("get_service_story", map[string]any{
		"workload_id": "workload:sample-service-api",
		"environment": "prod",
	})
	if err != nil {
		t.Fatalf("resolveRoute() error = %v, want nil", err)
	}
	if got, want := route.Path, "/api/v0/services/workload:sample-service-api/story"; got != want {
		t.Fatalf("route.Path = %q, want %q", got, want)
	}
	if got, want := route.Query["service_id"], "workload:sample-service-api"; got != want {
		t.Fatalf("route.Query[service_id] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["environment"], "prod"; got != want {
		t.Fatalf("route.Query[environment] = %#v, want %#v", got, want)
	}
}

func TestResolveRouteMapsServiceStoryCatalogIDAsNameSelector(t *testing.T) {
	t.Parallel()

	route, err := resolveRoute("get_service_story", map[string]any{
		"workload_id": "service:sample-service-api",
	})
	if err != nil {
		t.Fatalf("resolveRoute() error = %v, want nil", err)
	}
	if got, want := route.Path, "/api/v0/services/sample-service-api/story"; got != want {
		t.Fatalf("route.Path = %q, want %q", got, want)
	}
	if got := route.Query["service_id"]; got != "" {
		t.Fatalf("route.Query[service_id] = %#v, want empty for catalog service id", got)
	}
}

func TestResolveRouteMapsServiceStoryRepositoryScopedServiceName(t *testing.T) {
	t.Parallel()

	route, err := resolveRoute("get_service_story", map[string]any{
		"service_name":  "sample-service-api",
		"repository_id": "repository:r_sample",
		"environment":   "prod",
	})
	if err != nil {
		t.Fatalf("resolveRoute() error = %v, want nil", err)
	}
	if got, want := route.Path, "/api/v0/services/sample-service-api/story"; got != want {
		t.Fatalf("route.Path = %q, want %q", got, want)
	}
	if got, want := route.Query["repo"], "repository:r_sample"; got != want {
		t.Fatalf("route.Query[repo] = %#v, want %#v", got, want)
	}
	if got, want := route.Query["environment"], "prod"; got != want {
		t.Fatalf("route.Query[environment] = %#v, want %#v", got, want)
	}
	if got := route.Query["service_id"]; got != "" {
		t.Fatalf("route.Query[service_id] = %#v, want empty for service-name selector", got)
	}
}

func TestDispatchToolServiceContextRejectsServiceNameSelector(t *testing.T) {
	t.Parallel()

	result, err := dispatchTool(
		context.Background(),
		http.NewServeMux(),
		"get_service_context",
		map[string]any{"service_name": "sample-service-api"},
		"",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err == nil {
		t.Fatalf("dispatchTool() error = nil, result = %#v; want workload_id selector error", result)
	}
	want := "get_service_context requires workload_id"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("dispatchTool() error = %q, want %q", err, want)
	}
}

func TestDispatchToolServiceStoryRepositoryScopedServiceName(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/services/sample-service-api/story", func(w http.ResponseWriter, r *http.Request) {
		if got, want := r.Header.Get("Accept"), query.EnvelopeMIMEType; got != want {
			t.Fatalf("Accept = %q, want %q", got, want)
		}
		if got, want := r.URL.Query().Get("repo"), "repository:r_sample"; got != want {
			t.Fatalf("repo query = %q, want %q", got, want)
		}
		if got, want := r.URL.Query().Get("environment"), "prod"; got != want {
			t.Fatalf("environment query = %q, want %q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"service_identity": map[string]any{
					"service_id": "workload:sample-service-api",
					"repo_id":    "repository:r_sample",
				},
			},
			"truth": map[string]any{
				"level":      "exact",
				"capability": "platform_impact.context_overview",
				"profile":    "production",
				"basis":      "hybrid",
				"freshness":  map[string]any{"state": "fresh"},
			},
			"error": nil,
		})
	})

	result, err := dispatchTool(
		context.Background(),
		mux,
		"get_service_story",
		map[string]any{
			"service_name":  "sample-service-api",
			"repository_id": "repository:r_sample",
			"environment":   "prod",
		},
		"",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err != nil {
		t.Fatalf("dispatchTool() error = %v, want nil", err)
	}
	if result.Envelope == nil {
		t.Fatal("dispatchTool() envelope is nil, want structured service story envelope")
	}
	data, ok := result.Envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("envelope data type = %T, want map[string]any", result.Envelope.Data)
	}
	identity := mcpMapValue(data, "service_identity")
	if got, want := query.StringVal(identity, "repo_id"), "repository:r_sample"; got != want {
		t.Fatalf("service_identity.repo_id = %q, want %q", got, want)
	}
}

func TestDispatchToolServiceStoryPreservesSpecCountConsistency(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/services/workload:sample-service-api/story", func(w http.ResponseWriter, r *http.Request) {
		if got, want := r.Header.Get("Accept"), query.EnvelopeMIMEType; got != want {
			t.Fatalf("Accept = %q, want %q", got, want)
		}
		if got, want := r.URL.Query().Get("service_id"), "workload:sample-service-api"; got != want {
			t.Fatalf("service_id query = %q, want %q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"api_surface":      map[string]any{"spec_count": 2, "spec_paths": []string{"openapi.yaml", "admin.yaml"}},
				"deployment_lanes": []map[string]any{{"lane_type": "k8s_gitops"}},
				"evidence_graph":   map[string]any{"edges": []map[string]any{{"resolved_id": "resolved-gitops"}}},
				"service_identity": map[string]any{"service_id": "workload:sample-service-api"},
				"support_overview": map[string]any{"spec_count": 2},
			},
			"truth": map[string]any{
				"level":      "exact",
				"capability": "platform_impact.context_overview",
				"profile":    "production",
				"basis":      "hybrid",
				"freshness":  map[string]any{"state": "fresh"},
			},
			"error": nil,
		})
	})

	result, err := dispatchTool(
		context.Background(),
		mux,
		"get_service_story",
		map[string]any{"workload_id": "workload:sample-service-api"},
		"",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err != nil {
		t.Fatalf("dispatchTool() error = %v, want nil", err)
	}
	if result.Envelope == nil {
		t.Fatal("dispatchTool() envelope is nil, want structured service story envelope")
	}
	data, ok := result.Envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("envelope data type = %T, want map[string]any", result.Envelope.Data)
	}
	apiSurface := mcpMapValue(data, "api_surface")
	supportOverview := mcpMapValue(data, "support_overview")
	if got, want := query.IntVal(apiSurface, "spec_count"), 2; got != want {
		t.Fatalf("api_surface.spec_count = %d, want %d", got, want)
	}
	if got, want := query.IntVal(supportOverview, "spec_count"), query.IntVal(apiSurface, "spec_count"); got != want {
		t.Fatalf("support_overview.spec_count = %d, want api_surface.spec_count %d", got, want)
	}
}

func TestDispatchToolServiceStorySpecCountsMatchQueryReadback(t *testing.T) {
	t.Parallel()

	handler := &query.EntityHandler{
		Neo4j:   mcpServiceStorySpecCountGraphReader{t: t},
		Content: mcpNoopContentStore{},
		Profile: query.ProfileProduction,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	result, err := dispatchTool(
		context.Background(),
		mux,
		"get_service_story",
		map[string]any{"workload_id": "workload:sample-service-api"},
		"",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err != nil {
		t.Fatalf("dispatchTool() error = %v, want nil", err)
	}
	if result.Envelope == nil {
		t.Fatal("dispatchTool() envelope is nil, want structured service story envelope")
	}
	data, ok := result.Envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("envelope data type = %T, want map[string]any", result.Envelope.Data)
	}
	apiSurface := mcpMapValue(data, "api_surface")
	supportOverview := mcpMapValue(data, "support_overview")
	if got, want := query.IntVal(apiSurface, "spec_count"), 2; got != want {
		t.Fatalf("api_surface.spec_count = %d, want %d", got, want)
	}
	if got, want := query.IntVal(supportOverview, "spec_count"), 2; got != want {
		t.Fatalf("support_overview.spec_count = %d, want api_surface.spec_count %d", got, want)
	}
}

type mcpServiceStorySpecCountGraphReader struct {
	t *testing.T
}

func (g mcpServiceStorySpecCountGraphReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	switch {
	case strings.Contains(cypher, "MATCH (w:Workload {id: $workload_id})<-[:DEFINES]-(r:Repository)"):
		return []map[string]any{{
			"repo_id": "repo-sample-service-api", "repo_name": "sample-service-api",
		}}, nil
	case strings.Contains(cypher, "w.id = $service_id"):
		if got, want := params["service_id"], "workload:sample-service-api"; got != want {
			g.t.Fatalf("params[service_id] = %#v, want %q", got, want)
		}
		return []map[string]any{{
			"id":        "workload:sample-service-api",
			"name":      "sample-service-api",
			"kind":      "service",
			"repo_id":   "repo-sample-service-api",
			"repo_name": "sample-service-api",
		}}, nil
	case strings.Contains(cypher, "w.name = $service_name"):
		if got, want := params["service_name"], "sample-service-api"; got != want {
			g.t.Fatalf("params[service_name] = %#v, want %q", got, want)
		}
		return []map[string]any{{
			"id":        "workload:sample-service-api",
			"name":      "sample-service-api",
			"kind":      "service",
			"repo_id":   "repo-sample-service-api",
			"repo_name": "sample-service-api",
		}}, nil
	case strings.Contains(cypher, "RETURN count(endpoint) AS endpoint_count"):
		return []map[string]any{{"endpoint_count": 2}}, nil
	case strings.Contains(cypher, "endpoint.id AS endpoint_id"):
		if got, want := params["limit"], 50; got != want {
			g.t.Fatalf("params[limit] = %#v, want %d", got, want)
		}
		return []map[string]any{
			{
				"endpoint_id":     "endpoint:public",
				"path":            "/v1/orders",
				"methods":         []string{"GET"},
				"operation_ids":   []string{"listOrders"},
				"source_kinds":    []string{"openapi"},
				"source_paths":    []string{"openapi/public.yaml"},
				"spec_versions":   []string{"3.0.3"},
				"api_versions":    []string{"v1"},
				"evidence_source": "graph",
				"workload_id":     "workload:sample-service-api",
				"workload_name":   "sample-service-api",
			},
			{
				"endpoint_id":     "endpoint:admin",
				"path":            "/admin/health",
				"methods":         []string{"GET"},
				"operation_ids":   []string{"getHealth"},
				"source_kinds":    []string{"openapi"},
				"source_paths":    []string{"openapi/admin.yaml"},
				"spec_versions":   []string{"3.1.0"},
				"api_versions":    []string{"admin"},
				"evidence_source": "graph",
				"workload_id":     "workload:sample-service-api",
				"workload_name":   "sample-service-api",
			},
		}, nil
	default:
		return nil, nil
	}
}

func (g mcpServiceStorySpecCountGraphReader) RunSingle(
	_ context.Context,
	cypher string,
	_ map[string]any,
) (map[string]any, error) {
	if strings.Contains(cypher, "w.id = $workload_id") {
		return map[string]any{
			"id":        "workload:sample-service-api",
			"name":      "sample-service-api",
			"kind":      "service",
			"repo_id":   "repo-sample-service-api",
			"repo_name": "sample-service-api",
		}, nil
	}
	return nil, nil
}

func mcpMapValue(row map[string]any, key string) map[string]any {
	value, _ := row[key].(map[string]any)
	return value
}

func TestDispatchToolServiceStoryPreservesSupplyChainPostureAndMetadataOnly(t *testing.T) {
	t.Parallel()

	posture := supplyreadmodel.PostureSection{
		Status: "present",
		Dependabot: supplyreadmodel.DependabotPostureSummary{
			Total: 3, Open: 2, BySeverity: map[string]int{"high": 2, "medium": 1},
		},
		CodeScanning: supplyreadmodel.CodeScanningPostureSummary{
			Total: 2, Open: 1, BySeverity: map[string]int{"high": 1}, TopRules: []string{"go/sqli"},
		},
		SecretScanning: supplyreadmodel.SecretScanningPostureSummary{
			MetadataOnly: true, Total: 1, Open: 1,
			ByValidity: map[string]int{"active": 1}, BySecretType: map[string]int{"aws_access_key_id": 1},
		},
		CVEImpact: supplyreadmodel.CVEImpactPostureSummary{
			TotalFindings: 4, AffectedFindings: 3, KEVFindings: 1, ReachableFindings: 2,
			BySeverity: map[string]int{"critical": 1, "high": 3},
		},
		PackageSummary: supplyreadmodel.PackagePostureSummary{
			TotalComponents: 12, ByEcosystem: map[string]int{"npm": 12}, Truncated: true,
		},
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := service.BuildServiceStoryResponse("payments", map[string]any{
			"id":                   "workload:payments",
			"name":                 "payments",
			"kind":                 "service",
			"repo_id":              "repository:r_1",
			"repo_name":            "payments",
			"supply_chain_posture": posture.Map(),
		})
		truth := querycontract.BuildTruthEnvelope(
			querycontract.ProfileProduction,
			"platform_impact.context_overview",
			querycontract.TruthBasisHybrid,
			"resolved from service dossier and platform evidence",
		)
		truth.Omissions = querycontract.ApplyStoryEvidenceDetail(data, querycontract.QueryParam(r, "evidence_detail"))
		querycontract.WriteSuccess(w, r, http.StatusOK, answer.ServiceStoryAnswerData("payments", data, truth), truth)
	})

	result, err := dispatchTool(
		context.Background(),
		handler,
		"get_service_story",
		map[string]any{"service_name": "payments"},
		"",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err != nil {
		t.Fatalf("dispatchTool(get_service_story) error = %v", err)
	}
	data, _ := result.Envelope.Data.(map[string]any)
	gotPosture := mcpMapValue(data, "supply_chain_posture")
	if len(gotPosture) == 0 {
		t.Fatalf("get_service_story MCP envelope dropped supply_chain_posture: %#v", data)
	}
	cve := mcpMapValue(gotPosture, "cve_impact")
	if query.IntVal(cve, "kev_findings") != 1 || query.IntVal(cve, "reachable_findings") != 2 {
		t.Fatalf("supply_chain_posture.cve_impact = %#v, want kev=1 reachable=2", cve)
	}
	sec := mcpMapValue(gotPosture, "secret_scanning_alerts")
	if sec["metadata_only"] != true {
		t.Fatalf("secret_scanning_alerts.metadata_only = %#v, want true", sec["metadata_only"])
	}
	for _, forbidden := range []string{"raw_secret", "snippet", "sarif_message", "dismissed_comment"} {
		if _, leaked := sec[forbidden]; leaked {
			t.Fatalf("secret_scanning_alerts leaked forbidden field %q", forbidden)
		}
	}
}

func TestListAdvisoriesRejectsNonBooleanKEVThroughMCPDispatch(t *testing.T) {
	t.Parallel()

	called := false
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	_, err := dispatchTool(
		context.Background(),
		handler,
		"list_advisories",
		map[string]any{"kev": "true"},
		"",
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	if err == nil {
		t.Fatal("dispatchTool(list_advisories, kev=\"true\") error = nil, want validation error")
	}
	if called {
		t.Fatal("non-boolean kev must be rejected before calling HTTP backend")
	}
}

// mcpNoopContentStore lives in dispatch_service_story_noop_content_store_test.go,
// split out to keep this file under the repository's 500-line cap.
