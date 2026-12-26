// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"

// resolveChangedSinceScopeQuery resolves one repository-kind (or any) scope and
// its current active generation for a changed-since diff. It accepts a scope_id
// or a repository source_key selector ($1 scope_id, $2 repository; an empty
// string bypasses that predicate). It returns the resolved scope identity, the
// current active generation id (empty when the scope has no active generation),
// the current active generation observed_at, whether that generation is a delta
// generation, and whether the scope currently has a pending generation in
// flight. current_is_delta comes from the same scope_generations row as the
// current generation id, so the delta check and the id it guards cannot come
// from different reads (#7282).
//
// Parameter order:
//
//	$1 scope_id     (empty bypasses)
//	$2 repository   (empty bypasses; matches source_key for repository scopes)
//	$3 scoped       (false bypasses the grant predicate entirely)
//	$4 allowed repository ids (grant; matched against source_key)
//	$5 allowed scope ids      (grant; matched against scope_id)
const resolveChangedSinceScopeQuery = `
	SELECT
	    scope.scope_id,
	    scope.scope_kind,
	    CASE
	        WHEN scope.scope_kind = 'repository' THEN scope.source_key
	        ELSE ''
	    END AS repository,
    COALESCE(scope.active_generation_id, '') AS current_active_generation_id,
    active_generation.observed_at AS current_observed_at,
    COALESCE(active_generation.is_delta, false) AS current_is_delta,
    EXISTS (
        SELECT 1
        FROM scope_generations AS pending
        WHERE pending.scope_id = scope.scope_id
          AND pending.status = 'pending'
    ) AS has_pending
FROM ingestion_scopes AS scope
LEFT JOIN scope_generations AS active_generation
    ON active_generation.generation_id = scope.active_generation_id
WHERE ($1 = '' OR scope.scope_id = $1)
  AND ($2 = '' OR (scope.scope_kind = 'repository' AND scope.source_key = $2))
  -- Grant binding (#5167), on the scope row rather than on the selector the
  -- caller typed. A repository grant authorizes a repository-kind scope via
  -- source_key, and the raw scope_id normally differs from that key, so a
  -- handler-side string comparison would deny a repository-granted token its
  -- own scope. Resolving to no row makes an ungranted scope indistinguishable
  -- from a missing one, which is what the caller already sees for a bad
  -- selector.
  AND ($3::boolean = false
       OR (scope.scope_kind = 'repository' AND scope.source_key = ANY($4))
       OR scope.scope_id = ANY($5))
ORDER BY scope.observed_at DESC, scope.scope_id ASC
LIMIT 1
`

// resolveChangedSinceGenerationQuery resolves the prior generation a
// changed-since diff compares against. When $2 (since_generation_id) is
// supplied, it returns that exact generation if it belongs to the scope.
// Otherwise it returns the generation that was observed at or before $3
// (since_observed_at) for the scope, preferring the most recent such generation.
// It returns the generation id, its observed_at, and whether it is a delta
// generation (#7282), or no rows when nothing matches (an explicit not-found
// signal).
//
// Parameter order:
//
//	$1 scope_id               (required, exact)
//	$2 since_generation_id    (empty falls through to observed-at resolution)
//	$3 since_observed_at      (used only when $2 is empty; the diff baseline)
const resolveChangedSinceGenerationQuery = `
SELECT
    generation.generation_id,
    generation.observed_at,
    generation.is_delta
FROM scope_generations AS generation
WHERE generation.scope_id = $1
  AND (
        ($2 <> '' AND generation.generation_id = $2)
        OR ($2 = '' AND generation.observed_at <= $3)
      )
ORDER BY
    (CASE WHEN $2 <> '' THEN 0 ELSE 1 END) ASC,
    generation.observed_at DESC,
    generation.generation_id ASC
LIMIT 1
`

// resolveChangedSinceRetentionExpiredQuery distinguishes a pruned prior
// generation from a generation id or timestamp that never belonged to the
// scope. It looks up safe hashes recorded by generation retention cleanup and
// returns the pruned generation's observed_at for the unavailable response.
//
// Parameter order:
//
//	$1 scope_id_hash
//	$2 generation_id_hash  (empty falls through to observed-at resolution)
//	$3 since_observed_at   (used only when $2 is empty)
const resolveChangedSinceRetentionExpiredQuery = `
SELECT TRUE AS retention_expired, generation_observed_at
FROM generation_retention_events
WHERE scope_id_hash = $1
  AND (
        ($2 <> '' AND generation_id_hash = $2)
        OR ($2 = '' AND generation_observed_at <= $3)
      )
ORDER BY generation_observed_at DESC
LIMIT 1
`

