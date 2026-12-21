// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// The one-shot key_presence backfill (#9975 round 6) retired in #12921
// (#13021): #11691 dropped the key_presence guards from the keyed and TOP-1
// probes, and the TOP-1 probe no longer reads this marker (gated solely on
// supply_chain_impact_known_exploited_fill_v1). The marker constants stay
// reserved to prevent collisions with historical rows in
// supply_chain_impact_finding_supports_backfill, and
// supplyChainImpactKeyPresenceFillExpr remains active for the live supports
// writer projection.

const (
	// SupplyChainImpactKeyPresenceFillMarker names the retired key-presence
	// fill's historical marker row in
	// supply_chain_impact_finding_supports_backfill. Reserved against marker
	// collisions; no live code inserts or reads it.
	SupplyChainImpactKeyPresenceFillMarker = "supply_chain_impact_key_presence_fill_v1"

	// SupplyChainImpactKeyPresenceFillContractVersion is the historical
	// contract_version the retired fill's marker row carried. Kept pinned at
	// or below SupplyChainImpactSupportsContractVersion.
	SupplyChainImpactKeyPresenceFillContractVersion = 1
)

// supplyChainImpactKeyPresenceFillExpr renders the key-presence bitmask over the
// relation named by alias: bit 1 when the payload carries package_id, 2 for
// repository_id, 4 for subject_digest. Presence is `->>` non-NULL, so an
// explicit ” counts as present while a missing key or JSON null does not.
// Advisory keys carry no bits: the keyed probe's c0/advisory legs are plain
// equalities with no guards. This is the single source of the expression the
// writer's projection (alias "fact") renders.
func supplyChainImpactKeyPresenceFillExpr(alias string) string {
	return `((CASE WHEN ` + alias + `.payload->>'package_id' IS NOT NULL THEN 1 ELSE 0 END) | (CASE WHEN ` + alias + `.payload->>'repository_id' IS NOT NULL THEN 2 ELSE 0 END) | (CASE WHEN ` + alias + `.payload->>'subject_digest' IS NOT NULL THEN 4 ELSE 0 END))`
}
