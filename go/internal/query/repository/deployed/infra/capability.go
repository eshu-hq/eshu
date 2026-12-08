// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

// Capability is the capability id served by
// GET /api/v0/repositories/{repo_id}/deployed-infrastructure and reused for its
// bounded story summary handles under platform_impact.context_overview.
const Capability = "platform_impact.context_overview"

// Support returns the capability support matrix entry for
// platform_impact.context_overview so local package tests share the exact
// profile gating without linking the root query package.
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
