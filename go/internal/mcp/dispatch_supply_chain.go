// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
	supplychainevidencetools "github.com/eshu-hq/eshu/go/internal/mcp/supply/chain/evidence"
	supplychainreadmodeltools "github.com/eshu-hq/eshu/go/internal/mcp/supply/chain/readmodel"
)

// supplyChainEvidenceRoute adapts the supply-chain evidence and read-model
// child packages' requests into the root dispatcher's transport route.
func supplyChainEvidenceRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	if r, ok := adaptChildRoute(supplychainevidencetools.Route(toolName, routecontract.Arguments(args))); ok {
		return r, true
	}
	return adaptChildRoute(supplychainreadmodeltools.Route(toolName, routecontract.Arguments(args)))
}
