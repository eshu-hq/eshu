// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impacttools

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

// populatedRouteCases gives every body key of every family tool a distinct
// populated value, so two keys swapped in a request builder fail the exact
// comparison instead of passing on a shared value. Numbers travel as float64
// in the arguments, the type JSON decoding hands MCP dispatch, and as Go int
// in the selected body.
var populatedRouteCases = []struct {
	tool     string
	path     string
	args     routecontract.Arguments
	wantBody map[string]any
}{
	{
		tool: "trace_deployment_chain",
		path: "/api/v0/impact/trace-deployment-chain",
		args: routecontract.Arguments{
			"service_name":                 "checkout",
			"direct_only":                  false,
			"max_depth":                    float64(3),
			"include_related_module_usage": true,
			"evidence_detail":              "handles",
			"sections":                     []any{"instances", "delivery_paths"},
			"unused_decoy":                 "ignored",
		},
		wantBody: map[string]any{
			"service_name":                 "checkout",
			"direct_only":                  false,
			"max_depth":                    3,
			"include_related_module_usage": true,
			"evidence_detail":              "handles",
			"sections":                     []any{"instances", "delivery_paths"},
		},
	},
	{
		tool: "investigate_deployment_config",
		path: "/api/v0/impact/deployment-config-influence",
		args: routecontract.Arguments{
			"service_name": "checkout",
			"workload_id":  "workload:checkout",
			"environment":  "prod",
			"limit":        float64(7),
			"offset":       float64(21),
			"unused_decoy": "ignored",
		},
		wantBody: map[string]any{
			"service_name": "checkout",
			"workload_id":  "workload:checkout",
			"environment":  "prod",
			"limit":        7,
			"offset":       21,
		},
	},
	{
		tool: "find_blast_radius",
		path: "/api/v0/impact/blast-radius",
		args: routecontract.Arguments{
			"target":       "payments-db",
			"target_type":  "resource",
			"limit":        float64(9),
			"offset":       float64(23),
			"unused_decoy": "ignored",
		},
		wantBody: map[string]any{
			"target":      "payments-db",
			"target_type": "resource",
			"limit":       9,
			"offset":      23,
		},
	},
	{
		tool: "find_change_surface",
		path: "/api/v0/impact/change-surface",
		args: routecontract.Arguments{
			"target":       "payments-db",
			"environment":  "staging",
			"limit":        float64(11),
			"offset":       float64(25),
			"unused_decoy": "ignored",
		},
		wantBody: map[string]any{
			"target":      "payments-db",
			"environment": "staging",
			"limit":       11,
			"offset":      25,
		},
	},
	{
		tool: "investigate_contract_impact",
		path: "/api/v0/impact/contracts",
		args: routecontract.Arguments{
			"family":           "http",
			"provider_repo_id": "repo-provider",
			"consumer_repo_id": "repo-consumer",
			"repo_id":          "repo-any",
			"route":            "/v1/charge",
			"topic":            "charges",
			"service_name":     "billing",
			"method":           "POST",
			"limit":            float64(13),
			"offset":           float64(27),
			"unused_decoy":     "ignored",
		},
		wantBody: map[string]any{
			"family":           "http",
			"provider_repo_id": "repo-provider",
			"consumer_repo_id": "repo-consumer",
			"repo_id":          "repo-any",
			"route":            "/v1/charge",
			"topic":            "charges",
			"service_name":     "billing",
			"method":           "POST",
			"limit":            13,
			"offset":           27,
		},
	},
	{
		tool: "investigate_change_surface",
		path: "/api/v0/impact/change-surface/investigate",
		args: routecontract.Arguments{
			"target":        "payments-db",
			"target_type":   "resource",
			"service_name":  "billing",
			"workload_id":   "workload:billing",
			"resource_id":   "res-42",
			"module_id":     "mod-7",
			"topic":         "charges",
			"repo_id":       "repo-any",
			"changed_paths": []any{"a.tf", "b.tf"},
			"environment":   "prod",
			"max_depth":     float64(2),
			"limit":         float64(15),
			"offset":        float64(5),
			"unused_decoy":  "ignored",
		},
		wantBody: map[string]any{
			"target":        "payments-db",
			"target_type":   "resource",
			"service_name":  "billing",
			"workload_id":   "workload:billing",
			"resource_id":   "res-42",
			"module_id":     "mod-7",
			"topic":         "charges",
			"repo_id":       "repo-any",
			"changed_paths": []any{"a.tf", "b.tf"},
			"environment":   "prod",
			"max_depth":     2,
			"limit":         15,
			"offset":        5,
		},
	},
	{
		tool: "trace_resource_to_code",
		path: "/api/v0/impact/trace-resource-to-code",
		args: routecontract.Arguments{
			"start":        "arn:aws:s3:::checkout-bucket",
			"environment":  "prod",
			"max_depth":    float64(6),
			"limit":        float64(17),
			"offset":       float64(29),
			"unused_decoy": "ignored",
		},
		wantBody: map[string]any{
			"start":       "arn:aws:s3:::checkout-bucket",
			"environment": "prod",
			"max_depth":   6,
			"limit":       17,
			"offset":      29,
		},
	},
	{
		tool: "trace_exposure_path",
		path: "/api/v0/impact/trace-exposure-path",
		args: routecontract.Arguments{
			"source":           "ingress-gateway",
			"source_entity_id": "entity-9",
			"repo_id":          "repo-any",
			"max_depth":        float64(4),
			"unused_decoy":     "ignored",
		},
		wantBody: map[string]any{
			"source":           "ingress-gateway",
			"source_entity_id": "entity-9",
			"repo_id":          "repo-any",
			"max_depth":        4,
		},
	},
	{
		tool: "investigate_host_blast_radius",
		path: "/api/v0/impact/host-blast-radius",
		args: routecontract.Arguments{
			"uid":          "host-uid-1",
			"arn":          "arn:aws:ec2:us-east-1:111:instance/i-1",
			"instance_id":  "i-1",
			"hostname":     "edge-1",
			"limit":        float64(7),
			"offset":       float64(31),
			"unused_decoy": "ignored",
		},
		wantBody: map[string]any{
			"uid":         "host-uid-1",
			"arn":         "arn:aws:ec2:us-east-1:111:instance/i-1",
			"instance_id": "i-1",
			"hostname":    "edge-1",
			"limit":       7,
			"offset":      31,
		},
	},
}

