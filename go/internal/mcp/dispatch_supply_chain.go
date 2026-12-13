// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
	supplychainevidencetools "github.com/eshu-hq/eshu/go/internal/mcp/supply/chain/evidence"
	supplychainreadmodeltools "github.com/eshu-hq/eshu/go/internal/mcp/supply/chain/readmodel"
)

// supplyChainEvidenceRoute adapts the supply-chain evidence child package's
// requests into the root dispatcher's transport route.
func supplyChainEvidenceRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	return adaptChildRoute(supplychainevidencetools.Route(toolName, routecontract.Arguments(args)))
}

// supplyChainReadModelRoute adapts the supply-chain read-model child package's
// requests into the root dispatcher's transport route, propagating typed
// parameter validation errors (such as non-boolean kev).
func supplyChainReadModelRoute(toolName string, args map[string]any) (*routecontract.Request, bool, error) {
	request, handled, err := supplychainreadmodeltools.Route(toolName, routecontract.Arguments(args))
	if !handled || err != nil {
		return nil, handled, err
	}
	adapted, handled := adaptChildRoute(request, handled)
	return adapted, handled, nil
}
