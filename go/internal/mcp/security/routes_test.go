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
