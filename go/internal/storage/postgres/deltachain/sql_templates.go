// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltachain

import (
	"fmt"
	"strings"

	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
)

// ChangedSinceRelativePathKindsSQL mirrors facts.deltaUnionFileKinds'
// relative_path kinds so SQL overlays drop prior file-scoped facts under
// touched/deleted paths identically to facts.OverlayDeltaBase.
const ChangedSinceRelativePathKindsSQL = `'file', 'fileFact', 'content_entity', 'content_entityFact', 'parsed_file_data', 'parsed_file_dataFact', ` +
	`'observability.source_instance', 'observability.declared_folder', 'observability.declared_dashboard', ` +
	`'observability.declared_datasource', 'observability.declared_alert_rule', 'observability.declared_scrape_config', ` +
	`'observability.declared_metric_rule', 'observability.declared_metric_route', 'observability.declared_log_route', ` +
	`'observability.declared_trace_route', 'observability.applied_resource', 'observability.applied_sync_state', ` +
	`'observability.coverage_warning'`

// changedSinceChainActiveClassificationCTEs folds a multi-link incremental
// delta chain [F, D1, ..., Dk] ($3 genIDs, $4 ords, $5 touchedOrds,
// $6 touchedPaths) and diffs the effective active state against prior full
// generation ($2).
const changedSinceChainActiveClassificationCTEs = `
WITH prior_keys AS (
    SELECT CASE WHEN fact_kind = 'file' THEN 'files' WHEN fact_kind = 'content_entity' THEN 'content_entities' ELSE 'facts' END AS fact_category,
           stable_fact_key, MIN(fact_kind) AS fact_kind, COUNT(*) AS row_count,
           MIN(sha256(convert_to((` + linksfreshnessstore.PayloadDigestInput + `)::text, 'UTF8'))) AS single_payload_hash
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $2 AND is_tombstone = FALSE AND ` + linksfreshnessstore.ExcludeReducerDerivedKinds + `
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
      AND ` + linksfreshnessstore.ExcludeReducerDerivedKinds + `
),
current_effective_live_rows AS (
    SELECT CASE WHEN fact.fact_kind = 'file' THEN 'files' WHEN fact.fact_kind = 'content_entity' THEN 'content_entities' ELSE 'facts' END AS fact_category,
           fact.stable_fact_key, fact.fact_kind,
           sha256(convert_to((` + linksfreshnessstore.PayloadDigestInput + `)::text, 'UTF8')) AS payload_hash
    FROM chain_links AS link
    JOIN fact_records AS fact
      ON fact.scope_id = $1
     AND fact.generation_id = link.gen_id
    WHERE fact.is_tombstone = FALSE
      AND ` + linksfreshnessstore.ExcludeReducerDerivedKinds + `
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
                (fact.fact_kind IN (` + ChangedSinceRelativePathKindsSQL + `)
                 AND ` + NormalizedPathPrefixSQL + `fact.payload->>'relative_path'` + NormalizedPathSuffixSQL + ` = ct.path)
                OR (fact.fact_kind IN ('content', 'contentFact')
                    AND ` + NormalizedPathPrefixSQL + `fact.payload->>'content_path'` + NormalizedPathSuffixSQL + ` = ct.path)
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
    WHERE scope_id = $1 AND generation_id = ANY($3::text[]) AND is_tombstone = TRUE AND ` + linksfreshnessstore.ExcludeReducerDerivedKinds + `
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
           ARRAY_AGG(sha256(convert_to((` + linksfreshnessstore.PayloadDigestInput + `)::text, 'UTF8'))
                     ORDER BY sha256(convert_to((` + linksfreshnessstore.PayloadDigestInput + `)::text, 'UTF8'))) AS payload_hashes
    FROM fact_records AS fact
    JOIN suspect_keys AS suspect
        ON suspect.stable_fact_key = fact.stable_fact_key
       AND suspect.fact_category = CASE WHEN fact.fact_kind = 'file' THEN 'files' WHEN fact.fact_kind = 'content_entity' THEN 'content_entities' ELSE 'facts' END
    WHERE fact.scope_id = $1 AND fact.generation_id = $2 AND fact.is_tombstone = FALSE AND ` + linksfreshnessstore.ExcludeReducerDerivedKinds + `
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

// ChangedSinceChainActiveQuery diffs prior full generation ($2) against a
// multi-link incremental delta chain ($3..$6) with sample fetch limit ($7).
const ChangedSinceChainActiveQuery = changedSinceChainActiveClassificationCTEs + `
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

