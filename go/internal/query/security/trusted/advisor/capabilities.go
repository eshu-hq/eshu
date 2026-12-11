// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisor

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

const (
	// CapabilityChecksSummary identifies GET /api/v0/security/trusted-advisor/checks/summary.
	CapabilityChecksSummary = "security.trusted_advisor.checks.summary"
	// CapabilityChecksList identifies GET /api/v0/security/trusted-advisor/checks.
	CapabilityChecksList = "security.trusted_advisor.checks.list"
	// CapabilityResourcesList identifies GET /api/v0/security/trusted-advisor/resources.
	CapabilityResourcesList = "security.trusted_advisor.resources.list"
)

var truthDerived = querycontract.TruthLevelDerived

func init() {
	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{
			Capability: CapabilityChecksSummary,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &truthDerived,
				LocalFullStackMax:     &truthDerived,
				ProductionMax:         &truthDerived,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
		querycontract.CapabilityRegistration{
			Capability: CapabilityChecksList,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &truthDerived,
				LocalFullStackMax:     &truthDerived,
				ProductionMax:         &truthDerived,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
		querycontract.CapabilityRegistration{
			Capability: CapabilityResourcesList,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &truthDerived,
				LocalFullStackMax:     &truthDerived,
				ProductionMax:         &truthDerived,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
	)
}
