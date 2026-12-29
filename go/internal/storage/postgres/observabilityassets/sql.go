// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassets

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

// lockScopeSQL serializes writers for one scope_id using FIPS-safe 64-bit
// hashtextextended (never md5).
const lockScopeSQL = `SELECT pg_advisory_xact_lock(hashtextextended('observability_assets_current|' || $1, 0))`

// scopeProbeSQL is the #12436 zero-refresh probe. Column one answers
// whether the scope owns any observability_assets_current row: the scope_id
// index prefix makes it one bounded probe that stops at the first row.
// Column two reads the scope's active generation from the ingestion_scopes
// primary key so the reducer can refuse a superseded generation before it
// touches the graph.
const scopeProbeSQL = `SELECT EXISTS (SELECT 1 FROM observability_assets_current WHERE scope_id = $1),
    (SELECT active_generation_id FROM ingestion_scopes WHERE scope_id = $1)`

// activeGenerationSQL reads the scope's recorded active generation inside the
// scope lock so a superseded generation skips cleanly.
const activeGenerationSQL = `
SELECT active_generation_id
FROM ingestion_scopes
WHERE scope_id = $1`

// generationWatermarkSQL reads the generation's observed_at for empty complete
// generations that loaded no facts.
const generationWatermarkSQL = `
SELECT observed_at
FROM scope_generations
WHERE scope_id = $1
  AND generation_id = $2`

// generationCommitFenceSQL reads the generation's highest commit fence token.
const generationCommitFenceSQL = `
SELECT MAX(fencing_token)
FROM generation_commit_fences
WHERE generation_id = $1
  AND scope_id = $2`

// upsertAssetsSQL performs one batched UNNEST upsert guarded by the
// generation-aware fence (fenced.WinsSQL): within one generation the
// higher fencing_token wins, then observed_at; across generations the
// later observed_at wins, then token, then generation_id.
var upsertAssetsSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST(
        $1::text[], $2::text[], $3::text[], $4::text[], $5::text[],
        $6::text[], $7::text[], $8::text[], $9::text[], $10::text[],
        $11::text[], $12::text[], $13::text[], $14::text[], $15::text[],
        $16::text[], $17::text[], $18::text[], $19::text[], $20::text[],
        $21::text[], $22::text[], $23::text[], $24::text[], $25::text[]
    ) AS u(
        scope_id, asset_id, generation_id, fencing_token_raw, asset_kind,
        provider, source_class, source_instance_id, provider_object_uid, title,
        name, folder_title, service_name, namespace, environment,
        cluster_name, state, severity, sanitized_url, tags_json,
        datasource_uids_json, referenced_metrics_json, labels_json, metadata_summary_json, observed_at_raw
    )
)
INSERT INTO observability_assets_current (
    scope_id, asset_id, generation_id, fencing_token, asset_kind,
    provider, source_class, source_instance_id, provider_object_uid, title,
    name, folder_title, service_name, namespace, environment,
    cluster_name, state, severity, sanitized_url, tags,
    datasource_uids, referenced_metrics, labels, metadata_summary, observed_at, updated_at
)
SELECT
    i.scope_id, i.asset_id, i.generation_id, i.fencing_token_raw::bigint, i.asset_kind,
    i.provider, i.source_class, i.source_instance_id, i.provider_object_uid, i.title,
    i.name, i.folder_title, i.service_name, i.namespace, i.environment,
    i.cluster_name, i.state, i.severity, i.sanitized_url,
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.tags_json::jsonb)), '{}'::text[]),
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.datasource_uids_json::jsonb)), '{}'::text[]),
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.referenced_metrics_json::jsonb)), '{}'::text[]),
    i.labels_json::jsonb, i.metadata_summary_json::jsonb, i.observed_at_raw::timestamptz, NOW()
FROM input AS i
ON CONFLICT (scope_id, asset_id) DO UPDATE SET
    generation_id = EXCLUDED.generation_id,
    fencing_token = EXCLUDED.fencing_token,
    asset_kind = EXCLUDED.asset_kind,
    provider = EXCLUDED.provider,
    source_class = EXCLUDED.source_class,
    source_instance_id = EXCLUDED.source_instance_id,
    provider_object_uid = EXCLUDED.provider_object_uid,
    title = EXCLUDED.title,
    name = EXCLUDED.name,
    folder_title = EXCLUDED.folder_title,
    service_name = EXCLUDED.service_name,
    namespace = EXCLUDED.namespace,
    environment = EXCLUDED.environment,
    cluster_name = EXCLUDED.cluster_name,
    state = EXCLUDED.state,
    severity = EXCLUDED.severity,
    sanitized_url = EXCLUDED.sanitized_url,
    tags = EXCLUDED.tags,
    datasource_uids = EXCLUDED.datasource_uids,
    referenced_metrics = EXCLUDED.referenced_metrics,
    labels = EXCLUDED.labels,
    metadata_summary = EXCLUDED.metadata_summary,
    observed_at = EXCLUDED.observed_at,
    updated_at = EXCLUDED.updated_at
WHERE ` + fenced.WinsSQL("observability_assets_current.generation_id", "observability_assets_current.fencing_token", "observability_assets_current.observed_at",
	"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)

// deleteTombstonesSQL removes tombstoned rows under the same
// generation-aware fence, so a deletion never removes a newer recreation.
var deleteTombstonesSQL = `
DELETE FROM observability_assets_current AS t
USING UNNEST($2::text[], $3::text[], $4::text[], $5::text[]) AS d(asset_id, generation_id, fencing_token_raw, observed_at_raw)
WHERE t.scope_id = $1
  AND t.asset_id = d.asset_id
  AND ` + fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
	"d.generation_id", "d.fencing_token_raw::bigint", "d.observed_at_raw::timestamptz", true)

// pruneAbsentAssetsSQL removes rows for scope_id absent from a complete
// generation when the prune fence ($3 generation_id, $4 fencing_token,
// $5 watermark) strictly outranks them under the generation-aware rule.
var pruneAbsentAssetsSQL = `
DELETE FROM observability_assets_current
WHERE scope_id = $1
  AND NOT (asset_id = ANY($2::text[]))
  AND ` + fenced.WinsSQL("generation_id", "fencing_token", "observed_at",
	"$3", "$4", "$5", false)

// pruneAbsentAssetsByWatermarkSQL handles an empty complete generation without
// any fencing token when it is the scope's recorded active generation.
const pruneAbsentAssetsByWatermarkSQL = `
DELETE FROM observability_assets_current
WHERE scope_id = $1
  AND NOT (asset_id = ANY($2::text[]))
  AND observed_at < $3`