// changedSincePayloadDigestInput is the value every changed-since payload digest
// hashes: the fact payload, with indexed_at dropped from content_entity object
// payloads. linksfreshnessstore.PayloadDigestInput documents why and holds the
// bytes, so the read statement and the link writer (#7127 PR-3a) cannot drift.
//
// scripts/lib/golden-corpus-changed-since-sql-fragments.sh is generated from
// this constant and changedSinceExcludeReducerDerivedKinds so the golden-corpus
// changed-since oracle cannot drift from the API statement (see
// changed_since_oracle_fragments_test.go).
const changedSincePayloadDigestInput = linksfreshnessstore.PayloadDigestInput

// reducerDerivedFactKindLikePattern matches every reducer-derived fact kind.
// linksfreshnessstore.ReducerDerivedFactKindLikePattern documents it and holds
// the bytes; the changed-since diff and the collector evidence summary both
// classify reducer output through this alias.
const reducerDerivedFactKindLikePattern = linksfreshnessstore.ReducerDerivedFactKindLikePattern

// changedSinceExcludeReducerDerivedKinds keeps reducer-derived rows out of a
// changed-since scan. linksfreshnessstore.ExcludeReducerDerivedKinds documents
// it and holds the bytes, which the link writer shares.
const changedSinceExcludeReducerDerivedKinds = linksfreshnessstore.ExcludeReducerDerivedKinds

