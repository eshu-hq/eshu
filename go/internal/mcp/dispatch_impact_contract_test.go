// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
	impacttools "github.com/eshu-hq/eshu/go/internal/mcp/impact"
)

// impactRouteTools lists every tool the impact child package owns.
var impactRouteTools = []string{
	"trace_deployment_chain",
	"investigate_deployment_config",
	"find_blast_radius",
	"find_change_surface",
	"investigate_contract_impact",
	"investigate_change_surface",
	"trace_resource_to_code",
	"explain_dependency_path",
	"trace_exposure_path",
	"investigate_host_blast_radius",
}

func TestResolveRouteUsesExactImpactChildRequests(t *testing.T) {
	t.Parallel()

	argumentCases := []struct {
		name string
		args map[string]any
	}{
		{name: "nil", args: nil},
		{name: "empty", args: map[string]any{}},
		{name: "populated", args: map[string]any{
			"service_name":  "checkout",
			"workload_id":   "workload:checkout",
			"environment":   "prod",
			"target":        "payments-db",
			"target_type":   "resource",
			"start":         "arn:aws:s3:::checkout-bucket",
			"source":        "ingress-gateway",
			"repo_id":       "repo-any",
			"changed_paths": []any{"a.tf"},
			"direct_only":   false,
			"max_depth":     float64(3),
			"limit":         float64(7),
			"offset":        float64(5),
		}},
		{name: "malformed", args: map[string]any{
			"service_name": 42,
			"target":       nil,
			"limit":        "25",
			"max_depth":    true,
			"direct_only":  "yes",
			"environment":  []string{"prod"},
		}},
	}

	for _, tool := range impactRouteTools {
		for _, tt := range argumentCases {
			got, err := resolveRoute(tool, tt.args)
			if err != nil {
				t.Fatalf("resolveRoute(%s, %s) error = %v, want nil", tool, tt.name, err)
			}
			request, handled := impacttools.Route(tool, routecontract.Arguments(tt.args))
			if !handled {
				t.Fatalf("child Route(%s) handled = false, want true", tool)
			}
			want := &routecontract.Request{
				Method: request.Method,
				Path:   request.Path,
				Body:   request.Body,
				Query:  request.Query,
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("resolveRoute(%s, %s) = %#v, want child request %#v", tool, tt.name, got, want)
			}
		}
	}
}

