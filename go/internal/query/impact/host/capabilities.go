// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

var truthDerived = querycontract.TruthLevelDerived

func init() {
	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{
			Capability: Capability,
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