// defaultBodies is the exact body each selecting tool sends when the caller
// passes no arguments at all: every string key travels as an explicit empty
// string, every numeric default is the dispatcher's, direct_only defaults to
// true, and changed_paths travels as nil. explain_dependency_path is absent
// here because it forwards the argument map itself.
var defaultBodies = map[string]map[string]any{
	"trace_deployment_chain": {
		"service_name":                 "",
		"direct_only":                  true,
		"max_depth":                    0,
		"include_related_module_usage": false,
		"evidence_detail":              "handles",
	},
	"investigate_deployment_config": {
		"service_name": "", "workload_id": "", "environment": "", "limit": 25, "offset": 0,
	},
	"find_blast_radius": {
		"target": "", "target_type": "", "limit": 50, "offset": 0,
	},
	"find_change_surface": {
		"target": "", "environment": "", "limit": 50, "offset": 0,
	},
	"investigate_contract_impact": {
		"family": "", "provider_repo_id": "", "consumer_repo_id": "",
		"repo_id": "", "route": "", "topic": "", "service_name": "",
		"method": "", "limit": 25, "offset": 0,
	},
	"investigate_change_surface": {
		"target": "", "target_type": "", "service_name": "", "workload_id": "",
		"resource_id": "", "module_id": "", "topic": "", "repo_id": "",
		"changed_paths": []any(nil), "environment": "", "max_depth": 4,
		"limit": 25, "offset": 0,
	},
	"trace_resource_to_code": {
		"start": "", "environment": "", "max_depth": 8, "limit": 50, "offset": 0,
	},
	"trace_exposure_path": {
		"source": "", "source_entity_id": "", "repo_id": "", "max_depth": 5,
	},
	"investigate_host_blast_radius": {},
}