// changedSinceClassificationCTEs classifies one scope across two generations.
// A single payload per key uses one SHA-256 digest. Equal minimum digests from
// duplicate-key groups need a sorted multiset comparison: a changed non-minimum
// payload or duplicate multiplicity must not disappear into "unchanged".
// Only those ambiguous keys pay for the second scan and sorted digest arrays.
// Category and tombstone precedence match the original changed-since contract.
// Digests hash changedSincePayloadDigestInput and every scan excludes
// reducer-derived kinds (#7127).
//
// Parameter order: $1 scope_id, $2 prior generation, $3 current generation.
const changedSinceClassificationCTEs = `
WITH prior_keys AS (
    SELECT
        CASE
            WHEN fact_kind = 'file' THEN 'files'
            WHEN fact_kind = 'content_entity' THEN 'content_entities'
            ELSE 'facts'
        END AS fact_category,
        stable_fact_key,
        MIN(fact_kind) AS fact_kind,
        COUNT(*) AS row_count,
        MIN(sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8'))) AS single_payload_hash
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $2 AND is_tombstone = FALSE
      AND ` + changedSinceExcludeReducerDerivedKinds + `
    GROUP BY fact_category, stable_fact_key
),
current_active_keys AS (
    SELECT
        CASE
            WHEN fact_kind = 'file' THEN 'files'
            WHEN fact_kind = 'content_entity' THEN 'content_entities'
            ELSE 'facts'
        END AS fact_category,
        stable_fact_key,
        MIN(fact_kind) AS fact_kind,
        COUNT(*) AS row_count,
        MIN(sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8'))) AS single_payload_hash
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $3 AND is_tombstone = FALSE
      AND ` + changedSinceExcludeReducerDerivedKinds + `
    GROUP BY fact_category, stable_fact_key
),
current_tombstones AS (
    SELECT
        CASE
            WHEN fact_kind = 'file' THEN 'files'
            WHEN fact_kind = 'content_entity' THEN 'content_entities'
            ELSE 'facts'
        END AS fact_category,
        stable_fact_key,
        MIN(fact_kind) AS fact_kind
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $3 AND is_tombstone = TRUE
      AND ` + changedSinceExcludeReducerDerivedKinds + `
    GROUP BY fact_category, stable_fact_key
),
initial_classified AS MATERIALIZED (
    SELECT
        COALESCE(prior.fact_category, current.fact_category) AS fact_category,
        COALESCE(prior.stable_fact_key, current.stable_fact_key) AS stable_fact_key,
        COALESCE(current.fact_kind, tombstone.fact_kind, prior.fact_kind) AS fact_kind,
        CASE
            WHEN prior.stable_fact_key IS NULL THEN 'added'
            WHEN current.stable_fact_key IS NULL AND tombstone.stable_fact_key IS NOT NULL THEN 'retired'
            WHEN current.stable_fact_key IS NULL THEN 'superseded'
            WHEN prior.row_count IS DISTINCT FROM current.row_count THEN 'updated'
            WHEN prior.single_payload_hash IS DISTINCT FROM current.single_payload_hash THEN 'updated'
            WHEN prior.row_count > 1 THEN 'needs_multiset'
            ELSE 'unchanged'
        END AS classification
    FROM prior_keys AS prior
    FULL OUTER JOIN current_active_keys AS current
        ON current.fact_category = prior.fact_category
       AND current.stable_fact_key = prior.stable_fact_key
    LEFT JOIN current_tombstones AS tombstone
        ON tombstone.fact_category = COALESCE(prior.fact_category, current.fact_category)
       AND tombstone.stable_fact_key = COALESCE(prior.stable_fact_key, current.stable_fact_key)
),
suspect_keys AS MATERIALIZED (
    SELECT fact_category, stable_fact_key
    FROM initial_classified
    WHERE classification = 'needs_multiset'
),
prior_duplicate_rows AS MATERIALIZED (
    SELECT suspect.fact_category, fact.stable_fact_key,
        sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8')) AS payload_hash
    FROM fact_records AS fact
    JOIN suspect_keys AS suspect
        ON suspect.stable_fact_key = fact.stable_fact_key
       AND suspect.fact_category = CASE
           WHEN fact.fact_kind = 'file' THEN 'files'
           WHEN fact.fact_kind = 'content_entity' THEN 'content_entities'
           ELSE 'facts'
       END
    WHERE fact.scope_id = $1 AND fact.generation_id = $2 AND fact.is_tombstone = FALSE
      AND ` + changedSinceExcludeReducerDerivedKinds + `
),
current_duplicate_rows AS MATERIALIZED (
    SELECT suspect.fact_category, fact.stable_fact_key,
        sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8')) AS payload_hash
    FROM fact_records AS fact
    JOIN suspect_keys AS suspect
        ON suspect.stable_fact_key = fact.stable_fact_key
       AND suspect.fact_category = CASE
           WHEN fact.fact_kind = 'file' THEN 'files'
           WHEN fact.fact_kind = 'content_entity' THEN 'content_entities'
           ELSE 'facts'
       END
    WHERE fact.scope_id = $1 AND fact.generation_id = $3 AND fact.is_tombstone = FALSE
      AND ` + changedSinceExcludeReducerDerivedKinds + `
),
prior_duplicate_hashes AS (
    SELECT fact_category, stable_fact_key,
        ARRAY_AGG(payload_hash ORDER BY payload_hash) AS payload_hashes
    FROM prior_duplicate_rows
    GROUP BY fact_category, stable_fact_key
),
current_duplicate_hashes AS (
    SELECT fact_category, stable_fact_key,
        ARRAY_AGG(payload_hash ORDER BY payload_hash) AS payload_hashes
    FROM current_duplicate_rows
    GROUP BY fact_category, stable_fact_key
),
classified AS (
    SELECT fact_category, stable_fact_key, fact_kind, classification
    FROM initial_classified
    WHERE classification <> 'needs_multiset'
    UNION ALL
    SELECT suspect.fact_category, suspect.stable_fact_key, suspect.fact_kind,
        CASE
            WHEN prior_hashes.payload_hashes IS NULL
              OR current_hashes.payload_hashes IS NULL
              OR prior_hashes.payload_hashes IS DISTINCT FROM current_hashes.payload_hashes
            THEN 'updated'
            ELSE 'unchanged'
        END AS classification
    FROM initial_classified AS suspect
    LEFT JOIN prior_duplicate_hashes AS prior_hashes
        ON prior_hashes.fact_category = suspect.fact_category
       AND prior_hashes.stable_fact_key = suspect.stable_fact_key
    LEFT JOIN current_duplicate_hashes AS current_hashes
        ON current_hashes.fact_category = suspect.fact_category
       AND current_hashes.stable_fact_key = suspect.stable_fact_key
    WHERE suspect.classification = 'needs_multiset'
)
`

