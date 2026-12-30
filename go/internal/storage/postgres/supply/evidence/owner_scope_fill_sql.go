// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// The owner_scope_id fill walks supply_chain_impact_finding_supports and fills
// owner_scope_id on pre-Stage-1 rows in resumable steps (#11943 Stage 2A). It
// mirrors SupplyChainImpactKeyPresenceFill: one marker row in
// supply_chain_impact_finding_supports_backfill (contract_version = 1 so
// supplyChainImpactSupportsReadySQL never 503s readers), a resumable
// (scope, generation, fact) cursor advanced inside the chunk's transaction,
// bounded 500-row chunks under each pair's conflict-domain advisory lock, and
// completion only after a 20k-sliced disagreement-0 verification.
//
// Candidate pair discovery uses migration 412's partial index
// supply_chain_impact_finding_supports_legacy_scope_idx (WHERE owner_scope_id = '')
// so already-attributed rows incur zero scan cost; chunk selection, update, and
// verification compare IS DISTINCT FROM the single SQL owner_scope_id expression
// so unanchored vuln-intel:// rows with empty repository_id keep '' and verify
// cleanly with missing = 0.

const (
	// SupplyChainImpactOwnerScopeFillMarker names the Stage 2A fill's marker
	// row in supply_chain_impact_finding_supports_backfill.
	SupplyChainImpactOwnerScopeFillMarker = "supply_chain_impact_owner_scope_fill_v1"

	// SupplyChainImpactOwnerScopeFillV2Marker names the Stage 2B-1 targeted
	// repair marker (contract_version = 1) that fills pre-existing image:,
	// scanner-worker:, scanner_worker:, sbom_attestation:, and
	// sbom-attestation: supports rows without bumping the supports contract
	// version (#11943 Stage 2B-1).
	SupplyChainImpactOwnerScopeFillV2Marker = "supply_chain_impact_owner_scope_fill_v2"

	// SupplyChainImpactOwnerScopeFillContractVersion is the contract_version the
	// marker row carries. It MUST stay <= SupplyChainImpactSupportsContractVersion
	// (1): supplyChainImpactSupportsReadySQL refuses every supports reader when
	// any marker row carries contract_version > $2.
	SupplyChainImpactOwnerScopeFillContractVersion = 1

	// supplyChainImpactOwnerScopeFillMaxChunk is the hard ceiling of rows one
	// fill transaction updates under one conflict-domain lock.
	supplyChainImpactOwnerScopeFillMaxChunk = 500

	// supplyChainImpactOwnerScopeFillMaxPairsPerStep bounds how many empty-owner
	// pairs without a fillable row (for example unanchored vuln-intel:// pairs)
	// one step walks before recording the cursor and returning.
	supplyChainImpactOwnerScopeFillMaxPairsPerStep = 200
)

// supplyChainImpactOwnerScopeFillExpr returns the single SQL source of truth
// for owner_scope_id over the supports relation named by alias.
func supplyChainImpactOwnerScopeFillExpr(alias string) string {
	return pgshared.SupplyChainImpactOwnerScopeIDExpr(alias+".scope_id", "COALESCE("+alias+".payload->>'repository_id', '')")
}

// supplyChainImpactOwnerScopeFillNextPairSQL finds the next (scope, generation)
// with an empty owner_scope_id after ($1, $2) using migration 412's partial
// index supply_chain_impact_finding_supports_legacy_scope_idx.
var supplyChainImpactOwnerScopeFillNextPairSQL = `
SELECT scope_id, generation_id
FROM supply_chain_impact_finding_supports
WHERE owner_scope_id = ''
  AND (scope_id, generation_id) > ($1::text, $2::text)
ORDER BY scope_id, generation_id
LIMIT 1`

// supplyChainImpactOwnerScopeFillChunkSQL lists up to $4 supports of ($1, $2)
// whose stored owner_scope_id differs from the attribution expression after
// fact_id $3, in fact_id order.
var supplyChainImpactOwnerScopeFillChunkSQL = `
SELECT s.fact_id
FROM supply_chain_impact_finding_supports AS s
WHERE s.scope_id = $1 AND s.generation_id = $2
  AND s.owner_scope_id IS DISTINCT FROM ` + supplyChainImpactOwnerScopeFillExpr("s") + `
  AND s.fact_id > $3
ORDER BY s.fact_id
LIMIT $4`

// supplyChainImpactOwnerScopeFillUpdateSQL sets owner_scope_id on the supports
// of $1 that still disagree with the attribution expression. It touches only
// owner_scope_id and rechecks IS DISTINCT FROM so concurrent writers converge
// cleanly.
var supplyChainImpactOwnerScopeFillUpdateSQL = `
UPDATE supply_chain_impact_finding_supports AS s
SET owner_scope_id = ` + supplyChainImpactOwnerScopeFillExpr("s") + `
WHERE s.fact_id = ANY($1::text[])
  AND s.owner_scope_id IS DISTINCT FROM ` + supplyChainImpactOwnerScopeFillExpr("s")

// supplyChainImpactOwnerScopeFillVerifySliceSQL verifies one bounded interval
// of up to $4 supports after ($1, $2, $3) in (scope_id, generation_id, fact_id)
// order and counts rows whose stored owner_scope_id disagrees with the
// attribution expression. Unanchored vuln-intel:// rows with empty repository_id
// evaluate to ” and report 0 disagreements.
var supplyChainImpactOwnerScopeFillVerifySliceSQL = `
WITH slice AS MATERIALIZED (
    SELECT s.scope_id, s.generation_id, s.fact_id, s.owner_scope_id, s.payload
    FROM supply_chain_impact_finding_supports AS s
    WHERE (s.scope_id, s.generation_id) >= ($1::text, $2::text)
      AND (s.scope_id, s.generation_id, s.fact_id) > ($1::text, $2::text, $3::text)
    ORDER BY s.scope_id, s.generation_id, s.fact_id
    LIMIT $4::bigint
)
SELECT (SELECT count(*) FROM slice),
       (SELECT count(*) FROM slice AS x
        WHERE x.owner_scope_id IS DISTINCT FROM ` + supplyChainImpactOwnerScopeFillExpr("x") + `),
       (SELECT count(*) FROM slice) < $4::bigint,
       COALESCE((SELECT scope_id FROM slice ORDER BY scope_id DESC, generation_id DESC, fact_id DESC LIMIT 1), ''),
       COALESCE((SELECT generation_id FROM slice ORDER BY scope_id DESC, generation_id DESC, fact_id DESC LIMIT 1), ''),
       COALESCE((SELECT fact_id FROM slice ORDER BY scope_id DESC, generation_id DESC, fact_id DESC LIMIT 1), '')`

// supplyChainImpactOwnerScopeFillCompleteSQL stamps completion on the
// owner-scope fill marker row once the final verification slice returns 0
// disagreements.
var supplyChainImpactOwnerScopeFillCompleteSQL = `
UPDATE supply_chain_impact_finding_supports_backfill
SET completed_at = now(), updated_at = now()
WHERE marker_name = $1 AND completed_at IS NULL`

// supplyChainImpactOwnerScopeReadySQL reports whether the owner-scope fill
// marker is complete at the expected contract version.
const supplyChainImpactOwnerScopeReadySQL = `
SELECT EXISTS (
    SELECT 1
    FROM supply_chain_impact_finding_supports_backfill
    WHERE marker_name = $1
      AND completed_at IS NOT NULL
      AND contract_version = $2
)`