// ChangedSinceChainActiveOffsetQuery applies sample offset ($8) to
// ChangedSinceChainActiveQuery while preserving exact per-bucket counts.
const ChangedSinceChainActiveOffsetQuery = changedSinceChainActiveClassificationCTEs + `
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

// ChangedSinceChainQueryAndArgs selects the chain-aware changed-since query
// and argument slice for the given pagination parameters.
func ChangedSinceChainQueryAndArgs(
	scopeID, priorGenerationID string,
	chainGenIDs []string,
	chainOrds []int32,
	touchedOrds []int32,
	touchedPaths []string,
	sampleLimit, sampleOffset int,
) (string, []any) {
	if touchedOrds == nil {
		touchedOrds = []int32{}
	}
	if touchedPaths == nil {
		touchedPaths = []string{}
	}
	query := ChangedSinceChainActiveQuery
	args := []any{scopeID, priorGenerationID, chainGenIDs, chainOrds, touchedOrds, touchedPaths, sampleLimit + 1}
	if sampleOffset > 0 {
		query = ChangedSinceChainActiveOffsetQuery
		args = append(args, sampleOffset)
	}
	return query, args
}

// BuildSearchDocumentChainOverlayQuery folds a multi-link incremental delta
// chain [F, D1, ..., Dk] in SQL for curated search documents, suppressing any
// row from link j whose stable_fact_key, document_id, or normalized document
// path is overridden, tombstoned, or touched by a strictly later link m > j.
func BuildSearchDocumentChainOverlayQuery(
	factKind, scopeID, targetGenerationID string,
	chainGenIDs []string,
	chainOrds, touchedOrds []int32,
	touchedPaths []string,
	limit, offset int,
	appendSharedPredicates func(addArg func(any) string) []string,
) (string, []any) {
	args := []any{factKind, scopeID, targetGenerationID, chainGenIDs, chainOrds, touchedOrds, touchedPaths}
	addArg := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	var shared []string
	if appendSharedPredicates != nil {
		shared = appendSharedPredicates(addArg)
	}
	limitArg := addArg(limit)
	offsetArg := addArg(offset)

	sharedClause := ""
	if len(shared) > 0 {
		sharedClause = "\n      AND " + strings.Join(shared, "\n      AND ")
	}
	return fmt.Sprintf(`WITH chain_links AS (
    SELECT gen_id, ord
    FROM unnest($4::text[], $5::int[]) AS link(gen_id, ord)
),
chain_touched AS (
    SELECT ord, path
    FROM unnest($6::int[], $7::text[]) AS t(ord, path)
),
chain_overrides AS MATERIALIZED (
    SELECT
        link.ord,
        fact.stable_fact_key,
        COALESCE(NULLIF(fact.payload->'document'->>'ID', ''), NULLIF(fact.payload->>'document_id', '')) AS document_id
    FROM chain_links AS link
    JOIN fact_records AS fact
      ON fact.scope_id = $2
     AND fact.generation_id = link.gen_id
     AND fact.fact_kind = $1
    WHERE link.ord > 0
),
effective_docs AS (
    SELECT fact.fact_id, fact.scope_id, fact.source_system, fact.observed_at, fact.payload
    FROM chain_links AS link
    JOIN fact_records AS fact
      ON fact.scope_id = $2
     AND fact.generation_id = link.gen_id
     AND fact.fact_kind = $1
    WHERE fact.is_tombstone = false%s
      AND NOT EXISTS (
          SELECT 1
          FROM chain_overrides AS ov
          WHERE ov.ord > link.ord
            AND ov.stable_fact_key <> ''
            AND ov.stable_fact_key = fact.stable_fact_key
      )
      AND NOT EXISTS (
          SELECT 1
          FROM chain_overrides AS ov
          WHERE ov.ord > link.ord
            AND ov.document_id IS NOT NULL
            AND ov.document_id = COALESCE(NULLIF(fact.payload->'document'->>'ID', ''), NULLIF(fact.payload->>'document_id', ''))
      )
      AND NOT EXISTS (
          SELECT 1
          FROM chain_touched AS ct
          WHERE ct.ord > link.ord
            AND %s = ct.path
      )
)
SELECT fact_id, scope_id, $3::text AS generation_id, source_system, observed_at, payload
FROM effective_docs
ORDER BY observed_at DESC, fact_id ASC
LIMIT %s OFFSET %s
`, sharedClause, NormalizedPathSQL("fact.payload->'document'->>'Path'"), limitArg, offsetArg), args
}