// changedSinceDeltaQuery evaluates the classification diff once and returns,
// for every non-empty (category, classification) bucket, its exact key count and
// its first $4 keys ordered by stable_fact_key. The caller passes
// sample_limit+1 as $4 so it can tell a truncated bucket from a full one.
//
// The whole request is one statement because every statement re-scans and
// re-hashes both generations: the former counts statement plus one samples
// statement per non-empty bucket cost 1+N diffs (#7127). classified is
// referenced twice (bucket counts, lateral samples), so PostgreSQL materializes
// it once. Buckets without a sample key cannot occur because a bucket exists
// only when it has at least one key and $4 is at least 1.
//
// Parameter order: $1 scope_id, $2 prior generation, $3 current generation,
// $4 sample fetch limit.
const changedSinceDeltaQuery = changedSinceClassificationCTEs + `
, buckets AS (
    SELECT fact_category, classification, COUNT(*) AS key_count
    FROM classified
    GROUP BY fact_category, classification
)
SELECT bucket.fact_category, bucket.classification, bucket.key_count,
       sample.stable_fact_key, sample.fact_kind
FROM buckets AS bucket
LEFT JOIN LATERAL (
    SELECT candidate.stable_fact_key, candidate.fact_kind
    FROM classified AS candidate
    WHERE candidate.fact_category = bucket.fact_category
      AND candidate.classification = bucket.classification
    ORDER BY candidate.stable_fact_key ASC
    LIMIT $4
) AS sample ON TRUE
ORDER BY bucket.fact_category ASC, bucket.classification ASC, sample.stable_fact_key ASC
`

// changedSinceDeltaOffsetQuery applies zero-based sample offset pagination ($5)
// inside the lateral sample probe while keeping exact per-bucket key counts.
const changedSinceDeltaOffsetQuery = changedSinceClassificationCTEs + `
, buckets AS (
    SELECT fact_category, classification, COUNT(*) AS key_count
    FROM classified
    GROUP BY fact_category, classification
)
SELECT bucket.fact_category, bucket.classification, bucket.key_count,
       sample.stable_fact_key, sample.fact_kind
FROM buckets AS bucket
LEFT JOIN LATERAL (
    SELECT candidate.stable_fact_key, candidate.fact_kind
    FROM classified AS candidate
    WHERE candidate.fact_category = bucket.fact_category
      AND candidate.classification = bucket.classification
    ORDER BY candidate.stable_fact_key ASC
    LIMIT $4 OFFSET $5
) AS sample ON TRUE
ORDER BY bucket.fact_category ASC, bucket.classification ASC, sample.stable_fact_key ASC
`

// changedSinceDeltaRelativePathKindsSQL mirrors facts.deltaUnionFileKinds'
// relative_path kinds so the delta-active SQL overlay drops base file-scoped
// facts under delta touched/deleted paths identically to facts.OverlayDeltaBase.
const changedSinceDeltaRelativePathKindsSQL = `'file', 'fileFact', 'content_entity', 'content_entityFact', 'parsed_file_data', 'parsed_file_dataFact', ` +
	`'observability.source_instance', 'observability.declared_folder', 'observability.declared_dashboard', ` +
	`'observability.declared_datasource', 'observability.declared_alert_rule', 'observability.declared_scrape_config', ` +
	`'observability.declared_metric_rule', 'observability.declared_metric_route', 'observability.declared_log_route', ` +
	`'observability.declared_trace_route', 'observability.applied_resource', 'observability.applied_sync_state', ` +
	`'observability.coverage_warning'`

