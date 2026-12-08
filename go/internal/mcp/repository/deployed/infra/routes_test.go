// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func TestRouteOwnsTraceRepoToInfrastructure(t *testing.T) {
	t.Parallel()

	req, handled := Route("trace_repo_to_infrastructure", routecontract.Arguments{
		"repo_id": "org/payments-api",
	})
	if !handled {
		t.Fatal("Route(trace_repo_to_infrastructure) handled = false, want true")
	}
	if req.Method != "GET" || req.Path != "/api/v0/repositories/org%2Fpayments-api/deployed-infrastructure" {
		t.Fatalf("req = %s %s, want GET /api/v0/repositories/org%%2Fpayments-api/deployed-infrastructure", req.Method, req.Path)
	}

	if _, handled := Route("get_repo_story", routecontract.Arguments{"repo_id": "repo-1"}); handled {
		t.Fatal("Route(get_repo_story) handled = true, want false")
	}
}

func TestRouteForwardsFilterArgsVerbatim(t *testing.T) {
	t.Parallel()

	args := routecontract.Arguments{
		"repo_id":       "repo-1",
		"provider":      "aws",
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_lb",
		"environment":   "prod",
		"include_dns":   false,
		"limit":         float64(25),
		"cursor":        "opaque-token",
	}
	req, handled := Route(ToolName, args)
	if !handled {
		t.Fatal("handled = false")
	}
	wantQuery := map[string]string{
		"provider":      "aws",
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_lb",
		"environment":   "prod",
		"include_dns":   "false",
		"limit":         "25",
		"cursor":        "opaque-token",
	}
	if !reflect.DeepEqual(req.Query, wantQuery) {
		t.Fatalf("Query = %#v, want %#v", req.Query, wantQuery)
	}

	// Wrong-typed / non-integral / empty args MUST be forwarded verbatim (never silently dropped);
	// explicit JSON nil optional filters match validate.go's null-is-not-set contract and are skipped.
	badArgs := routecontract.Arguments{
		"repo_id":     "repo-1",
		"limit":       12.5,
		"include_dns": "not-a-bool",
		"provider":    float64(42),
		"cursor":      "",
		"region":      nil,
		"environment": nil,
	}
	badReq, _ := Route(ToolName, badArgs)
	wantBad := map[string]string{
		"limit":       "12.5",
		"include_dns": "not-a-bool",
		"provider":    "42",
		"cursor":      "",
	}
	if !reflect.DeepEqual(badReq.Query, wantBad) {
		t.Fatalf("wrong-typed Query = %#v, want %#v (never drop wrong-typed args)", badReq.Query, wantBad)
	}
}

func TestRouteForwardsNonStringRepoIDVerbatim(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		raw      any
		wantPath string
	}{
		{name: "int", raw: 123, wantPath: "/api/v0/repositories/123/deployed-infrastructure"},
		{name: "float64", raw: float64(456), wantPath: "/api/v0/repositories/456/deployed-infrastructure"},
		{name: "bool", raw: true, wantPath: "/api/v0/repositories/true/deployed-infrastructure"},
		{name: "nil", raw: nil, wantPath: "/api/v0/repositories//deployed-infrastructure"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req, handled := Route(ToolName, routecontract.Arguments{"repo_id": tc.raw})
			if !handled {
				t.Fatal("handled = false, want true")
			}
			if req.Path != tc.wantPath {
				t.Fatalf("Path = %q, want %q", req.Path, tc.wantPath)
			}
		})
	}
}
