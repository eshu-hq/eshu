// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

// SupplyChainImpactPossiblyAffected means advisory evidence exists but
// package identity or version precision is incomplete.
const SupplyChainImpactPossiblyAffected SupplyChainImpactStatus = "possibly_affected"

// SupplyChainImpactAffectedDerived means impact follows from SBOM, image,
// repository, or runtime joins after package identity is established.
const SupplyChainImpactAffectedDerived SupplyChainImpactStatus = "affected_derived"

// SupplyChainImpactAffectedExact means package identity and observed
// version match the affected package evidence exactly.
const SupplyChainImpactAffectedExact SupplyChainImpactStatus = "affected_exact"

// SupplyChainImpactStatus names the reducer decision for one vulnerability
// impact finding.
type SupplyChainImpactStatus string