// changedSinceDeltaActiveClassificationCTEs overlays a delta active generation
// ($3) over its resolved, non-pruned base full generation ($4) excluding base
// rows overridden/tombstoned by stable_fact_key in $3 or attributed to delta
// touched/deleted paths ($5), then diffs against prior full generation ($2).
const changedSinceDeltaActiveClassificationCTEs = `
WITH prior_keys AS (
    SELECT CASE WHEN fact_kind = 'file' THEN 'files' WHEN fact_kind = 'content_entity' THEN 'content_entities' ELSE 'facts' END AS fact_category,
           stable_fact_key, MIN(fact_kind) AS fact_kind, COUNT(*) AS row_count,
           MIN(sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8'))) AS single_payload_hash
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $2 AND is_tombstone = FALSE AND ` + changedSinceExcludeReducerDerivedKinds + `
    GROUP BY fact_category, stable_fact_key
),
delta_stable_keys AS MATERIALIZED (
    SELECT DISTINCT stable_fact_key
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $3 AND stable_fact_key <> '' AND ` + changedSinceExcludeReducerDerivedKinds + `
),
current_effective_live_rows AS (
    SELECT CASE WHEN fact_kind = 'file' THEN 'files' WHEN fact_kind = 'content_entity' THEN 'content_entities' ELSE 'facts' END AS fact_category,
           stable_fact_key, fact_kind,
           sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8')) AS payload_hash
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $3 AND is_tombstone = FALSE AND ` + changedSinceExcludeReducerDerivedKinds + `
    UNION ALL
    SELECT CASE WHEN fact.fact_kind = 'file' THEN 'files' WHEN fact.fact_kind = 'content_entity' THEN 'content_entities' ELSE 'facts' END AS fact_category,
           fact.stable_fact_key, fact.fact_kind,
           sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8')) AS payload_hash
    FROM fact_records AS fact
    WHERE fact.scope_id = $1 AND fact.generation_id = $4 AND fact.is_tombstone = FALSE AND ` + changedSinceExcludeReducerDerivedKinds + `
      AND NOT EXISTS (SELECT 1 FROM delta_stable_keys AS dk WHERE dk.stable_fact_key = fact.stable_fact_key)
      AND NOT (cardinality($5::text[]) > 0 AND (
          (fact.fact_kind IN (` + changedSinceDeltaRelativePathKindsSQL + `)
           AND ` + deltaNormalizedPathPrefixSQL + `fact.payload->>'relative_path'` + deltaNormalizedPathSuffixSQL + ` = ANY($5::text[]))
          OR (fact.fact_kind IN ('content', 'contentFact')
              AND ` + deltaNormalizedPathPrefixSQL + `fact.payload->>'content_path'` + deltaNormalizedPathSuffixSQL + ` = ANY($5::text[]))
      ))
),
current_active_keys AS (
    SELECT fact_category, stable_fact_key, MIN(fact_kind) AS fact_kind, COUNT(*) AS row_count,
           MIN(payload_hash) AS single_payload_hash
    FROM current_effective_live_rows
    GROUP BY fact_category, stable_fact_key
),
current_tombstones AS (
    SELECT CASE WHEN fact_kind = 'file' THEN 'files' WHEN fact_kind = 'content_entity' THEN 'content_entities' ELSE 'facts' END AS fact_category,
           stable_fact_key, MIN(fact_kind) AS fact_kind
    FROM fact_records
    WHERE scope_id = $1 AND generation_id IN ($3, $4) AND is_tombstone = TRUE AND ` + changedSinceExcludeReducerDerivedKinds + `
    GROUP BY fact_category, stable_fact_key
),
initial_classified AS MATERIALIZED (
    SELECT COALESCE(prior.fact_category, current.fact_category) AS fact_category,
           COALESCE(prior.stable_fact_key, current.stable_fact_key) AS stable_fact_key,
           COALESCE(current.fact_kind, tombstone.fact_kind, prior.fact_kind) AS fact_kind,
           CASE
               WHEN prior.stable_fact_key IS NULL THEN 'added'
               WHEN current.stable_fact_key IS NULL AND tombstone.stable_fact_key IS NOT NULL THEN 'retired'
               WHEN current.stable_fact_key IS NULL THEN 'superseded'
               WHEN prior.row_count IS DISTINCT FROM current.row_count THEN 'updated'
               WHEN prior.single_payload_hash IS DISTINCT FROM current.single_payload_hash THEN 'updated'
               WHEN prior.row_count > 1 THEN 'needs_multiset'
               ELSE 'unchanged'
           END AS classification
    FROM prior_keys AS prior
    FULL OUTER JOIN current_active_keys AS current
        ON current.fact_category = prior.fact_category AND current.stable_fact_key = prior.stable_fact_key
    LEFT JOIN current_tombstones AS tombstone
        ON tombstone.fact_category = COALESCE(prior.fact_category, current.fact_category)
       AND tombstone.stable_fact_key = COALESCE(prior.stable_fact_key, current.stable_fact_key)
),
suspect_keys AS MATERIALIZED (
    SELECT fact_category, stable_fact_key FROM initial_classified WHERE classification = 'needs_multiset'
),
prior_duplicate_hashes AS (
    SELECT suspect.fact_category, fact.stable_fact_key,
           ARRAY_AGG(sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8'))
                     ORDER BY sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8'))) AS payload_hashes
    FROM fact_records AS fact
    JOIN suspect_keys AS suspect
        ON suspect.stable_fact_key = fact.stable_fact_key
       AND suspect.fact_category = CASE WHEN fact.fact_kind = 'file' THEN 'files' WHEN fact.fact_kind = 'content_entity' THEN 'content_entities' ELSE 'facts' END
    WHERE fact.scope_id = $1 AND fact.generation_id = $2 AND fact.is_tombstone = FALSE AND ` + changedSinceExcludeReducerDerivedKinds + `
    GROUP BY suspect.fact_category, fact.stable_fact_key
),
current_duplicate_hashes AS (
    SELECT cur.fact_category, cur.stable_fact_key, ARRAY_AGG(cur.payload_hash ORDER BY cur.payload_hash) AS payload_hashes
    FROM current_effective_live_rows AS cur
    JOIN suspect_keys AS suspect ON suspect.fact_category = cur.fact_category AND suspect.stable_fact_key = cur.stable_fact_key
    GROUP BY cur.fact_category, cur.stable_fact_key
),
classified AS (
    SELECT fact_category, stable_fact_key, fact_kind, classification FROM initial_classified WHERE classification <> 'needs_multiset'
    UNION ALL
    SELECT suspect.fact_category, suspect.stable_fact_key, suspect.fact_kind,
           CASE WHEN prior_hashes.payload_hashes IS NULL OR current_hashes.payload_hashes IS NULL
                  OR prior_hashes.payload_hashes IS DISTINCT FROM current_hashes.payload_hashes
                THEN 'updated' ELSE 'unchanged' END AS classification
    FROM initial_classified AS suspect
    LEFT JOIN prior_duplicate_hashes AS prior_hashes
        ON prior_hashes.fact_category = suspect.fact_category AND prior_hashes.stable_fact_key = suspect.stable_fact_key
    LEFT JOIN current_duplicate_hashes AS current_hashes
        ON current_hashes.fact_category = suspect.fact_category AND current_hashes.stable_fact_key = suspect.stable_fact_key
    WHERE suspect.classification = 'needs_multiset'
)`

