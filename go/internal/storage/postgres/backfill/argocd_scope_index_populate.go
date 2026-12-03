// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// DefaultArgoCDScopeIndexBackfillBatchLimit bounds each resumable backfill
// batch when a caller passes batchLimit <= 0.
const DefaultArgoCDScopeIndexBackfillBatchLimit = 250

// BackfillArgoCDManifestScopeIndexBatchQuery populates up to $1 unindexed
// (scope_id, generation_id) generations into argocd_manifest_scope_index in one
// idempotent statement (#11942).
//
// Invariants:
//   - Full generations (is_delta = FALSE) are selected before delta generations
//     so base rows land before their deltas; delta generations whose base is
//     not yet indexed still fall back to probing the base generation's
//     fact_records via the exact #7797 base-resolution rule.
//   - FOR KEY SHARE OF g SKIP LOCKED avoids blocking or failing against
//     concurrent generation retention prunes.
//   - Ordering the INSERT by (scope_id COLLATE "C", generation_id COLLATE "C")
//     gives concurrent backfill workers an identical lock order on conflict.
const BackfillArgoCDManifestScopeIndexBatchQuery = `
WITH candidates AS MATERIALIZED (
    SELECT
        g.scope_id,
        g.generation_id,
        g.is_delta,
        COALESCE(NULLIF(BTRIM(g.delta_union_base_commit_sha), ''), NULLIF(BTRIM(g.delta_baseline_commit_sha), '')) AS union_base_commit_sha
    FROM scope_generations AS g
    WHERE NOT EXISTS (
        SELECT 1
        FROM argocd_manifest_scope_index AS idx
        WHERE idx.scope_id = g.scope_id
          AND idx.generation_id = g.generation_id
    )
    ORDER BY g.is_delta ASC, g.ingested_at ASC, g.scope_id ASC, g.generation_id ASC
    LIMIT $1
    FOR KEY SHARE OF g SKIP LOCKED
),
resolved AS (
    SELECT
        c.scope_id,
        c.generation_id,
        resolved_base.generation_id AS base_generation_id
    FROM candidates AS c
    LEFT JOIN LATERAL (
        SELECT base.generation_id
        FROM scope_generations AS base
        WHERE c.is_delta
          AND c.union_base_commit_sha <> ''
          AND base.scope_id = c.scope_id
          AND base.is_delta = FALSE
          AND base.activated_at IS NOT NULL
          AND base.status IN ('active', 'completed', 'superseded')
          AND base.source_commit_sha = c.union_base_commit_sha
        ORDER BY (base.status IN ('active', 'completed')) DESC, base.ingested_at DESC, base.generation_id DESC
        LIMIT 1
    ) AS resolved_base ON TRUE
),
computed AS (
    SELECT
        r.scope_id,
        r.generation_id,
        (
            EXISTS (
                SELECT 1
                FROM unnest(ARRAY['content', 'file', 'gcp_cloud_relationship']::text[]) AS kinds(fact_kind)
                CROSS JOIN LATERAL (
                    SELECT 1
                    FROM fact_records AS fact
                    WHERE fact.scope_id = r.scope_id
                      AND fact.generation_id = r.generation_id
                      AND fact.fact_kind = kinds.fact_kind
                      AND (
                        lower(fact.payload::text) LIKE '%argoproj.io%'
                        OR (
                          jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') = 'array'
                          AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') > 0
                        )
                        OR (
                          jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applications') = 'array'
                          AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applications') > 0
                        )
                        OR lower(COALESCE(fact.payload ->> 'artifact_type', '')) = 'argocd'
                      )
                    LIMIT 1
                ) AS matched
            )
            OR COALESCE(base_idx.has_argocd_manifest, FALSE)
            OR (
                r.base_generation_id IS NOT NULL
                AND base_idx.scope_id IS NULL
                AND EXISTS (
                    SELECT 1
                    FROM unnest(ARRAY['content', 'file', 'gcp_cloud_relationship']::text[]) AS kinds(fact_kind)
                    CROSS JOIN LATERAL (
                        SELECT 1
                        FROM fact_records AS fact
                        WHERE fact.scope_id = r.scope_id
                          AND fact.generation_id = r.base_generation_id
                          AND fact.fact_kind = kinds.fact_kind
                          AND (
                            lower(fact.payload::text) LIKE '%argoproj.io%'
                            OR (
                              jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') = 'array'
                              AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') > 0
                            )
                            OR (
                              jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applications') = 'array'
                              AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applications') > 0
                            )
                            OR lower(COALESCE(fact.payload ->> 'artifact_type', '')) = 'argocd'
                          )
                        LIMIT 1
                    ) AS matched
                )
            )
        ) AS has_argocd_manifest,
        (
            EXISTS (
                SELECT 1
                FROM unnest(ARRAY['content', 'file']::text[]) AS kinds(fact_kind)
                CROSS JOIN LATERAL (
                    SELECT 1
                    FROM fact_records AS fact
                    WHERE fact.scope_id = r.scope_id
                      AND fact.generation_id = r.generation_id
                      AND fact.fact_kind = kinds.fact_kind
                      AND (
                        lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yaml'
                        OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yml'
                        OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.json'
                      )
                    LIMIT 1
                ) AS matched
            )
            OR COALESCE(base_idx.has_generator_config, FALSE)
            OR (
                r.base_generation_id IS NOT NULL
                AND base_idx.scope_id IS NULL
                AND EXISTS (
                    SELECT 1
                    FROM unnest(ARRAY['content', 'file']::text[]) AS kinds(fact_kind)
                    CROSS JOIN LATERAL (
                        SELECT 1
                        FROM fact_records AS fact
                        WHERE fact.scope_id = r.scope_id
                          AND fact.generation_id = r.base_generation_id
                          AND fact.fact_kind = kinds.fact_kind
                          AND (
                            lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yaml'
                            OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yml'
                            OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.json'
                          )
                        LIMIT 1
                    ) AS matched
                )
            )
        ) AS has_generator_config,
        ARRAY(
            SELECT DISTINCT cfg_path
            FROM (
                SELECT cfg_path
                FROM unnest(ARRAY['content', 'file']::text[]) AS kinds(fact_kind)
                CROSS JOIN LATERAL (
                    SELECT COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '') AS cfg_path
                    FROM fact_records AS fact
                    WHERE fact.scope_id = r.scope_id
                      AND fact.generation_id = r.generation_id
                      AND fact.fact_kind = kinds.fact_kind
                      AND (
                        lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yaml'
                        OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yml'
                        OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.json'
                      )
                    LIMIT 64
                ) AS own_paths
                UNION ALL
                SELECT unnest(COALESCE(base_idx.generator_config_paths, '{}'::text[])) AS cfg_path
                UNION ALL
                SELECT cfg_path
                FROM unnest(ARRAY['content', 'file']::text[]) AS kinds(fact_kind)
                CROSS JOIN LATERAL (
                    SELECT COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '') AS cfg_path
                    FROM fact_records AS fact
                    WHERE r.base_generation_id IS NOT NULL
                      AND base_idx.scope_id IS NULL
                      AND fact.scope_id = r.scope_id
                      AND fact.generation_id = r.base_generation_id
                      AND fact.fact_kind = kinds.fact_kind
                      AND (
                        lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yaml'
                        OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yml'
                        OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.json'
                      )
                    LIMIT 64
                ) AS fallback_base_paths
            ) AS all_paths
            WHERE cfg_path <> ''
            ORDER BY cfg_path
            LIMIT 64
        ) AS generator_config_paths
    FROM resolved AS r
    LEFT JOIN argocd_manifest_scope_index AS base_idx
      ON base_idx.scope_id = r.scope_id
     AND base_idx.generation_id = r.base_generation_id
)
INSERT INTO argocd_manifest_scope_index (
    scope_id, generation_id, has_argocd_manifest, has_generator_config, generator_config_paths, updated_at
)
SELECT
    scope_id,
    generation_id,
    has_argocd_manifest,
    has_generator_config,
    generator_config_paths,
    $2::timestamptz
FROM computed
ORDER BY scope_id COLLATE "C", generation_id COLLATE "C"
ON CONFLICT (scope_id, generation_id) DO UPDATE SET
    has_argocd_manifest = EXCLUDED.has_argocd_manifest,
    has_generator_config = EXCLUDED.has_generator_config,
    generator_config_paths = EXCLUDED.generator_config_paths,
    updated_at = EXCLUDED.updated_at
`

// BackfillArgoCDManifestScopeIndex populates up to batchLimit pre-existing
// unindexed generations into argocd_manifest_scope_index. Callers repeat until
// it returns 0 rows. It is idempotent and safe to run concurrently.
func BackfillArgoCDManifestScopeIndex(
	ctx context.Context,
	database db.ExecQueryer,
	batchLimit int,
) (int64, error) {
	if database == nil {
		return 0, fmt.Errorf("argocd manifest scope index backfill database is required")
	}
	if batchLimit <= 0 {
		batchLimit = DefaultArgoCDScopeIndexBackfillBatchLimit
	}
	result, err := database.ExecContext(ctx, BackfillArgoCDManifestScopeIndexBatchQuery, batchLimit, time.Now().UTC())
	if err != nil {
		return 0, fmt.Errorf("backfill argocd manifest scope index (batch=%d): %w", batchLimit, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("backfill argocd manifest scope index rows affected: %w", err)
	}
	return affected, nil
}
