// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packageregistrytools

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func TestRouteParityDependencyTools(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		tool string
		args routecontract.Arguments
		want routecontract.Request
	}{
		{
			name: "dependency chains",
			tool: "list_package_dependency_chains",
			args: routecontract.Arguments{
				"repository_id":        "repository:r_web",
				"after_correlation_id": "corr-9",
				"limit":                float64(20),
			},
			want: routecontract.Request{
				Method: "GET",
				Path:   "/api/v0/package-registry/dependency-chains",
				Query: map[string]string{
					"after_correlation_id": "corr-9",
					"limit":                "20",
					"repository_id":        "repository:r_web",
				},
			},
		},
		{
			name: "graph dependencies",
			tool: "list_dependencies",
			args: routecontract.Arguments{
				"direction":  "reverse",
				"package":    "lodash",
				"ecosystem":  "npm",
				"after_name": "app-a",
				"after_edge": "edge-1",
				"limit":      float64(30),
			},
			want: routecontract.Request{
				Method: "GET",
				Path:   "/api/v0/dependencies",
				Query: map[string]string{
					"after_edge": "edge-1",
					"after_name": "app-a",
					"direction":  "reverse",
					"ecosystem":  "npm",
					"limit":      "30",
					"package":    "lodash",
				},
			},
		},
		{
			name: "manifest dependencies with dev true",
			tool: "list_repository_manifest_dependencies",
			args: routecontract.Arguments{
				"repository_id":            "repository:r_api",
				"include_dev_dependencies": true,
				"after_observed_at":        "2026-12-01T00:00:00Z",
				"after_fact_id":            "fact-42",
				"limit":                    float64(40),
			},
			want: routecontract.Request{
				Method: "GET",
				Path:   "/api/v0/repository/manifest-dependencies",
				Query: map[string]string{
					"after_fact_id":            "fact-42",
					"after_observed_at":        "2026-12-01T00:00:00Z",
					"include_dev_dependencies": "true",
					"limit":                    "40",
					"repository_id":            "repository:r_api",
				},
			},
		},
		{
			name: "manifest dependencies default omits include_dev",
			tool: "list_repository_manifest_dependencies",
			args: routecontract.Arguments{"repository_id": "repository:r_api"},
			want: routecontract.Request{
				Method: "GET",
				Path:   "/api/v0/repository/manifest-dependencies",
				Query: map[string]string{
					"after_fact_id":     "",
					"after_observed_at": "",
					"limit":             "50",
					"repository_id":     "repository:r_api",
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, handled := Route(tc.tool, tc.args)
			if !handled {
				t.Fatalf("Route(%s) handled = false, want true", tc.tool)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Route(%s) = %#v, want %#v", tc.tool, got, tc.want)
			}
		})
	}
}

func TestParityToolsDefinitions(t *testing.T) {
	t.Parallel()

	tools := ParityTools()
	wantNames := []string{
		"list_package_dependency_chains",
		"list_dependencies",
		"list_repository_manifest_dependencies",
	}
	if len(tools) != len(wantNames) {
		t.Fatalf("len(ParityTools()) = %d, want %d", len(tools), len(wantNames))
	}
	for i, want := range wantNames {
		if tools[i].Name != want {
			t.Errorf("ParityTools()[%d].Name = %q, want %q", i, tools[i].Name, want)
		}
		if tools[i].Description == "" {
			t.Errorf("%s has empty description", want)
		}
	}
}
