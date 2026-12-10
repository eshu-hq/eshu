// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownershiptools

import (
	routecontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

// Route selects the internal HTTP request for resolve_resource_owners without
// executing it. It reports handled only for tools owned by this package.
func Route(toolName string, args routecontract.Arguments) (routecontract.Request, bool) {
	switch toolName {
	case "resolve_resource_owners":
		return resolveResourceOwnersRequest(args), true
	default:
		return routecontract.Request{}, false
	}
}

func resolveResourceOwnersRequest(args routecontract.Arguments) routecontract.Request {
	resources := args.StringSlice("resources")
	if resources == nil {
		resources = []any{}
	}
	return routecontract.Request{
		Method: "POST",
		Path:   "/api/v0/ownership/resolve",
		Body: map[string]any{
			"resources": resources,
		},
	}
}
