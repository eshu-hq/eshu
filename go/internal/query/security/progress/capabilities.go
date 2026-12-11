// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

// CapabilityRemediationProgress identifies the longitudinal remediation
// progress and Jira ticket verification read capability served by
// GET /api/v0/security/remediation/progress.
const CapabilityRemediationProgress = "security.remediation.progress"

var truthDerived = querycontract.TruthLevelDerived

func init() {
	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{
			Capability: CapabilityRemediationProgress,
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