func TestRouteOwnsExactlyTheImpactAnalysisFamily(t *testing.T) {
	t.Parallel()

	for _, tt := range populatedRouteCases {
		request, handled := Route(tt.tool, routecontract.Arguments{})
		if !handled {
			t.Errorf("Route(%s) handled = false, want true", tt.tool)
			continue
		}
		if request.Method != "POST" {
			t.Errorf("Route(%s) method = %q, want POST", tt.tool, request.Method)
		}
		if request.Query != nil {
			t.Errorf("Route(%s) query = %#v, want nil", tt.tool, request.Query)
		}
	}
	// explain_dependency_path is excluded from populatedRouteCases because it
	// forwards the argument map rather than a populated body, but its transport
	// contract is the same as the other eight and must be pinned here too --
	// asserting only `handled` would let a method or query-string change pass.
	if request, handled := Route("explain_dependency_path", routecontract.Arguments{}); !handled {
		t.Error("Route(explain_dependency_path) handled = false, want true")
	} else {
		if request.Method != "POST" {
			t.Errorf("Route(explain_dependency_path) method = %q, want POST", request.Method)
		}
		if request.Query != nil {
			t.Errorf("Route(explain_dependency_path) query = %#v, want nil", request.Query)
		}
	}

	// Neighbours registered in the same ecosystem group, other extracted
	// families, arms of the root resolveRoute switch, and near-miss names:
	// this package must claim none of them.
	for _, toolName := range []string{
		"compare_environments",
		"get_ecosystem_overview",
		"get_repository_coverage",
		"find_infra_resources",
		"analyze_infra_relationships",
		"find_code",
		"list_relationship_edges",
		"list_kubernetes_correlations",
		"investigate_resource",
		"trace_route_callers",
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
		"",
		"not_a_tool",
	} {
		if request, handled := Route(toolName, routecontract.Arguments{}); handled {
			t.Errorf("Route(%s) handled = true (%#v), want false", toolName, request)
		}
	}
}

func TestRoutePreservesImpactRequestContracts(t *testing.T) {
	t.Parallel()

	for _, tt := range populatedRouteCases {
		request, handled := Route(tt.tool, tt.args)
		if !handled {
			t.Fatalf("Route(%s) handled = false, want true", tt.tool)
		}
		want := routecontract.Request{Method: "POST", Path: tt.path, Body: tt.wantBody}
		if !reflect.DeepEqual(request, want) {
			t.Fatalf("Route(%s) = %#v, want %#v", tt.tool, request, want)
		}
	}
}

// TestRouteCarriesEveryImpactBodyKey pins each selecting tool's key set and
// each key's value individually, so a dropped or misspelled field is named
// rather than buried in a whole-request diff. A dropped key here is silent at
// the handler for defaulted fields (limit, max_depth, offset) and visibly
// narrows or widens results for selector fields, so the per-key assertion is
// the loud failure the request-level comparison alone would not give.
func TestRouteCarriesEveryImpactBodyKey(t *testing.T) {
	t.Parallel()

	for _, tt := range populatedRouteCases {
		request, handled := Route(tt.tool, tt.args)
		if !handled {
			t.Fatalf("Route(%s) handled = false, want true", tt.tool)
		}
		body, ok := request.Body.(map[string]any)
		if !ok {
			t.Fatalf("Route(%s) body type = %T, want map[string]any", tt.tool, request.Body)
		}
		if got, want := len(body), len(tt.wantBody); got != want {
			t.Fatalf("Route(%s) body carries %d keys (%#v), want %d", tt.tool, got, body, want)
		}
		for key, want := range tt.wantBody {
			value, present := body[key]
			if !present {
				t.Errorf("Route(%s) body dropped %q entirely", tt.tool, key)
				continue
			}
			if !reflect.DeepEqual(value, want) {
				t.Errorf("Route(%s) body[%s] = %#v, want %#v", tt.tool, key, value, want)
			}
		}
	}
}