// TestImpactDispatchKeepsEveryBodyKey proves each family tool's method,
// path, and full body survive the adapter boundary, asserted against literal
// expectations rather than against the child selector: the parity test above
// builds both of its sides from that selector, so it cannot notice a key the
// child itself dropped, misspelled, or defaulted differently. Every key
// carries a distinct populated value so two swapped keys cannot pass on a
// shared one.
func TestImpactDispatchKeepsEveryBodyKey(t *testing.T) {
	t.Parallel()

	args := map[string]any{
		"service_name":                 "billing",
		"workload_id":                  "workload:billing",
		"environment":                  "prod",
		"direct_only":                  false,
		"max_depth":                    float64(3),
		"include_related_module_usage": true,
		"target":                       "payments-db",
		"target_type":                  "resource",
		"resource_id":                  "res-42",
		"module_id":                    "mod-7",
		"topic":                        "charges",
		"repo_id":                      "repo-any",
		"provider_repo_id":             "repo-provider",
		"consumer_repo_id":             "repo-consumer",
		"family":                       "http",
		"route":                        "/v1/charge",
		"method":                       "POST",
		"changed_paths":                []any{"a.tf", "b.tf"},
		"start":                        "arn:aws:s3:::checkout-bucket",
		"source":                       "ingress-gateway",
		"source_entity_id":             "entity-9",
		"uid":                          "host-uid-1",
		"arn":                          "arn:aws:ec2:us-east-1:111:instance/i-1",
		"instance_id":                  "i-1",
		"hostname":                     "edge-1",
		"limit":                        float64(7),
		"offset":                       float64(5),
	}

	wantBodies := map[string]map[string]any{
		"trace_deployment_chain": {
			"service_name":                 "billing",
			"direct_only":                  false,
			"max_depth":                    3,
			"include_related_module_usage": true,
			"evidence_detail":              "handles",
		},
		"investigate_deployment_config": {
			"service_name": "billing", "workload_id": "workload:billing",
			"environment": "prod", "limit": 7, "offset": 5,
		},
		"find_blast_radius": {
			"target": "payments-db", "target_type": "resource", "limit": 7,
			"offset": 5,
		},
		"find_change_surface": {
			"target": "payments-db", "environment": "prod", "limit": 7,
			"offset": 5,
		},
		"investigate_contract_impact": {
			"family": "http", "provider_repo_id": "repo-provider",
			"consumer_repo_id": "repo-consumer", "repo_id": "repo-any",
			"route": "/v1/charge", "topic": "charges",
			"service_name": "billing", "method": "POST", "limit": 7,
			"offset": 5,
		},
		"investigate_change_surface": {
			"target": "payments-db", "target_type": "resource",
			"service_name": "billing", "workload_id": "workload:billing",
			"resource_id": "res-42", "module_id": "mod-7",
			"topic": "charges", "repo_id": "repo-any",
			"changed_paths": []any{"a.tf", "b.tf"}, "environment": "prod",
			"max_depth": 3, "limit": 7, "offset": 5,
		},
		"trace_resource_to_code": {
			"start": "arn:aws:s3:::checkout-bucket", "environment": "prod",
			"max_depth": 3, "limit": 7, "offset": 5,
		},
		"trace_exposure_path": {
			"source": "ingress-gateway", "source_entity_id": "entity-9",
			"repo_id": "repo-any", "max_depth": 3,
		},
		"investigate_host_blast_radius": {
			"uid": "host-uid-1", "arn": "arn:aws:ec2:us-east-1:111:instance/i-1",
			"instance_id": "i-1", "hostname": "edge-1", "limit": 7,
			"offset": 5,
		},
	}
	wantPaths := map[string]string{
		"trace_deployment_chain":        "/api/v0/impact/trace-deployment-chain",
		"investigate_deployment_config": "/api/v0/impact/deployment-config-influence",
		"find_blast_radius":             "/api/v0/impact/blast-radius",
		"find_change_surface":           "/api/v0/impact/change-surface",
		"investigate_contract_impact":   "/api/v0/impact/contracts",
		"investigate_change_surface":    "/api/v0/impact/change-surface/investigate",
		"trace_resource_to_code":        "/api/v0/impact/trace-resource-to-code",
		"explain_dependency_path":       "/api/v0/impact/explain-dependency-path",
		"trace_exposure_path":           "/api/v0/impact/trace-exposure-path",
		"investigate_host_blast_radius": "/api/v0/impact/host-blast-radius",
	}

	for tool, wantBody := range wantBodies {
		got, err := resolveRoute(tool, args)
		if err != nil {
			t.Fatalf("resolveRoute(%s) error = %v, want nil", tool, err)
		}
		if got.Method != "POST" {
			t.Errorf("%s method = %q, want POST", tool, got.Method)
		}
		if got.Path != wantPaths[tool] {
			t.Errorf("%s path = %q, want %q", tool, got.Path, wantPaths[tool])
		}
		if got.Query != nil {
			t.Errorf("%s query = %#v, want nil", tool, got.Query)
		}
		body, ok := got.Body.(map[string]any)
		if !ok {
			t.Fatalf("%s body type = %T, want map[string]any", tool, got.Body)
		}
		if n, wantN := len(body), len(wantBody); n != wantN {
			t.Fatalf("%s body carries %d keys (%#v), want %d", tool, n, body, wantN)
		}
		for key, want := range wantBody {
			value, present := body[key]
			if !present {
				t.Errorf("%s dispatch dropped %q entirely", tool, key)
				continue
			}
			if !reflect.DeepEqual(value, want) {
				t.Errorf("%s body[%s] = %#v, want %#v", tool, key, value, want)
			}
		}
	}

	// explain_dependency_path forwards the caller's argument map unchanged.
	// Its tool schema is closed (additionalProperties:false) because the
	// handler strict-decodes, so pin the pass-through with the declared
	// fields only: an undeclared key is forwarded verbatim too and then
	// answers 400 at the route (TestExplainDependencyPathStrictDecode*
	// in query/impact), it is no longer a permitted wire shape here.
	declared := map[string]any{
		"source":      "ingress-gateway",
		"target":      "payments-db",
		"environment": "prod",
	}
	got, err := resolveRoute("explain_dependency_path", declared)
	if err != nil {
		t.Fatalf("resolveRoute(explain_dependency_path) error = %v, want nil", err)
	}
	if got.Path != wantPaths["explain_dependency_path"] {
		t.Errorf("explain_dependency_path path = %q, want %q", got.Path, wantPaths["explain_dependency_path"])
	}
	passBody, ok := got.Body.(map[string]any)
	if !ok {
		t.Fatalf("explain_dependency_path body type = %T, want map[string]any", got.Body)
	}
	if !reflect.DeepEqual(passBody, declared) {
		t.Fatalf("explain_dependency_path body = %#v, want the argument map unchanged", passBody)
	}
	// DeepEqual alone would still pass if the adapter started copying the map.
	// routes.go and the package README both state that this route's
	// body ALIASES the caller's map rather than copying it, so pin the aliasing
	// itself: a write through the returned body must be visible in the caller's
	// map. Mutate and restore so the surrounding assertions stay unaffected.
	const aliasProbeKey = "__alias_probe__"
	passBody[aliasProbeKey] = struct{}{}
	if _, aliased := declared[aliasProbeKey]; !aliased {
		t.Fatalf("explain_dependency_path body does not alias the caller's map; a write through the body was not visible in args, but routes.go and the package docs promise aliasing")
	}
	delete(passBody, aliasProbeKey)
}

