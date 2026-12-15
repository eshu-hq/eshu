// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import "github.com/eshu-hq/eshu/go/internal/query/querycontract"

// CapabilityToxicCombinationsList identifies the toxic-combinations list read
// capability served by Handler.
const CapabilityToxicCombinationsList = "security.toxic_combinations.list"

// CapabilitySecurityFindingsList identifies the cloud security findings list read
// capability served by Handler.
const CapabilitySecurityFindingsList = "security.findings.list"

// CapabilitySecurityFindingsSummary identifies the grouped cloud security
// findings summary read capability served by Handler.
const CapabilitySecurityFindingsSummary = "security.findings.summary"

// CapabilitySecurityFindingsCoverage identifies the per-account, per-region
// AWS scan coverage matrix read capability served by Handler.
const CapabilitySecurityFindingsCoverage = "security.findings.coverage"

// CapabilitySecurityCVECorrelation identifies the cross-domain CVE correlation
// read capability served by Handler.
const CapabilitySecurityCVECorrelation = "security.cve.correlation"

// CapabilitySecurityPostureSummary identifies the composite DevSecOps posture
// summary read capability served by Handler.
const CapabilitySecurityPostureSummary = "security.posture.summary"

// CapabilitySecurityRemediationTopActions identifies the ranked top remediation
// actions read capability served by Handler.
const CapabilitySecurityRemediationTopActions = "security.remediation.top_actions"

// CapabilitySecurityRemediationResources identifies the per-resource finding
// remediation rollup capability served by Handler.
const CapabilitySecurityRemediationResources = "security.remediation.resources"

// CapabilitySecurityGroups identifies the security-group ingress/egress posture
// read capability served by Handler.
const CapabilitySecurityGroups = "security.network.security_groups"

// CapabilitySecurityEdgeCloudflare identifies the Cloudflare edge & origin-bypass
// posture read capability served by Handler.
const CapabilitySecurityEdgeCloudflare = "security.edge.cloudflare"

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
		querycontract.CapabilityRegistration{
			Capability: CapabilitySecurityFindingsList,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &truthDerived,
				LocalFullStackMax:     &truthDerived,
				ProductionMax:         &truthDerived,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
		querycontract.CapabilityRegistration{
			Capability: CapabilitySecurityFindingsSummary,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &truthDerived,
				LocalFullStackMax:     &truthDerived,
				ProductionMax:         &truthDerived,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
		querycontract.CapabilityRegistration{
			Capability: CapabilitySecurityFindingsCoverage,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &truthDerived,
				LocalFullStackMax:     &truthDerived,
				ProductionMax:         &truthDerived,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
		querycontract.CapabilityRegistration{
			Capability: CapabilitySecurityCVECorrelation,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &truthDerived,
				LocalFullStackMax:     &truthDerived,
				ProductionMax:         &truthDerived,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
		querycontract.CapabilityRegistration{
			Capability: CapabilitySecurityPostureSummary,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &truthDerived,
				LocalFullStackMax:     &truthDerived,
				ProductionMax:         &truthDerived,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
		querycontract.CapabilityRegistration{
			Capability: CapabilitySecurityRemediationTopActions,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &truthDerived,
				LocalFullStackMax:     &truthDerived,
				ProductionMax:         &truthDerived,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
		querycontract.CapabilityRegistration{
			Capability: CapabilitySecurityRemediationResources,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &truthDerived,
				LocalFullStackMax:     &truthDerived,
				ProductionMax:         &truthDerived,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
		querycontract.CapabilityRegistration{
			Capability: CapabilitySecurityGroups,
			Support: querycontract.CapabilitySupport{
				LocalLightweightMax:   nil,
				LocalAuthoritativeMax: &truthDerived,
				LocalFullStackMax:     &truthDerived,
				ProductionMax:         &truthDerived,
				RequiredProfile:       querycontract.ProfileLocalAuthoritative,
			},
		},
		querycontract.CapabilityRegistration{
			Capability: CapabilitySecurityEdgeCloudflare,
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
