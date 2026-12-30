// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"

// ChangedSincePayloadDigestInput is the value every changed-since payload digest
// hashes: the fact payload, with indexed_at dropped from content_entity object
// payloads. linksfreshnessstore.PayloadDigestInput documents why and holds the
// bytes, so the read statement and the link writer (#7127 PR-3a) cannot drift.
//
// scripts/lib/golden-corpus-changed-since-sql-fragments.sh is generated from
// this constant and ChangedSinceExcludeReducerDerivedKinds so the golden-corpus
// changed-since oracle cannot drift from the API statement (see
// changed_since_oracle_fragments_test.go).
const ChangedSincePayloadDigestInput = linksfreshnessstore.PayloadDigestInput

// ChangedSinceExcludeReducerDerivedKinds keeps reducer-derived rows out of a
// changed-since scan. linksfreshnessstore.ExcludeReducerDerivedKinds documents
// it and holds the bytes, which the link writer shares.
const ChangedSinceExcludeReducerDerivedKinds = linksfreshnessstore.ExcludeReducerDerivedKinds

// ChangedSinceClassificationCTEs classifies one scope across two generations.
// A single payload per key uses one SHA-256 digest. Equal minimum digests from
// duplicate-key groups need a sorted multiset comparison: a changed non-minimum
// payload or duplicate multiplicity must not disappear into "unchanged".
// Only those ambiguous keys pay for the second scan and sorted digest arrays.
// Category and tombstone precedence match the original changed-since contract.
// Digests hash ChangedSincePayloadDigestInput and every scan excludes
// reducer-derived kinds (#7127).
//
// Parameter order: $1 scope_id, $2 prior generation, $3 current generation.
const ChangedSinceClassificationCTEs = `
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
        MIN(sha256(convert_to((` + ChangedSincePayloadDigestInput + `)::text, 'UTF8'))) AS single_payload_hash
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $2 AND is_tombstone = FALSE
      AND ` + ChangedSinceExcludeReducerDerivedKinds + `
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
        MIN(sha256(convert_to((` + ChangedSincePayloadDigestInput + `)::text, 'UTF8'))) AS single_payload_hash
    FROM fact_records
    WHERE scope_id = $1 AND generation_id = $3 AND is_tombstone = FALSE
      AND ` + ChangedSinceExcludeReducerDerivedKinds + `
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
      AND ` + ChangedSinceExcludeReducerDerivedKinds + `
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
        sha256(convert_to((` + ChangedSincePayloadDigestInput + `)::text, 'UTF8')) AS payload_hash
    FROM fact_records AS fact
    JOIN suspect_keys AS suspect
        ON suspect.stable_fact_key = fact.stable_fact_key
       AND suspect.fact_category = CASE
           WHEN fact.fact_kind = 'file' THEN 'files'
           WHEN fact.fact_kind = 'content_entity' THEN 'content_entities'
           ELSE 'facts'
       END
    WHERE fact.scope_id = $1 AND fact.generation_id = $2 AND fact.is_tombstone = FALSE
      AND ` + ChangedSinceExcludeReducerDerivedKinds + `
),
current_duplicate_rows AS MATERIALIZED (
    SELECT suspect.fact_category, fact.stable_fact_key,
        sha256(convert_to((` + ChangedSincePayloadDigestInput + `)::text, 'UTF8')) AS payload_hash
    FROM fact_records AS fact
    JOIN suspect_keys AS suspect
        ON suspect.stable_fact_key = fact.stable_fact_key
       AND suspect.fact_category = CASE
           WHEN fact.fact_kind = 'file' THEN 'files'
           WHEN fact.fact_kind = 'content_entity' THEN 'content_entities'
           ELSE 'facts'
       END
    WHERE fact.scope_id = $1 AND fact.generation_id = $3 AND fact.is_tombstone = FALSE
      AND ` + ChangedSinceExcludeReducerDerivedKinds + `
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
