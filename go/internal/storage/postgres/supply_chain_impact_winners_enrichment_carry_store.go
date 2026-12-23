// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// This file implements the durable side of the #11466/#13189 enrichment
// first-carry stamp (supply_chain_impact_winners_enrichment_first_carry,
// migrations 359 and 553): one row per (canonical_key, enrichment_source)
// holding the first instant the winners-visible row carried that source's
// current value plus the stamp-time enrichment generation anchor
// (anchor_generation_id, anchor_ingested_at, anchor_fact_id), claimed
// set-once per value inside the resweep transaction.
//
// The carry runs after the rebuild on the single-transaction full path (and
// in the final step of the bounded full sweep) and after the keyed apply on the
// keyed path, in the same transaction. The INSERT reads the just-reconciled
// winners rows, so a value the resweep just wrote is stamped with the same
// stamp S the resweep stamped its row version with, and a concurrent reader
// never sees a winner without its carry. A materialized pre-filter against
// existing stamps drops unchanged (canonical_key, enrichment_source,
// value_identity) rows before the LATERAL anchor lookup, so steady-state
// unchanged rows touch fact_records zero times and write nothing (no WAL
// churn on unchanged values, no live QA writes during the drain). Only a
// brand-new stamp or a value change (EPSS rescore, KEV flip) resolves its
// enrichment generation anchor from the winner's own evidence_fact_ids
// (pruned to domain_family = 'supply_chain') and advances the stamp and
// anchor together. On a cisa_kev true -> false flip, anchor_fact_kind is NULL,
// so the ON CONFLICT update clears the stale true anchor to NULL; pre-553
// rows keep NULL anchors until their next value flip (no backfill). A claim
// failure fails the resweep: a reconciled winner without its stamp would
// silently report an unmeasurable lag.
//
// The value identities are read from the winner payload's existing fields,
// never written back: selected_epss_score_date provenance for first_epss
// (absent or empty selects no row), and the top-level known_exploited flag
// for cisa_kev (missing reads as false). No payload, SDK, or factschema
// change backs this stamp. The closed source pair is enforced by the
// table's CHECK; widening it takes a new migration per #7002.
//
// The carry statements are NOT part of the winners contract pin
// (supplyChainImpactWinnersContractStatements): they never change which
// winners a resweep produces for the same facts, only the stamp table beside
// them, so no contract bump or re-pin rides with them.

// claimSupplyChainImpactWinnersEnrichmentCarryConflictTail is the shared
// set-once-per-value guard: an incoming value that matches the stored one
// writes nothing, so rewrites and same-value re-ingests never move the
// stamp or its frozen anchor or churn WAL. When value_identity flips, the
// anchor columns update from EXCLUDED (setting them on a new/flipped anchor
// and clearing them to NULL on a cisa_kev true -> false flip).
const claimSupplyChainImpactWinnersEnrichmentCarryConflictTail = `
ON CONFLICT (canonical_key, enrichment_source) DO UPDATE SET
    value_identity = EXCLUDED.value_identity,
    first_carried_at = EXCLUDED.first_carried_at,
    anchor_generation_id = EXCLUDED.anchor_generation_id,
    anchor_ingested_at = EXCLUDED.anchor_ingested_at,
    anchor_fact_id = EXCLUDED.anchor_fact_id
WHERE supply_chain_impact_winners_enrichment_first_carry.value_identity IS DISTINCT FROM EXCLUDED.value_identity`

// claimSupplyChainImpactWinnersEnrichmentCarryPrefix projects the candidate
// (canonical_key, enrichment_source, value_identity, anchor_fact_kind,
// evidence_fact_ids) rows from supply_chain_impact_canonical_winners in one
// pass per winner row. Keyed resweeps append WHERE winnersStoredIdentMatch
// before claimSupplyChainImpactWinnersEnrichmentCarrySuffix.
const claimSupplyChainImpactWinnersEnrichmentCarryPrefix = `
WITH changed AS MATERIALIZED (
    SELECT carried.canonical_key,
        carried.enrichment_source,
        carried.value_identity,
        carried.anchor_fact_kind,
        carried.evidence_fact_ids
    FROM (
        SELECT w.canonical_key,
            v.enrichment_source,
            v.value_identity,
            v.anchor_fact_kind,
            w.payload->'evidence_fact_ids' AS evidence_fact_ids
        FROM supply_chain_impact_canonical_winners AS w
        CROSS JOIN LATERAL (
            VALUES
                (
                    'first_epss',
                    NULLIF(w.payload->'provenance'->>'selected_epss_score_date', ''),
                    'vulnerability.epss_score'
                ),
                (
                    'cisa_kev',
                    COALESCE(w.payload->>'known_exploited', 'false'),
                    CASE
                        WHEN COALESCE(w.payload->>'known_exploited', 'false') = 'true'
                        THEN 'vulnerability.known_exploited'
                        ELSE NULL
                    END
                )
        ) AS v(enrichment_source, value_identity, anchor_fact_kind)`

