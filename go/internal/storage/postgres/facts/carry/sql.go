// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package carry

// sourceGenerationCTE names the carry source: the scope's newest pending or
// active generation other than the one being committed. The ordering matches
// the freshness and unchanged-skip lookups, so every reader agrees on which
// generation is "newest". Two indexes bound it:
// scope_generations_scope_latest_lookup_idx (scope_id, ingested_at DESC,
// generation_id DESC) and the pending/active partial index
// scope_generations_active_pending_activity_idx; the planner picks one by
// statistics, and the live plan test accepts either.
const sourceGenerationCTE = `
source AS (
    SELECT generation.generation_id
    FROM scope_generations AS generation
    WHERE generation.scope_id = $1
      AND generation.generation_id <> $2
      AND generation.status IN ('pending', 'active')
    ORDER BY generation.ingested_at DESC, generation.generation_id DESC
    LIMIT 1
)`

// readCarrySourceQuery reads the source generation and every row of it that
// matches a slice, in one statement snapshot.
//
// $3/$4/$9 pair each carried fact kind with its payload service field and, for
// sole-loader-only fixed-service kinds (such as Trusted Advisor, #12482), its
// fixed service name; $5/$6/$10 pair each slice's service, region, and
// sole-loader flag ('true' or 'false'); $7 is the global region that also
// matches every non-sole-loader regional slice; $8 is the distinct non-empty
// service fields in $4; $11 is the active fixed-service fact kinds that match
// at least one sole-loader slice. The fact read is bounded by (scope_id,
// generation_id) through fact_records_scope_generation_idx (which also takes
// fact_kind = ANY($3) as an index condition) or
// fact_records_scope_generation_keyset_idx (which filters fact_kind after the
// index); the planner picks one by statistics. The EXISTS predicate repeats
// the service check without the per-kind pairing, so the planner can drop
// other services' rows before the selector join; fixed-service kinds bypass
// that payload-field check via fact_kind = ANY($11::text[]) only when a
// matching sole-loader slice is active. Without the service prefilter, the
// nested-loop plan shape materialized every candidate row, rescanned it once
// per selector, and spilled to disk on a relationship-heavy source; with it
// that shape filters right after the index scan. In the hash-join shape the
// predicate runs after the joins, which are already cheap. The joins check
// the per-kind service matcher and the region (or sole-loader wildcard)
// exactly either way. A row that matches more than one slice is returned once,
// for the lowest slice ordinal. The LEFT JOIN returns one all-NULL row when
// the source exists but nothing matched, and no row when there is no source.
const readCarrySourceQuery = `
WITH ` + sourceGenerationCTE + `,
selectors AS (
    SELECT selector.fact_kind, selector.service_key, selector.fixed_service
    FROM unnest($3::text[], $4::text[], $9::text[]) AS selector(fact_kind, service_key, fixed_service)
),
slices AS (
    SELECT slice.service, slice.region, slice.sole_loader, slice.ordinal
    FROM unnest($5::text[], $6::text[], $10::text[]) WITH ORDINALITY AS slice(service, region, sole_loader, ordinal)
)
SELECT
    source.generation_id,
    matched.ordinal,
    matched.fact_kind,
    matched.stable_fact_key,
    matched.schema_version,
    matched.source_confidence,
    matched.source_system,
    matched.source_fact_key,
    matched.source_uri,
    matched.source_record_id,
    matched.observed_at,
    matched.is_tombstone,
    matched.payload
FROM source
LEFT JOIN LATERAL (
    SELECT DISTINCT ON (fact.fact_id)
        slice.ordinal,
        fact.fact_kind,
        fact.stable_fact_key,
        fact.schema_version,
        fact.source_confidence,
        fact.source_system,
        fact.source_fact_key,
        fact.source_uri,
        fact.source_record_id,
        fact.observed_at,
        fact.is_tombstone,
        fact.payload::text AS payload
    FROM fact_records AS fact
    JOIN selectors AS selector
      ON selector.fact_kind = fact.fact_kind
    JOIN slices AS slice
      ON (
          (selector.fixed_service <> ''
              AND slice.sole_loader = 'true'
              AND selector.fixed_service = slice.service)
          OR
          (selector.service_key <> ''
              AND fact.payload ->> selector.service_key = slice.service
              AND (slice.sole_loader = 'true' OR fact.payload ->> 'region' IN (slice.region, $7)))
      )
    WHERE fact.scope_id = $1
      AND fact.generation_id = source.generation_id
      AND fact.fact_kind = ANY($3::text[])
      AND (
          fact.fact_kind = ANY($11::text[])
          OR EXISTS (
              SELECT 1
              FROM unnest($8::text[]) AS service_key(field)
              WHERE fact.payload ->> service_key.field = ANY($5::text[])
          )
      )
    ORDER BY fact.fact_id, slice.ordinal
) AS matched ON TRUE
ORDER BY matched.fact_kind, matched.stable_fact_key
`

// verifySourceQuery repeats the source lookup with a row lock. It runs inside
// the commit transaction, after the committer has taken the scope row lock
// and upserted the new generation. It records
// the carry markers on the new generation only when the newest pending or
// active predecessor is still the source the rows were read from. FOR SHARE
// holds the source row against a concurrent status change until commit; a
// change that commits first is seen by the EvalPlanQual recheck and drops
// the row, so the UPDATE matches nothing. The caller treats any row count
// other than one as a moved source and rolls the whole commit back.
const verifySourceQuery = `
WITH source AS (
    SELECT generation.generation_id
    FROM scope_generations AS generation
    WHERE generation.scope_id = $1
      AND generation.generation_id <> $2
      AND generation.status IN ('pending', 'active')
    ORDER BY generation.ingested_at DESC, generation.generation_id DESC
    LIMIT 1
    FOR SHARE OF generation
)
UPDATE scope_generations AS target
SET payload = COALESCE(target.payload, '{}'::jsonb)
    || jsonb_build_object('aws_carry_forward', $4::jsonb)
FROM source
WHERE target.scope_id = $1
  AND target.generation_id = $2
  AND source.generation_id = $3
`
