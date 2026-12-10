// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

// Fleet observability asset read capabilities (#12237).
const (
	// CapabilityDashboards is served by GET /api/v0/observability/dashboards.
	CapabilityDashboards = "observability.dashboards.list"
	// CapabilityRules is served by GET /api/v0/observability/rules.
	CapabilityRules = "observability.rules.list"
	// CapabilitySignals is served by GET /api/v0/observability/signals.
	CapabilitySignals = "observability.signals.list"
)

// Support returns the capability contract shared by the fleet observability
// asset routes: no local-lightweight support, and an exact truth ceiling on
// every profile that runs the Postgres read model.
func Support() querycontract.CapabilitySupport {
	localAuthoritativeMax := querycontract.TruthLevelExact
	localFullStackMax := querycontract.TruthLevelExact
	productionMax := querycontract.TruthLevelExact
	return querycontract.CapabilitySupport{
		LocalLightweightMax:   nil,
		LocalAuthoritativeMax: &localAuthoritativeMax,
		LocalFullStackMax:     &localFullStackMax,
		ProductionMax:         &productionMax,
		RequiredProfile:       querycontract.ProfileLocalAuthoritative,
	}
}
