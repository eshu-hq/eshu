// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

const (
	// ProvidersCapability is the capability id GET /api/v0/terraform/providers serves.
	ProvidersCapability = "terraform_catalog.providers.list"
	// ModulesCapability is the capability id GET /api/v0/terraform/modules serves.
	ModulesCapability = "terraform_catalog.modules.list"
)

// ProvidersSupport returns the capability support matrix row for
// GET /api/v0/terraform/providers.
func ProvidersSupport() querycontract.CapabilitySupport {
	return catalogSupport()
}

// ModulesSupport returns the capability support matrix row for
// GET /api/v0/terraform/modules.
func ModulesSupport() querycontract.CapabilitySupport {
	return catalogSupport()
}

func catalogSupport() querycontract.CapabilitySupport {
	localAuthoritativeMax := querycontract.TruthLevelDerived
	localFullStackMax := querycontract.TruthLevelDerived
	productionMax := querycontract.TruthLevelDerived
	return querycontract.CapabilitySupport{
		LocalLightweightMax:   nil,
		LocalAuthoritativeMax: &localAuthoritativeMax,
		LocalFullStackMax:     &localFullStackMax,
		ProductionMax:         &productionMax,
		RequiredProfile:       querycontract.ProfileLocalAuthoritative,
	}
}
