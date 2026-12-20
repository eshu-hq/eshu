// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"errors"
)

// ErrFindingSupportsUnavailable is the sentinel handlers map to the 503
// backend_unavailable envelope for an impact read served from the per-support
// table that cannot serve an exact answer. Nothing produces it since #12921
// retired the supports readiness gate (supports are unconditionally ready);
// it stays so the handler mappings and their tests keep one name for the
// unavailable-supports class.
var ErrFindingSupportsUnavailable = errors.New(
	"supply chain impact findings supports read model is unavailable",
)

// SupplyChainImpactFreshness reports the freshness of the read model that
// answers filter. A call answered from the supports table is current by
// construction (the maintainer writes supports in the finding facts'
// transaction), so it reports no winners freshness and the handler leaves the
// truth envelope fresh. Every other call reports the winners watermark exactly as
// SupplyChainImpactWinnersWatermark does.
func (s PostgresFindingStore) SupplyChainImpactFreshness(ctx context.Context, filter FindingFilter) (WinnersFreshness, error) {
	// A call answered from the per-support table alone is current by construction
	// and carries no winners freshness. A winners-served call (plain or with the
	// supplement) reports the winners watermark, so the older source bounds the
	// answer; the supplement's own readiness is refused by the read itself.
	if route := filter.route(s.ReadFromWinners); route == RouteSupportsGrant || route == RouteSupportsImage {
		return WinnersFreshness{}, nil
	}
	return s.SupplyChainImpactWinnersWatermark(ctx)
}
