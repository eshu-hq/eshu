// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// The key_presence fill walks the supports table and sets the key-presence
// bitmask of every row the writer did not fill, in resumable steps (#9975
// round 6). It is the stable-key fill's twin: one marker row in the same
// backfill table, a resumable (scope, generation, fact) cursor advanced in
// the chunk's own transaction, chunks under the pair's conflict-domain lock,
// completion only after a sliced disagreement-0 verification. The marker,
// ensure, read, advance, restart and verification-cursor statements are the
// supports backfill's (they act on a marker by name); the walk, the fill and
// the verification below are this job's.
//
// Unlike the stable-key fill, this fill's marker gates a reader: the keyed
// tick runs the triple-guarded probe only after this marker completes, so the
// probe never sees a fail-open row. The marker completes only on a clean
// verification, which restarts the sweep on any disagreement — including rows
// an old binary wrote with DEFAULT 0 bits — so the flip waits for the
// rollout to drain old writers the same way every marker-gated cutover does.

const (
	// SupplyChainImpactKeyPresenceFillMarker names the fill's marker row in
	// supply_chain_impact_finding_supports_backfill. It is a second row beside
	// the supports and stable-key markers and never touches them.
	SupplyChainImpactKeyPresenceFillMarker = "supply_chain_impact_key_presence_fill_v1"

	// SupplyChainImpactKeyPresenceFillContractVersion is the contract_version the
	// fill's marker row carries. It must never exceed
	// SupplyChainImpactSupportsContractVersion: the readiness predicate and the
	// readers refuse on any marker row whose contract_version is above their own
	// (supplyChainImpactSupportsReadySQL, "contract_version > $2"), so a fill marker
	// above the supports version would turn every supports reader to 503. A test pins
	// the bound.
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
