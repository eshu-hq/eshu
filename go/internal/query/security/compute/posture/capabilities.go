// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package posture

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

const (
	// CapabilityComputePostureList identifies the fleet compute vulnerability
	// posture list capability served by GET /api/v0/security/compute-posture.
	CapabilityComputePostureList = "security.compute_posture.list"

	// CapabilityComputePostureSummary identifies the grouped fleet compute
	// posture summary capability served by
	// GET /api/v0/security/compute-posture/summary.
	CapabilityComputePostureSummary = "security.compute_posture.summary"
)

var truthDerived = querycontract.TruthLevelDerived

func init() {
	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{
			Capability: CapabilityComputePostureList,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &truthDerived,
				LocalFullStackMax:     &truthDerived,
				ProductionMax:         &truthDerived,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
		querycontract.CapabilityRegistration{
			Capability: CapabilityComputePostureSummary,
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
