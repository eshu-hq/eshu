// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "strings"

// listGenerationLifecycleQuery returns one bounded, ordered page of scope
// generation lifecycle rows joined with their owning scope identity, the
// per-generation fact_work_items queue rollup, the latest per-generation
// failure, and active aws_warning summaries.
//
// Bounding and ordering contract:
//   - Every optional filter is bypassed when its parameter is the empty string
//     (or, for status, the empty string). A blank scope_id / repository /
//     generation_id / collector_kind / source_system / status matches all rows
//     for that predicate, so the handler enforces scope expectations.
//   - paged_generations applies all scope/generation filters, grant predicates,
//     ORDER BY observed_at DESC, generation_id ASC, and LIMIT $7 FIRST so all
//     correlated LATERAL probes (fact_work_items queue/failure and fact_records
//     aws_warning) execute only for the <= LIMIT paged rows, never for every
//     candidate generation in the database.
//   - The queue rollup is computed by a correlated LATERAL aggregate over
//     fact_work_items for the exact (scope_id, generation_id) pair, so counts
//     never leak across generations.
//   - The latest failure is the most recently updated fact_work_items row for
//     the generation that carries a failure_class, chosen by a LATERAL
//     ORDER BY updated_at DESC, work_item_id DESC LIMIT 1.
//   - The aws_warning rollup is computed by a correlated LATERAL aggregate over
//     fact_records seeking (scope_id, generation_id, fact_kind = 'aws_warning')
//     on fact_records_scope_generation_idx with is_tombstone = FALSE.
//   - Ordering is deterministic: observed_at DESC, generation_id ASC. The
//     handler fetches limit+1 rows to compute truncation; the storage layer
//     applies the LIMIT verbatim.
//
// Parameter order:
//
//	$1 scope_id         (empty bypasses)
//	$2 repository       (empty bypasses; matches source_key for repository scopes)
//	$3 collector_kind   (empty bypasses)
//	$4 source_system    (empty bypasses)
//	$5 generation_id    (empty bypasses)
//	$6 status           (empty bypasses)
//	$7 limit            (row cap; handler passes page limit + 1)
//	$8 scoped           (false bypasses the grant predicate entirely)
//	$9 allowed repository ids (grant; matched against source_key)
//	$10 allowed scope ids     (grant; matched against generation.scope_id)
//
// The grant positions are contract: TestListGenerationLifecyclePassesGrantToQuery
// asserts each by index and TestFreshnessGrantPredicatesArePresentInTheShippedSQL
// asserts the predicate text, so renumbering without updating both fails loudly
// rather than silently binding the grant to the wrong argument.
const listGenerationLifecycleCTEHead = `
WITH paged_generations AS (
    SELECT
        generation.scope_id,
        generation.generation_id,
        scope.scope_kind,
        scope.source_system,
        scope.collector_kind,
        COALESCE(scope.active_generation_id, '') AS current_active_generation_id,
        (scope.active_generation_id IS NOT NULL
            AND scope.active_generation_id = generation.generation_id) AS is_active,
        generation.trigger_kind,
        COALESCE(generation.freshness_hint, '') AS freshness_hint,
        generation.status,
        generation.observed_at,
        generation.ingested_at,
        generation.activated_at,
        generation.superseded_at
    FROM scope_generations AS generation
    JOIN ingestion_scopes AS scope
        ON scope.scope_id = generation.scope_id
    WHERE ($1 = '' OR generation.scope_id = $1)
      AND ($2 = '' OR (scope.scope_kind = 'repository' AND scope.source_key = $2))
      AND ($3 = '' OR scope.collector_kind = $3)
      AND ($4 = '' OR scope.source_system = $4)
      AND ($5 = '' OR generation.generation_id = $5)
      AND ($6 = '' OR generation.status = $6)
      -- Grant binding (#5167). Applied to the ROW, not to a selector, because this
      -- route also filters on generation_id, collector_kind, source_system and
      -- status: a caller that supplies only generation_id would otherwise reach any
      -- tenant's generation. A repository grant authorizes a repository-kind scope
      -- through source_key, mirroring the dead-letter and invalid-facts readers --
      -- the raw scope_id normally differs from that key, so comparing scope_id
      -- alone would also deny a token its own scope.
      AND ($8::boolean = false
           OR (scope.scope_kind = 'repository' AND scope.source_key = ANY($9))
           OR generation.scope_id = ANY($10))
    ORDER BY generation.observed_at DESC, generation.generation_id ASC
    LIMIT $7`