// changedSinceDeltaActiveQuery diffs prior full generation ($2) against a
// delta-active current generation ($3) overlaid on its base full ($4) with
// touched/deleted paths ($5) and sample fetch limit ($6).
const changedSinceDeltaActiveQuery = changedSinceDeltaActiveClassificationCTEs + `
, buckets AS (SELECT fact_category, classification, COUNT(*) AS key_count FROM classified GROUP BY fact_category, classification)
SELECT bucket.fact_category, bucket.classification, bucket.key_count, sample.stable_fact_key, sample.fact_kind
FROM buckets AS bucket
LEFT JOIN LATERAL (
    SELECT candidate.stable_fact_key, candidate.fact_kind FROM classified AS candidate
    WHERE candidate.fact_category = bucket.fact_category AND candidate.classification = bucket.classification
    ORDER BY candidate.stable_fact_key ASC LIMIT $6
) AS sample ON TRUE
ORDER BY bucket.fact_category ASC, bucket.classification ASC, sample.stable_fact_key ASC
`

// changedSinceDeltaActiveOffsetQuery applies sample offset ($7) to
// changedSinceDeltaActiveQuery while preserving exact per-bucket key counts.
const changedSinceDeltaActiveOffsetQuery = changedSinceDeltaActiveClassificationCTEs + `
, buckets AS (SELECT fact_category, classification, COUNT(*) AS key_count FROM classified GROUP BY fact_category, classification)
SELECT bucket.fact_category, bucket.classification, bucket.key_count, sample.stable_fact_key, sample.fact_kind
FROM buckets AS bucket
LEFT JOIN LATERAL (
    SELECT candidate.stable_fact_key, candidate.fact_kind FROM classified AS candidate
    WHERE candidate.fact_category = bucket.fact_category AND candidate.classification = bucket.classification
    ORDER BY candidate.stable_fact_key ASC LIMIT $6 OFFSET $7
) AS sample ON TRUE
ORDER BY bucket.fact_category ASC, bucket.classification ASC, sample.stable_fact_key ASC
`

