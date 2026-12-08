// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"

// Route maps list_deployment_config_inventory arguments untouched to
// POST /api/v0/deployment-config/query so the strict handler validates filters.
func Route(toolName string, args routecontract.Arguments) (routecontract.Request, bool) {
	if toolName != ToolName {
		return routecontract.Request{}, false
	}
	body := make(map[string]any, len(args))
	for key, value := range args {
		body[key] = value
	}
	return routecontract.Request{
		Method: "POST",
		Path:   "/api/v0/deployment-config/query",
		Body:   body,
	}, true
}
