// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassettools

import (
	"reflect"
	"testing"

	routecontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func TestRouteOwnsExactlyTheObservabilityAssetFamily(t *testing.T) {
	t.Parallel()

	wantPaths := map[string]string{
		"list_observability_dashboards": "/api/v0/observability/dashboards",
		"list_observability_rules":      "/api/v0/observability/rules",
		"list_observability_signals":    "/api/v0/observability/signals",
	}

	for toolName, wantPath := range wantPaths {
		req, handled := Route(toolName, routecontract.Arguments{})
		if !handled {
			t.Fatalf("Route(%q) handled = false, want true", toolName)
		}
		if req.Method != "GET" || req.Path != wantPath || req.Body != nil {
			t.Errorf("Route(%q) = %#v, want GET %s nil body", toolName, req, wantPath)
		}
		if !reflect.DeepEqual(req.Query, map[string]string{"limit": "50"}) {
			t.Errorf("Route(%q) default query = %#v, want only limit=50", toolName, req.Query)
		}
	}

	for _, other := range []string{
		"list_observability_coverage_correlations",
		"list_kubernetes_resources",
		"list_observability_dashboard",
		"list_observability_alerts",
		"LIST_OBSERVABILITY_DASHBOARDS",
		"",
		"unknown_tool",
	} {
		if req, handled := Route(other, routecontract.Arguments{}); handled {
			t.Errorf("Route(%q) handled = true (%#v), want false", other, req)
		}
	}
}

func TestRouteForwardsAllFiltersAndLimitTypes(t *testing.T) {
	t.Parallel()

	args := routecontract.Arguments{
		"q":                    "checkout",
		"provider":             "grafana",
		"state":                "firing",
		"severity":             "critical",
		"namespace":            "prod",
		"service_name":         "checkout-api",
		"scope_id":             "scope-obs-1",
		"asset_kind":           "alert_rule",
		"workload_id":          "wl-checkout",
		"repo_id":              "repo-checkout",
		"pagerduty_service_id": "PSVC123",
		"cursor":               "opaque-cursor-1",
		"limit":                float64(25),
		"ignored_extra":        "drop-me",
	}

	want := routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/observability/rules",
		Query: map[string]string{
			"q":                    "checkout",
			"provider":             "grafana",
			"state":                "firing",
			"severity":             "critical",
			"namespace":            "prod",
			"service_name":         "checkout-api",
			"scope_id":             "scope-obs-1",
			"asset_kind":           "alert_rule",
			"workload_id":          "wl-checkout",
			"repo_id":              "repo-checkout",
			"pagerduty_service_id": "PSVC123",
			"cursor":               "opaque-cursor-1",
			"limit":                "25",
		},
	}

	got, handled := Route("list_observability_rules", args)
	if !handled {
		t.Fatal("handled = false, want true")
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Route() = %#v, want %#v", got, want)
	}

	// Mutating returned query map does not affect subsequent calls.
	got.Query["provider"] = "mutated"
	gotAgain, _ := Route("list_observability_rules", args)
	if gotAgain.Query["provider"] != "grafana" {
		t.Fatalf("subsequent call saw mutated query value %q", gotAgain.Query["provider"])
	}
}

func TestRouteLimitCoercionAndOmission(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		limitArg  any
		wantLimit string
	}{
		{name: "int", limitArg: 10, wantLimit: "10"},
		{name: "int64", limitArg: int64(75), wantLimit: "75"},
		{name: "float64_truncates", limitArg: float64(42.9), wantLimit: "42"},
		{name: "string_falls_back", limitArg: "99", wantLimit: "50"},
		{name: "omitted_defaults", limitArg: nil, wantLimit: "50"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := routecontract.Arguments{}
			if tc.limitArg != nil {
				args["limit"] = tc.limitArg
			}
			req, handled := Route("list_observability_signals", args)
			if !handled {
				t.Fatal("handled = false, want true")
			}
			if req.Query["limit"] != tc.wantLimit {
				t.Errorf("limit = %q, want %q", req.Query["limit"], tc.wantLimit)
			}
		})
	}
}