// changedSinceDeltaChainActiveClassificationCTEs folds a multi-link incremental
// delta chain [F, D1, ..., Dk] ($3 genIDs, $4 ords, $5 touchedOrds,
// $6 touchedPaths) and diffs the effective active state against prior full
// generation ($2). Any live row in link j is suppressed if a strictly later
// link m > j overrides/tombstones its stable_fact_key or touches/deletes its
// normalized file path.
const changedSinceDeltaChainActiveClassificationCTEs = `
WITH prior_keys AS (
    SELECT CASE WHEN fact_kind = 'file' THEN 'files' WHEN fact_kind = 'content_entity' THEN 'content_entities' ELSE 'facts' END AS fact_category,
           stable_fact_key, MIN(fact_kind) AS fact_kind, COUNT(*) AS row_count,
           MIN(sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8'))) AS single_payload_hash
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $2 AND is_tombstone = FALSE AND ` + changedSinceExcludeReducerDerivedKinds + `
    GROUP BY fact_category, stable_fact_key
),
chain_links AS (
    SELECT gen_id, ord
    FROM unnest($3::text[], $4::int[]) AS link(gen_id, ord)
),
chain_touched AS (
    SELECT ord, path
    FROM unnest($5::int[], $6::text[]) AS t(ord, path)
),
chain_stable_keys AS MATERIALIZED (
    SELECT DISTINCT link.ord, fact.stable_fact_key
    FROM chain_links AS link
    JOIN fact_records AS fact
      ON fact.scope_id = $1
     AND fact.generation_id = link.gen_id
    WHERE link.ord > 0
      AND fact.stable_fact_key <> ''
      AND ` + changedSinceExcludeReducerDerivedKinds + `
),
current_effective_live_rows AS (
    SELECT CASE WHEN fact.fact_kind = 'file' THEN 'files' WHEN fact.fact_kind = 'content_entity' THEN 'content_entities' ELSE 'facts' END AS fact_category,
           fact.stable_fact_key, fact.fact_kind,
           sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8')) AS payload_hash
    FROM chain_links AS link
    JOIN fact_records AS fact
      ON fact.scope_id = $1
     AND fact.generation_id = link.gen_id
    WHERE fact.is_tombstone = FALSE
      AND ` + changedSinceExcludeReducerDerivedKinds + `
      AND NOT EXISTS (
          SELECT 1
          FROM chain_stable_keys AS dk
          WHERE dk.ord > link.ord
            AND dk.stable_fact_key = fact.stable_fact_key
      )
      AND NOT EXISTS (
          SELECT 1
          FROM chain_touched AS ct
          WHERE ct.ord > link.ord
            AND (
                (fact.fact_kind IN (` + changedSinceDeltaRelativePathKindsSQL + `)
                 AND ` + deltaNormalizedPathPrefixSQL + `fact.payload->>'relative_path'` + deltaNormalizedPathSuffixSQL + ` = ct.path)
                OR (fact.fact_kind IN ('content', 'contentFact')
                    AND ` + deltaNormalizedPathPrefixSQL + `fact.payload->>'content_path'` + deltaNormalizedPathSuffixSQL + ` = ct.path)
            )
      )
),
current_active_keys AS (
    SELECT fact_category, stable_fact_key, MIN(fact_kind) AS fact_kind, COUNT(*) AS row_count,
           MIN(payload_hash) AS single_payload_hash
    FROM current_effective_live_rows
    GROUP BY fact_category, stable_fact_key
),
current_tombstones AS (
    SELECT CASE WHEN fact_kind = 'file' THEN 'files' WHEN fact_kind = 'content_entity' THEN 'content_entities' ELSE 'facts' END AS fact_category,
           stable_fact_key, MIN(fact_kind) AS fact_kind
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = ANY($3::text[]) AND is_tombstone = TRUE AND ` + changedSinceExcludeReducerDerivedKinds + `
    GROUP BY fact_category, stable_fact_key
),
initial_classified AS MATERIALIZED (
    SELECT COALESCE(prior.fact_category, current.fact_category) AS fact_category,
           COALESCE(prior.stable_fact_key, current.stable_fact_key) AS stable_fact_key,
           COALESCE(current.fact_kind, tombstone.fact_kind, prior.fact_kind) AS fact_kind,
           CASE
               WHEN prior.stable_fact_key IS NULL THEN 'added'
               WHEN current.stable_fact_key IS NULL AND tombstone.stable_fact_key IS NOT NULL THEN 'retired'
               WHEN current.stable_fact_key IS NULL THEN 'superseded'
               WHEN prior.row_count IS DISTINCT FROM current.row_count THEN 'updated'
               WHEN prior.single_payload_hash IS DISTINCT FROM current.single_payload_hash THEN 'updated'
               WHEN prior.row_count > 1 THEN 'needs_multiset'
               ELSE 'unchanged'
           END AS classification
    FROM prior_keys AS prior
    FULL OUTER JOIN current_active_keys AS current
        ON current.fact_category = prior.fact_category AND current.stable_fact_key = prior.stable_fact_key
    LEFT JOIN current_tombstones AS tombstone
        ON tombstone.fact_category = COALESCE(prior.fact_category, current.fact_category)
       AND tombstone.stable_fact_key = COALESCE(prior.stable_fact_key, current.stable_fact_key)
),
suspect_keys AS MATERIALIZED (
    SELECT fact_category, stable_fact_key FROM initial_classified WHERE classification = 'needs_multiset'
),
prior_duplicate_hashes AS (
    SELECT suspect.fact_category, fact.stable_fact_key,
           ARRAY_AGG(sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8'))
                     ORDER BY sha256(convert_to((` + changedSincePayloadDigestInput + `)::text, 'UTF8'))) AS payload_hashes
    FROM fact_records AS fact
    JOIN suspect_keys AS suspect
        ON suspect.stable_fact_key = fact.stable_fact_key
       AND suspect.fact_category = CASE WHEN fact.fact_kind = 'file' THEN 'files' WHEN fact.fact_kind = 'content_entity' THEN 'content_entities' ELSE 'facts' END
    WHERE fact.scope_id = $1 AND fact.generation_id = $2 AND fact.is_tombstone = FALSE AND ` + changedSinceExcludeReducerDerivedKinds + `
    GROUP BY suspect.fact_category, fact.stable_fact_key
),
current_duplicate_hashes AS (
    SELECT cur.fact_category, cur.stable_fact_key, ARRAY_AGG(cur.payload_hash ORDER BY cur.payload_hash) AS payload_hashes
    FROM current_effective_live_rows AS cur
    JOIN suspect_keys AS suspect ON suspect.fact_category = cur.fact_category AND suspect.stable_fact_key = cur.stable_fact_key
    GROUP BY cur.fact_category, cur.stable_fact_key
),
classified AS (
    SELECT fact_category, stable_fact_key, fact_kind, classification FROM initial_classified WHERE classification <> 'needs_multiset'
    UNION ALL
    SELECT suspect.fact_category, suspect.stable_fact_key, suspect.fact_kind,
           CASE WHEN prior_hashes.payload_hashes IS NULL OR current_hashes.payload_hashes IS NULL
                  OR prior_hashes.payload_hashes IS DISTINCT FROM current_hashes.payload_hashes
                THEN 'updated' ELSE 'unchanged' END AS classification
    FROM initial_classified AS suspect
    LEFT JOIN prior_duplicate_hashes AS prior_hashes
        ON prior_hashes.fact_category = suspect.fact_category AND prior_hashes.stable_fact_key = suspect.stable_fact_key
    LEFT JOIN current_duplicate_hashes AS current_hashes
        ON current_hashes.fact_category = suspect.fact_category AND current_hashes.stable_fact_key = suspect.stable_fact_key
    WHERE suspect.classification = 'needs_multiset'
)`

