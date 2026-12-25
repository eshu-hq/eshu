// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strings"
	"time"
)

const (
	impactProfileComprehensive = "comprehensive"
	impactProfilePrecise       = "precise"
	winnersFreshnessWindow     = 2 * time.Minute
)

const selectWinnersWatermarkQuery = `
WITH target AS (
    SELECT MAX(shard_count) AS k
    FROM supply_chain_impact_winners_materialization
    WHERE singleton = 1
)
SELECT MIN(m.materialized_at)
FROM supply_chain_impact_winners_materialization AS m
CROSS JOIN target AS t
WHERE m.singleton = 1
  AND t.k IS NOT NULL
  AND m.shard_id >= 0
  AND m.shard_id < t.k
GROUP BY t.k
HAVING COUNT(*) = t.k`

type impactReadRoute string

const (
	routeLegacy            impactReadRoute = "legacy"
	routeWinners           impactReadRoute = "winners"
	routeWinnersSupplement impactReadRoute = "winners_supplement"
	routeSupportsGrant     impactReadRoute = "supports_grant"
	routeSupportsImage     impactReadRoute = "supports_image"
	routeSupportsFindingID impactReadRoute = "supports_finding_id"
	routeSupportsSelector  impactReadRoute = "supports_selector"
)

func allImpactReadRoutes() []impactReadRoute {
	return []impactReadRoute{
		routeLegacy,
		routeWinners,
		routeWinnersSupplement,
		routeSupportsGrant,
		routeSupportsImage,
		routeSupportsFindingID,
		routeSupportsSelector,
	}
}

func impactRouteForCall(gate, granted bool, imageRef, profile string) impactReadRoute {
	switch {
	case !gate:
		return routeLegacy
	case granted:
		return routeSupportsGrant
	case strings.TrimSpace(imageRef) != "":
		return routeSupportsImage
	case strings.EqualFold(strings.TrimSpace(profile), impactProfilePrecise):
		return routeWinnersSupplement
	default:
		return routeWinners
	}
}

func impactExplainRoutesForCall(gate, granted bool, imageRef, cveID, advisoryID, findingID string) (publicID, selector impactReadRoute) {
	if !gate {
		return routeLegacy, routeLegacy
	}
	if granted {
		return routeSupportsGrant, routeSupportsGrant
	}
	publicID = routeSupportsFindingID
	selector = routeLegacy
	if strings.TrimSpace(cveID) != "" || strings.TrimSpace(advisoryID) != "" {
		selector = routeSupportsSelector
	} else if strings.TrimSpace(findingID) != "" && strings.TrimSpace(imageRef) == "" {
		selector = routeSupportsSelector
	}
	if strings.TrimSpace(imageRef) != "" {
		publicID = routeSupportsImage
		selector = routeSupportsImage
	}
	return publicID, selector
}
