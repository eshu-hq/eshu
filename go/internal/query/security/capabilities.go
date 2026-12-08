// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

// CapabilityToxicCombinationsList identifies the toxic-combinations list read
// capability served by Handler.
const CapabilityToxicCombinationsList = "security.toxic_combinations.list"

var truthDerived = querycontract.TruthLevelDerived

func init() {
	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{
			Capability: CapabilityToxicCombinationsList,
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
