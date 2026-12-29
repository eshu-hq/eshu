// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

// SupplyChainImpactStatus names the reducer decision for one vulnerability
// impact finding.
type SupplyChainImpactStatus string

// SupplyChainImpactAffectedExact defines a supply-chain domain constant in the finding package.
const

// SupplyChainImpactAffectedExact means package identity and observed
// version match the affected package evidence exactly.
SupplyChainImpactAffectedExact SupplyChainImpactStatus = "affected_exact"

// SupplyChainImpactAffectedDerived defines a supply-chain domain constant in the finding package.
const

// SupplyChainImpactAffectedDerived means impact follows from SBOM, image,
// repository, or runtime joins after package identity is established.
SupplyChainImpactAffectedDerived SupplyChainImpactStatus = "affected_derived"

// SupplyChainImpactPossiblyAffected defines a supply-chain domain constant in the finding package.
const

// SupplyChainImpactPossiblyAffected means advisory evidence exists but
// package identity or version precision is incomplete.
SupplyChainImpactPossiblyAffected SupplyChainImpactStatus = "possibly_affected"

// SupplyChainImpactNotAffectedKnownFixed defines a supply-chain domain constant in the finding package.
const

// SupplyChainImpactNotAffectedKnownFixed means the observed version is at
// or beyond a source-reported fixed version under Eshu's conservative
// numeric version comparison.
SupplyChainImpactNotAffectedKnownFixed SupplyChainImpactStatus = "not_affected_known_fixed"

// SupplyChainImpactUnknown defines a supply-chain domain constant in the finding package.
const

// SupplyChainImpactUnknown means vulnerability source truth exists but Eshu
// lacks enough package or runtime evidence to decide impact.
SupplyChainImpactUnknown SupplyChainImpactStatus = "unknown_impact"

// SupplyChainImpactStatuses executes supply-chain reducer logic in the finding package.
func SupplyChainImpactStatuses() []SupplyChainImpactStatus {
	return []SupplyChainImpactStatus{
		SupplyChainImpactAffectedExact,
		SupplyChainImpactAffectedDerived,
		SupplyChainImpactPossiblyAffected,
		SupplyChainImpactNotAffectedKnownFixed,
		SupplyChainImpactUnknown,
	}
}