// TestResolveRouteStillOwnsItsArmsAfterImpactExtraction proves the adapter
// consulted in resolveRoute's default case claims only this family, leaving
// every delegation and switch arm answered as before, and that an unknown
// tool still resolves to an error rather than a nil route.
func TestResolveRouteStillOwnsItsArmsAfterImpactExtraction(t *testing.T) {
	t.Parallel()

	for _, tool := range []string{
		"compare_environments",
		"get_ecosystem_overview",
		"get_repository_coverage",
		"find_infra_resources",
		"analyze_infra_relationships",
		"find_code",
		"find_symbol",
		"list_kubernetes_correlations",
		"investigate_resource",
		"trace_route_callers",
		"list_relationship_edges",
	} {
		if _, handled := impactRoute(tool, map[string]any{}); handled {
			t.Errorf("impactRoute(%s) handled = true, want false", tool)
		}
		args := map[string]any{}
		if tool == "get_repository_coverage" {
			// An empty path id is refused before dispatch (#8772).
			args["repo_id"] = "repo-1"
		}
		got, err := resolveRoute(tool, args)
		if err != nil {
			t.Errorf("resolveRoute(%s) error = %v, want nil", tool, err)
			continue
		}
		if got == nil {
			t.Errorf("resolveRoute(%s) = nil, want a route", tool)
		}
	}

	if _, err := resolveRoute("not_a_tool", map[string]any{}); err == nil {
		t.Fatal("resolveRoute(not_a_tool) error = nil, want an unknown-tool error")
	}
}

// TestImpactRouteRejectsNonFamilyTools mutation-proves the child selector
// through the adapter: each owned name is claimed, and near-miss names are
// not.
func TestImpactRouteRejectsNonFamilyTools(t *testing.T) {
	t.Parallel()

	for _, tool := range impactRouteTools {
		if _, handled := impactRoute(tool, map[string]any{}); !handled {
			t.Errorf("impactRoute(%s) handled = false, want true", tool)
		}
	}
	for _, tool := range []string{
		"",
		"trace_deployment",
		"trace_deployment_chains",
		"find_blast",
		"blast_radius",
		"change_surface",
		"find_change_surfaces",
		"investigate_change",
		"explain_dependency",
		"trace_exposure",
		"trace_resource",
		"TRACE_DEPLOYMENT_CHAIN",
		"not_a_tool",
	} {
		if _, handled := impactRoute(tool, map[string]any{}); handled {
			t.Errorf("impactRoute(%q) handled = true, want false", tool)
		}
	}
}
