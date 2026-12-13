// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

// Capability identifiers for the migration 497 supply-chain read-model routes.
const (
	CapabilitySBOMComponents       = "supply_chain.sbom_components.list"
	CapabilityCodeScanningAlerts   = "supply_chain.code_scanning_alerts.list"
	CapabilitySecretScanningAlerts = "supply_chain.secret_scanning_alerts.list"
)

// CapabilitySupport returns the profile matrix entry shared by all three
// supply-chain read-model list routes (requires Postgres read models).
func CapabilitySupport() querycontract.CapabilitySupport {
	exact := querycontract.TruthLevelExact
	return querycontract.CapabilitySupport{
		LocalLightweightMax:   nil,
		LocalAuthoritativeMax: &exact,
		LocalFullStackMax:     &exact,
		ProductionMax:         &exact,
		RequiredProfile:       querycontract.ProfileLocalAuthoritative,
	}
}