// claimSupplyChainImpactWinnersEnrichmentCarrySuffix filters out unchanged
// stamps before the LATERAL anchor lookup (AS MATERIALIZED keeps the planner
// from commuting the LATERAL lookup ahead of the existing-stamp filter),
// resolves the earliest enrichment generation anchor strictly from each
// changed winner's own evidence_fact_ids on the supply_chain partition, and
// applies the set-once-per-value upsert guard.
const claimSupplyChainImpactWinnersEnrichmentCarrySuffix = `    ) AS carried
    LEFT JOIN supply_chain_impact_winners_enrichment_first_carry AS existing
        ON existing.canonical_key = carried.canonical_key
       AND existing.enrichment_source = carried.enrichment_source
    WHERE carried.value_identity IS NOT NULL
      AND (
          existing.canonical_key IS NULL
          OR existing.value_identity IS DISTINCT FROM carried.value_identity
      )
)
INSERT INTO supply_chain_impact_winners_enrichment_first_carry (
    canonical_key,
    enrichment_source,
    value_identity,
    first_carried_at,
    anchor_generation_id,
    anchor_ingested_at,
    anchor_fact_id
)
SELECT changed.canonical_key,
    changed.enrichment_source,
    changed.value_identity,
    $1,
    anchor.generation_id,
    anchor.ingested_at,
    anchor.fact_id
FROM changed
LEFT JOIN LATERAL (
    SELECT f.generation_id,
        g.ingested_at,
        f.fact_id
    FROM jsonb_array_elements_text(
        CASE
            WHEN jsonb_typeof(changed.evidence_fact_ids) = 'array'
            THEN changed.evidence_fact_ids
            ELSE '[]'::jsonb
        END
    ) AS ef(fact_id)
    JOIN fact_records AS f
        ON f.fact_id = ef.fact_id
       AND f.domain_family = 'supply_chain'
       AND f.fact_kind = changed.anchor_fact_kind
    JOIN scope_generations AS g
        ON g.generation_id = f.generation_id
    WHERE changed.anchor_fact_kind IS NOT NULL
    ORDER BY g.ingested_at ASC, f.fact_id ASC
    LIMIT 1
) AS anchor ON TRUE` + claimSupplyChainImpactWinnersEnrichmentCarryConflictTail

// claimSupplyChainImpactWinnersEnrichmentCarryFullSQL stamps every current
// winner in the resweep transaction. $1 is the resweep stamp S: the same
// instant the rebuild stamped the row versions it (re)wrote, so a value
// carried by a changed row is stamped with its row's own materialized_at
// alongside the enrichment generation anchor frozen at stamp time.
// A never-stamped value on an unchanged row (for example a value that
// landed before this stamp table deployed) is stamped at S and reads as a
// backfill the cohort rule excludes by T0; it is never back-estimated.
const claimSupplyChainImpactWinnersEnrichmentCarryFullSQL = claimSupplyChainImpactWinnersEnrichmentCarryPrefix + "\n" +
	claimSupplyChainImpactWinnersEnrichmentCarrySuffix

// claimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL stamps only the
// identifier set the keyed tick recomputed, through the same stored-to-sets
// match the keyed apply's delete uses. A key outside the set did not change
// on this tick, so its stamp (or its absence, which only a full resweep
// backfills) is already correct; scanning only the set keeps the keyed
// tick's cost proportional to the tick, not the table.
const claimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL = claimSupplyChainImpactWinnersEnrichmentCarryPrefix + `
        WHERE ` + winnersStoredIdentMatch + "\n" +
	claimSupplyChainImpactWinnersEnrichmentCarrySuffix

// claimSupplyChainImpactWinnersEnrichmentFirstCarry claims the #11466
// carry stamps for the winners the resweep just reconciled. keyed selects
// the identifier-set statement for a keyed tick; every other resweep runs
// the full statement. stamp is the resweep's row-version stamp S (or the
// keyed candidate), so a newly carried value shares its row's
// materialized_at. A claim failure fails the resweep: an unstamped winner
// would silently drop out of the arrival-to-rescore cohort.
func claimSupplyChainImpactWinnersEnrichmentFirstCarry(
	ctx context.Context,
	tx db.Transaction,
	keyed bool,
	stamp time.Time,
) error {
	statement := claimSupplyChainImpactWinnersEnrichmentCarryFullSQL
	if keyed {
		statement = claimSupplyChainImpactWinnersEnrichmentCarryKeyedSQL
	}
	if _, err := tx.ExecContext(ctx, statement, stamp); err != nil {
		return fmt.Errorf("claim supply chain impact winners enrichment first carry: %w", err)
	}
	return nil
}
