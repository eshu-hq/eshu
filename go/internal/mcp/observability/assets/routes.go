// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassettools

import (
	"strconv"

	routecontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

// assetFilterKeys are the query parameter keys shared across all three fleet
// observability endpoints.
var assetFilterKeys = []string{
	"asset_kind",
	"cursor",
	"namespace",
	"pagerduty_service_id",
	"provider",
	"q",
	"repo_id",
	"scope_id",
	"service_name",
	"severity",
	"state",
	"workload_id",
}

// Route selects the internal HTTP request for a fleet observability asset tool
// without executing it. It reports handled only for tools owned by this
// package.
func Route(toolName string, args routecontract.Arguments) (routecontract.Request, bool) {
	switch toolName {
	case "list_observability_dashboards":
		return assetListRequest("/api/v0/observability/dashboards", args), true
	case "list_observability_rules":
		return assetListRequest("/api/v0/observability/rules", args), true
	case "list_observability_signals":
		return assetListRequest("/api/v0/observability/signals", args), true
	default:
		return routecontract.Request{}, false
	}
}

func assetListRequest(path string, args routecontract.Arguments) routecontract.Request {
	q := make(map[string]string, len(assetFilterKeys)+1)
	for _, key := range assetFilterKeys {
		if value := args.String(key); value != "" {
			q[key] = value
		}
	}
	q["limit"] = strconv.Itoa(args.IntOr("limit", 50))
	return routecontract.Request{
		Method: "GET",
		Path:   path,
		Query:  q,
	}
}
