// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdtools

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func TestRouteRunsAndDeployments(t *testing.T) {
	t.Parallel()

	runGot, handled := Route("list_ci_cd_runs", routecontract.Arguments{
		"repository_id": "repository:r_1",
		"workflow_name": "deploy",
		"commit_sha":    "abc123",
		"branch":        "main",
		"environment":   "prod",
		"status":        "completed",
		"provider":      "github_actions",
		"scope_id":      "scope-1",
		"cursor":        "cur-1",
		"limit":         float64(25),
	})
	if !handled {
		t.Fatal("Route(list_ci_cd_runs) handled = false, want true")
	}
	wantRun := routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/ci-cd/runs",
		Query: map[string]string{
			"branch":        "main",
			"commit_sha":    "abc123",
			"cursor":        "cur-1",
			"environment":   "prod",
			"limit":         "25",
			"provider":      "github_actions",
			"repository_id": "repository:r_1",
			"scope_id":      "scope-1",
			"status":        "completed",
			"workflow_name": "deploy",
		},
	}
	if !reflect.DeepEqual(runGot, wantRun) {
		t.Fatalf("Route(list_ci_cd_runs) = %#v, want %#v", runGot, wantRun)
	}

	depGot, handled := Route("list_ci_cd_deployments", routecontract.Arguments{
		"repository_id": "repository:r_1",
		"environment":   "prod",
		"commit_sha":    "def456",
		"branch":        "main",
		"status":        "success",
		"provider":      "github",
		"scope_id":      "scope-1",
		"cursor":        "cur-2",
		"limit":         float64(15),
	})
	if !handled {
		t.Fatal("Route(list_ci_cd_deployments) handled = false, want true")
	}
	wantDep := routecontract.Request{
		Method: "GET",
		Path:   "/api/v0/ci-cd/deployments",
		Query: map[string]string{
			"branch":        "main",
			"commit_sha":    "def456",
			"cursor":        "cur-2",
			"environment":   "prod",
			"limit":         "15",
			"provider":      "github",
			"repository_id": "repository:r_1",
			"scope_id":      "scope-1",
			"status":        "success",
		},
	}
	if !reflect.DeepEqual(depGot, wantDep) {
		t.Fatalf("Route(list_ci_cd_deployments) = %#v, want %#v", depGot, wantDep)
	}
}

func TestReadModelToolsDefinitions(t *testing.T) {
	t.Parallel()

	tools := ReadModelTools()
	if len(tools) != 2 || tools[0].Name != "list_ci_cd_runs" || tools[1].Name != "list_ci_cd_deployments" {
		t.Fatalf("ReadModelTools() = %#v, want list_ci_cd_runs + list_ci_cd_deployments", tools)
	}
}
