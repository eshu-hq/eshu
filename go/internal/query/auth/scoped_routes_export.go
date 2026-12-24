// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import "net/http"

// ScopedHTTPRouteSupportsTenantFilter is the exported form of
// scopedHTTPRouteSupportsTenantFilter (auth_scoped_routes.go), the same
// allowlist AuthMiddlewareWithScopedTokens checks before admitting a scoped
// or browser-session request. It is the shared HTTP auth contract the
// route-policy forwarders and the MCP-reachability classification in the
// eshu-mcp satellite consume, so a dispatched request can be classified
// without duplicating the allowlist logic.
func ScopedHTTPRouteSupportsTenantFilter(r *http.Request) bool {
	return scopedHTTPRouteSupportsTenantFilter(r)
}

// HttpOnlySharedKeyOnlyRoutes records shared-key/all-scope routes that are
// deliberately absent from the read-only MCP tool surface. Keeping this
// classification separate means a new shared-key-only route stays visibly
// unclassified until its transport ownership is explicit.
var HttpOnlySharedKeyOnlyRoutes = map[string]struct{}{
	"POST /api/v0/supply-chain/impact/suppressions": {},
}

// SharedKeyOnlyRouteSurfaces returns the MCP-reachable "METHOD /path" entries
// in SharedKeyOnlyRoutes (auth_scoped_routes_shared_key_only.go), for
// consumers that staleness-check the ledger against dispatched routes.
// HTTP-only entries remain in the authorization ledger but are omitted here
// through the explicit classification above.
func SharedKeyOnlyRouteSurfaces() []string {
	surfaces := make([]string, 0, len(SharedKeyOnlyRoutes))
	for surface := range SharedKeyOnlyRoutes {
		if _, httpOnly := HttpOnlySharedKeyOnlyRoutes[surface]; httpOnly {
			continue
		}
		surfaces = append(surfaces, surface)
	}
	return surfaces
}

// PendingRowFilteringRouteSurfaces returns every "METHOD /path" surface name
// in the literal PendingRowFilteringRoutes ledger
// (auth_scoped_routes_pending_row_filtering.go), for consumers that
// staleness-check the ledger against dispatched routes.
func PendingRowFilteringRouteSurfaces() []string {
	surfaces := make([]string, 0, len(PendingRowFilteringRoutes))
	for surface := range PendingRowFilteringRoutes {
		surfaces = append(surfaces, surface)
	}
	return surfaces
}
