// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func TestRouteSupplyChainReadModelAndAdvisoryTools(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		tool string
		args routecontract.Arguments
		want routecontract.Request
	}{
		{
			name: "list_advisories populated",
			tool: "list_advisories",
			args: routecontract.Arguments{
				"severity":           "CRITICAL",
				"ecosystem":          "npm",
				"kev":                true,
				"q":                  "CVE-2026",
				"after_cvss":         9.8,
				"after_advisory_key": "adv-1",
				"limit":              float64(25),
			},
			want: routecontract.Request{
				Method: "GET",
				Path:   "/api/v0/supply-chain/advisories",
				Query: map[string]string{
					"after_advisory_key": "adv-1",
					"after_cvss":         "9.8",
					"ecosystem":          "npm",
					"kev":                "true",
					"limit":              "25",
					"q":                  "CVE-2026",
					"severity":           "CRITICAL",
				},
			},
		},
		{
			name: "list_advisories defaults omit optional kev and after_cvss",
			tool: "list_advisories",
			args: routecontract.Arguments{},
			want: routecontract.Request{
				Method: "GET",
				Path:   "/api/v0/supply-chain/advisories",
				Query: map[string]string{
					"after_advisory_key": "",
					"ecosystem":          "",
					"limit":              "50",
					"q":                  "",
					"severity":           "",
				},
			},
		},
		{
			name: "get_vulnerability_detail escapes advisory_id",
			tool: "get_vulnerability_detail",
			args: routecontract.Arguments{"advisory_id": "GHSA-aaaa/bbbb"},
			want: routecontract.Request{
				Method: "GET",
				Path:   "/api/v0/supply-chain/vulnerabilities/GHSA-aaaa%2Fbbbb",
			},
		},
		{
			name: "list_sbom_components populated",
			tool: "list_sbom_components",
			args: routecontract.Arguments{
				"purl":           "pkg:npm/lodash@4.17.21",
				"ecosystem":      "npm",
				"package_name":   "lodash",
				"version":        "4.17.21",
				"subject_digest": "sha256:abc",
				"license":        "MIT",
				"repository_id":  "repository:r_1",
				"workload_id":    "workload:w_1",
				"scope_id":       "scope-1",
				"cursor":         "cur-1",
				"limit":          float64(30),
			},
			want: routecontract.Request{
				Method: "GET",
				Path:   "/api/v0/supply-chain/sbom-components",
				Query: map[string]string{
					"cursor":         "cur-1",
					"ecosystem":      "npm",
					"license":        "MIT",
					"limit":          "30",
					"package_name":   "lodash",
					"purl":           "pkg:npm/lodash@4.17.21",
					"repository_id":  "repository:r_1",
					"scope_id":       "scope-1",
					"subject_digest": "sha256:abc",
					"version":        "4.17.21",
					"workload_id":    "workload:w_1",
				},
			},
		},
		{
			name: "list_code_scanning_alerts populated",
			tool: "list_code_scanning_alerts",
			args: routecontract.Arguments{
				"repository_id": "repository:r_1",
				"state":         "open",
				"severity":      "high",
				"rule_id":       "go/sql-injection",
				"provider":      "github",
				"scope_id":      "scope-1",
				"cursor":        "cur-2",
				"limit":         float64(20),
			},
			want: routecontract.Request{
				Method: "GET",
				Path:   "/api/v0/supply-chain/code-scanning/alerts",
				Query: map[string]string{
					"cursor":        "cur-2",
					"limit":         "20",
					"provider":      "github",
					"repository_id": "repository:r_1",
					"rule_id":       "go/sql-injection",
					"scope_id":      "scope-1",
					"severity":      "high",
					"state":         "open",
				},
			},
		},
		{
			name: "list_secret_scanning_alerts populated",
			tool: "list_secret_scanning_alerts",
			args: routecontract.Arguments{
				"repository_id": "repository:r_1",
				"state":         "open",
				"secret_type":   "github_personal_access_token",
				"validity":      "active",
				"resolution":    "revoked",
				"provider":      "github",
				"scope_id":      "scope-1",
				"cursor":        "cur-3",
				"limit":         float64(15),
			},
			want: routecontract.Request{
				Method: "GET",
				Path:   "/api/v0/supply-chain/secret-scanning/alerts",
				Query: map[string]string{
					"cursor":        "cur-3",
					"limit":         "15",
					"provider":      "github",
					"repository_id": "repository:r_1",
					"resolution":    "revoked",
					"scope_id":      "scope-1",
					"secret_type":   "github_personal_access_token",
					"state":         "open",
					"validity":      "active",
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, handled, err := Route(tc.tool, tc.args)
			if err != nil {
				t.Fatalf("Route(%s) unexpected error = %v", tc.tool, err)
			}
			if !handled {
				t.Fatalf("Route(%s) handled = false, want true", tc.tool)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Route(%s) = %#v, want %#v", tc.tool, got, tc.want)
			}
		})
	}

	if _, handled, err := Route("unknown_tool", routecontract.Arguments{}); handled || err != nil {
		t.Fatalf("Route(unknown_tool) = (handled=%v, err=%v), want (false, nil)", handled, err)
	}

	// P3: non-boolean kev must be rejected with an error rather than silently dropped.
	for _, bad := range []any{"true", "yes", 1, []string{"true"}} {
		_, handled, err := Route("list_advisories", routecontract.Arguments{"kev": bad})
		if !handled || err == nil {
			t.Fatalf("Route(list_advisories, kev=%#v) = (handled=%v, err=%v), want handled=true and error", bad, handled, err)
		}
	}
}

func TestToolsDefinitionsWellFormed(t *testing.T) {
	t.Parallel()

	tools := Tools()
	wantNames := []string{
		"list_advisories",
		"get_vulnerability_detail",
		"list_sbom_components",
		"list_code_scanning_alerts",
		"list_secret_scanning_alerts",
	}
	if len(tools) != len(wantNames) {
		t.Fatalf("len(Tools()) = %d, want %d", len(tools), len(wantNames))
	}
	for i, want := range wantNames {
		if tools[i].Name != want {
			t.Errorf("Tools()[%d].Name = %q, want %q", i, tools[i].Name, want)
		}
		if tools[i].Description == "" {
			t.Errorf("%s has empty description", want)
		}
		schema, ok := tools[i].InputSchema.(map[string]any)
		if !ok || schema["type"] != "object" {
			t.Errorf("%s schema = %#v, want object", want, tools[i].InputSchema)
		}
	}
}