func TestRouteAppliesImpactDefaultsForAbsentArguments(t *testing.T) {
	t.Parallel()

	var typedNil map[string]any
	argCases := []struct {
		name string
		args routecontract.Arguments
	}{
		{name: "nil literal", args: nil},
		{name: "typed nil map", args: routecontract.Arguments(typedNil)},
		{name: "empty", args: routecontract.Arguments{}},
	}
	for tool, wantBody := range defaultBodies {
		for _, tt := range argCases {
			request, handled := Route(tool, tt.args)
			if !handled {
				t.Fatalf("Route(%s, %s) handled = false, want true", tool, tt.name)
			}
			if !reflect.DeepEqual(request.Body, map[string]any(wantBody)) {
				t.Fatalf("Route(%s, %s) body = %#v, want %#v", tool, tt.name, request.Body, wantBody)
			}
		}
	}

	// explain_dependency_path forwards the argument map itself, so an absent
	// map travels as a nil body rather than a defaulted one.
	for _, tt := range argCases {
		request, handled := Route("explain_dependency_path", tt.args)
		if !handled {
			t.Fatalf("Route(explain_dependency_path, %s) handled = false, want true", tt.name)
		}
		body, ok := request.Body.(map[string]any)
		if !ok {
			t.Fatalf("Route(explain_dependency_path, %s) body type = %T, want map[string]any", tt.name, request.Body)
		}
		// DeepEqual rather than a length check: a nil map and an empty map are
		// both length zero but serialize differently on the wire (null versus
		// {}), and this route forwards the argument map itself, so that
		// distinction is the contract. A length-only assertion would pass if a
		// regression defaulted an absent map into an empty one.
		if !reflect.DeepEqual(body, map[string]any(tt.args)) {
			t.Fatalf("Route(explain_dependency_path, %s) body = %#v, want the argument map unchanged", tt.name, body)
		}
		if (body == nil) != (tt.args == nil) {
			t.Fatalf("Route(explain_dependency_path, %s) body nil = %t, want %t; an absent map must stay nil rather than becoming an empty map", tt.name, body == nil, tt.args == nil)
		}
	}
}

// TestRouteAppliesImpactCoercions pins the numeric, boolean, and string
// coercions to routecontract.Arguments exactly: float64 truncates toward
// zero, unsupported numeric types fall back to the default, a non-bool
// direct_only falls back to true, and a wrong-typed string reads as empty
// rather than as a formatted Go value. Out-of-range numbers are forwarded
// as-is; the handler, not the selector, owns each route's bound.

// TestRouteTraceDeploymentChainEvidenceDetailDefault pins the #7174 MCP
// default: handle rows when the caller names no sections, full rows when the
// caller named sections (a drill-down), and an explicit evidence_detail
// always wins. The HTTP default stays "full" in the handler.
func TestRouteTraceDeploymentChainEvidenceDetailDefault(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		args routecontract.Arguments
		want string
	}{
		{name: "no sections", args: routecontract.Arguments{"service_name": "checkout"}, want: "handles"},
		// An empty list names nothing: the handler reads it as the mode's
		// default set, so the adapter must not turn it into "full" (which
		// would ship every family, about 1.1 MB counted at the caps).
		{name: "empty sections list", args: routecontract.Arguments{"service_name": "checkout", "sections": []any{}}, want: "handles"},
		{name: "null sections", args: routecontract.Arguments{"service_name": "checkout", "sections": nil}, want: "handles"},
		{name: "sections named", args: routecontract.Arguments{"service_name": "checkout", "sections": []any{"k8s_resources"}}, want: "full"},
		{name: "explicit full", args: routecontract.Arguments{"service_name": "checkout", "evidence_detail": "full"}, want: "full"},
		{name: "explicit handles with sections", args: routecontract.Arguments{"service_name": "checkout", "evidence_detail": "handles", "sections": []any{"instances"}}, want: "handles"},
	}
	for _, tt := range cases {
		request, _ := Route("trace_deployment_chain", tt.args)
		body, _ := request.Body.(map[string]any)
		if body["evidence_detail"] != tt.want {
			t.Errorf("%s: evidence_detail = %#v, want %q", tt.name, body["evidence_detail"], tt.want)
		}
		named := false
		if list, ok := tt.args["sections"].([]any); ok && len(list) > 0 {
			named = true
		}
		if named != (body["sections"] != nil) {
			t.Errorf("%s: sections forwarded = %#v, want forwarded only when it names at least one family", tt.name, body["sections"])
		}
	}
}
