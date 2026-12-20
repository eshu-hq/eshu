// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securitytools

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func TestRouteOwnsListToxicExposureCombinations(t *testing.T) {
	t.Parallel()

	args := routecontract.Arguments{
		"account":     "111122223333",
		"environment": "prod",
		"min_factors": float64(3),
		"severity":    "critical",
		"limit":       float64(50),
		"offset":      float64(10),
	}
	req, handled := Route(ToolName, args)
	if !handled {
		t.Fatal("Route(list_toxic_exposure_combinations) handled = false, want true")
	}
	if req.Method != "GET" || req.Path != "/api/v0/security/toxic-combinations" {
		t.Fatalf("req = %s %s, want GET /api/v0/security/toxic-combinations", req.Method, req.Path)
	}
	wantQuery := map[string]string{
		"account":     "111122223333",
		"environment": "prod",
		"min_factors": "3",
		"severity":    "critical",
		"limit":       "50",
		"offset":      "10",
	}
	if !reflect.DeepEqual(req.Query, wantQuery) {
		t.Fatalf("Query = %#v, want %#v", req.Query, wantQuery)
	}

	if _, handled := Route("investigate_host_blast_radius", args); handled {
		t.Fatal("Route(investigate_host_blast_radius) handled = true, want false")
	}
}

func TestRouteForwardsBadValuesVerbatimAndSkipsNil(t *testing.T) {
	t.Parallel()

	req, handled := Route(ToolName, routecontract.Arguments{
		"severity":    nil,
		"min_factors": "not-an-int",
		"limit":       12.5,
	})
	if !handled {
		t.Fatal("handled = false")
	}
	want := map[string]string{
		"min_factors": "not-an-int",
		"limit":       "12.5",
	}
	if !reflect.DeepEqual(req.Query, want) {
		t.Fatalf("Query = %#v, want %#v", req.Query, want)
	}
}

func TestRouteCoversAllWave3SecurityTools(t *testing.T) {
	t.Parallel()
	cases := []struct {
		tool     string
		wantPath string
		args     routecontract.Arguments
		wantKey  string
		wantVal  string
	}{
		{ToolCountComputePosture, "/api/v0/security/compute-posture/summary", routecontract.Arguments{"group_by": "platform", "eol_only": true, "offset": float64(50)}, "offset", "50"},
		{ToolListComputePosture, "/api/v0/security/compute-posture", routecontract.Arguments{"env": "PROD", "fix_available": true}, "fix_available", "true"},
		{ToolGetRemediationProgress, "/api/v0/security/remediation/progress", routecontract.Arguments{"baseline_date": "2026-11-10", "max_deltas": float64(50), "offset": float64(100)}, "offset", "100"},
		{ToolCountTrustedAdvisorChecks, "/api/v0/security/trusted-advisor/checks/summary", routecontract.Arguments{"group_by": "status", "offset": float64(25)}, "offset", "25"},
		{ToolListTrustedAdvisorChecks, "/api/v0/security/trusted-advisor/checks", routecontract.Arguments{"status": "ERROR"}, "status", "ERROR"},
		{ToolListTrustedAdvisorResources, "/api/v0/security/trusted-advisor/resources", routecontract.Arguments{"include_excluded": true}, "include_excluded", "true"},
	}
	for _, tc := range cases {
		req, ok := Route(tc.tool, tc.args)
		if !ok || req.Method != "GET" || req.Path != tc.wantPath || req.Query[tc.wantKey] != tc.wantVal {
			t.Fatalf("Route(%s) = (%+v, %v), want GET %s %s=%s", tc.tool, req, ok, tc.wantPath, tc.wantKey, tc.wantVal)
		}
	}
}

func TestRouteOwnsListSecurityGroupRules(t *testing.T) {
	t.Parallel()

	req, handled := Route(ToolListSecurityGroupRules, routecontract.Arguments{
		"account_id": "111122223333", "direction": "ingress", "port": float64(22),
		"public_only": true, "limit": float64(50),
	})
	if !handled {
		t.Fatal("Route(list_security_group_rules) handled = false, want true")
	}
	if req.Method != "GET" || req.Path != "/api/v0/cloud/security-groups/rules" {
		t.Fatalf("req = %s %s, want GET /api/v0/cloud/security-groups/rules", req.Method, req.Path)
	}
	wantQuery := map[string]string{
		"account_id": "111122223333", "direction": "ingress", "port": "22", "public_only": "true", "limit": "50",
	}
	if !reflect.DeepEqual(req.Query, wantQuery) {
		t.Fatalf("Query = %#v, want %#v", req.Query, wantQuery)
	}
}
