// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

func TestRouteForwardsArgumentsToDeploymentConfigQuery(t *testing.T) {
	t.Parallel()
	req, ok := Route(ToolName, routecontract.Arguments{
		"service_name": "orders",
		"config_kind":  "datasource",
		"limit":        25,
	})
	if !ok {
		t.Fatal("Route returned ok=false")
	}
	if req.Method != "POST" || req.Path != "/api/v0/deployment-config/query" {
		t.Fatalf("route = %s %s", req.Method, req.Path)
	}
	body, ok := req.Body.(map[string]any)
	if !ok || body["service_name"] != "orders" || body["config_kind"] != "datasource" || body["limit"] != 25 {
		t.Fatalf("unexpected route body: %#v", req.Body)
	}
	if _, other := Route("other_tool", nil); other {
		t.Fatal("Route matched unrelated tool")
	}
}