// changedSinceDeltaChainActiveQuery diffs prior full generation ($2) against a
// multi-link incremental delta chain ($3..$6) with sample fetch limit ($7).
const changedSinceDeltaChainActiveQuery = changedSinceDeltaChainActiveClassificationCTEs + `
, buckets AS (SELECT fact_category, classification, COUNT(*) AS key_count FROM classified GROUP BY fact_category, classification)
SELECT bucket.fact_category, bucket.classification, bucket.key_count, sample.stable_fact_key, sample.fact_kind
FROM buckets AS bucket
LEFT JOIN LATERAL (
    SELECT candidate.stable_fact_key, candidate.fact_kind FROM classified AS candidate
    WHERE candidate.fact_category = bucket.fact_category AND candidate.classification = bucket.classification
    ORDER BY candidate.stable_fact_key ASC LIMIT $7
) AS sample ON TRUE
ORDER BY bucket.fact_category ASC, bucket.classification ASC, sample.stable_fact_key ASC
`

// changedSinceDeltaChainActiveOffsetQuery applies sample offset ($8) to
// changedSinceDeltaChainActiveQuery while preserving exact per-bucket counts.
const changedSinceDeltaChainActiveOffsetQuery = changedSinceDeltaChainActiveClassificationCTEs + `
, buckets AS (SELECT fact_category, classification, COUNT(*) AS key_count FROM classified GROUP BY fact_category, classification)
SELECT bucket.fact_category, bucket.classification, bucket.key_count, sample.stable_fact_key, sample.fact_kind
FROM buckets AS bucket
LEFT JOIN LATERAL (
    SELECT candidate.stable_fact_key, candidate.fact_kind FROM classified AS candidate
    WHERE candidate.fact_category = bucket.fact_category AND candidate.classification = bucket.classification
    ORDER BY candidate.stable_fact_key ASC LIMIT $7 OFFSET $8
) AS sample ON TRUE
ORDER BY bucket.fact_category ASC, bucket.classification ASC, sample.stable_fact_key ASC
`
