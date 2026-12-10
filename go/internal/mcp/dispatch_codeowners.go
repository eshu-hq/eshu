// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	codeownerstools "github.com/eshu-hq/eshu/go/internal/mcp/code/owners"
	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
	ownershiptools "github.com/eshu-hq/eshu/go/internal/mcp/ownership"
)

// codeownersRoute adapts the CODEOWNERS and batch resource ownership child
// packages into the root dispatcher's transport route.
func codeownersRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	if req, ok := adaptChildRoute(codeownerstools.Route(toolName, routecontract.Arguments(args))); ok {
		return req, true
	}
	return adaptChildRoute(ownershiptools.Route(toolName, routecontract.Arguments(args)))
}
