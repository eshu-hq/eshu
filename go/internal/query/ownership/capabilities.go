// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

// Capability is the capability id served by POST /api/v0/ownership/resolve.
const Capability = "ownership.resource.resolve"

// Support returns the capability support contract for
// POST /api/v0/ownership/resolve: unsupported in local_lightweight (requires
// the authoritative graph), and exact-ceiling supported in
// local_authoritative, local_full_stack, and production.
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