const listGenerationLifecycleOuterSelect = `
)
SELECT
    generation.scope_id,
    generation.generation_id,
    generation.scope_kind,
    generation.source_system,
    generation.collector_kind,
    generation.current_active_generation_id,
    generation.is_active,
    generation.trigger_kind,
    generation.freshness_hint,
    generation.status,
    generation.observed_at,
    generation.ingested_at,
    generation.activated_at,
    generation.superseded_at,
    COALESCE(queue.total_count, 0) AS total_count,
    COALESCE(queue.outstanding_count, 0) AS outstanding_count,
    COALESCE(queue.in_flight_count, 0) AS in_flight_count,
    COALESCE(queue.retrying_count, 0) AS retrying_count,
    COALESCE(queue.succeeded_count, 0) AS succeeded_count,
    COALESCE(queue.failed_count, 0) AS failed_count,
    COALESCE(queue.dead_letter_count, 0) AS dead_letter_count,
    COALESCE(failure.failure_class, '') AS failure_class,
    COALESCE(failure.failure_message, '') AS failure_message,
    COALESCE(failure.status, '') AS failure_work_item_status,
    failure.updated_at AS failure_observed_at,
    COALESCE(warnings.aws_warnings_json, '[]') AS aws_warnings_json,
    COALESCE(failure.failure_details, '') AS failure_details
FROM paged_generations AS generation
LEFT JOIN LATERAL (
    SELECT
        COUNT(*) AS total_count,
        COUNT(*) FILTER (WHERE work.status IN ('pending', 'claimed', 'running', 'retrying')) AS outstanding_count,
        COUNT(*) FILTER (WHERE work.status IN ('claimed', 'running')) AS in_flight_count,
        COUNT(*) FILTER (WHERE work.status = 'retrying') AS retrying_count,
        COUNT(*) FILTER (WHERE work.status = 'succeeded') AS succeeded_count,
        COUNT(*) FILTER (WHERE work.status = 'failed') AS failed_count,
        COUNT(*) FILTER (WHERE work.status = 'dead_letter') AS dead_letter_count
    FROM fact_work_items AS work
    WHERE work.scope_id = generation.scope_id
      AND work.generation_id = generation.generation_id
) AS queue ON TRUE
LEFT JOIN LATERAL (
    SELECT
        work.failure_class,
        work.failure_message,
        work.failure_details,
        work.status,
        work.updated_at
    FROM fact_work_items AS work
    WHERE work.scope_id = generation.scope_id
      AND work.generation_id = generation.generation_id
      AND work.failure_class IS NOT NULL
      AND work.failure_class <> ''
    ORDER BY work.updated_at DESC, work.work_item_id DESC
    LIMIT 1
) AS failure ON TRUE
LEFT JOIN LATERAL (
    SELECT
        COALESCE(
            json_agg(
                json_build_object(
                    'warning_kind', w.warning_kind,
                    'error_class', w.error_class,
                    'service_kind', w.service_kind,
                    'effect', w.effect
                )
            ),
            '[]'::json
        )::text AS aws_warnings_json
    FROM (
        SELECT
            COALESCE(fr.payload->>'warning_kind', '') AS warning_kind,
            COALESCE(fr.payload->>'error_class', '') AS error_class,
            COALESCE(fr.payload->>'service_kind', '') AS service_kind,
            COALESCE(fr.payload->'attributes'->>'effect', '') AS effect
        FROM fact_records AS fr
        WHERE fr.scope_id = generation.scope_id
          AND fr.generation_id = generation.generation_id
          AND fr.fact_kind = 'aws_warning'
          AND fr.is_tombstone = FALSE
        ORDER BY fr.observed_at DESC, fr.fact_id ASC
        LIMIT 257
    ) AS w
) AS warnings ON TRUE
ORDER BY generation.observed_at DESC, generation.generation_id ASC
`

var listGenerationLifecycleQuery = strings.Join([]string{
	listGenerationLifecycleCTEHead,
	listGenerationLifecycleOuterSelect,
}, "")

// listGenerationLifecycleOffsetQuery binds zero-based offset pagination ($11)
// inside paged_generations so LATERAL rollups execute only for the paged slice.
var listGenerationLifecycleOffsetQuery = strings.Join([]string{
	listGenerationLifecycleCTEHead,
	"\n    OFFSET $11",
	listGenerationLifecycleOuterSelect,
}, "")
