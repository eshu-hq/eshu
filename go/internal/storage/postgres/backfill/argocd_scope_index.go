// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// LookupArgoCDManifestScopeIndexQuery resolves candidate (scope_id,
// generation_id) partitions against latest_generations and
// argocd_manifest_scope_index in one bounded primary-key lookup without
// touching fact_records (#11942). Superseded candidates are filtered out by
// latest_generations; unindexed active candidates return indexed = FALSE so
// LoadArgoCDBearingPartitions fails conservative (bearing = true) without
// scanning fact_records.
const LookupArgoCDManifestScopeIndexQuery = `WITH latest_generations AS (
    SELECT
        latest_gen.scope_id,
        COALESCE(
            scope.active_generation_id,
            latest_gen.generation_id
        ) AS generation_id
    FROM (
        SELECT DISTINCT ON (generation.scope_id)
            generation.scope_id,
            generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = ANY($1::text[])
        ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC
    ) AS latest_gen
    LEFT JOIN ingestion_scopes AS scope
      ON scope.scope_id = latest_gen.scope_id
)
SELECT
    requested.scope_id,
    requested.generation_id,
    idx.scope_id IS NOT NULL AS indexed,
    COALESCE(idx.has_argocd_manifest, FALSE) AS has_argocd_manifest
FROM (
    SELECT DISTINCT scope_id, generation_id
    FROM unnest($1::text[], $2::text[]) AS candidate(scope_id, generation_id)
) AS requested
JOIN latest_generations AS latest
  ON latest.scope_id = requested.scope_id
 AND latest.generation_id = requested.generation_id
LEFT JOIN argocd_manifest_scope_index AS idx
  ON idx.scope_id = requested.scope_id
 AND idx.generation_id = requested.generation_id
WHERE latest.generation_id IS NOT NULL
`

// UpsertArgoCDManifestScopeIndexQuery persists one full generation's
// argocd_manifest_scope_index row inside its commit transaction. Same-generation
// pending retries merge monotonically with OR so an earlier accepted batch's
// signal is never lost.
const UpsertArgoCDManifestScopeIndexQuery = `
INSERT INTO argocd_manifest_scope_index (
    scope_id, generation_id, has_argocd_manifest, has_generator_config, generator_config_paths, updated_at
) VALUES ($1, $2, $3, $4, $5::text[], $6)
ON CONFLICT (scope_id, generation_id) DO UPDATE SET
    has_argocd_manifest = argocd_manifest_scope_index.has_argocd_manifest OR EXCLUDED.has_argocd_manifest,
    has_generator_config = argocd_manifest_scope_index.has_generator_config OR EXCLUDED.has_generator_config,
    generator_config_paths = ARRAY(
        SELECT DISTINCT p
        FROM (
            SELECT unnest(argocd_manifest_scope_index.generator_config_paths) AS p
            UNION ALL
            SELECT unnest(EXCLUDED.generator_config_paths) AS p
        ) AS combined
        WHERE p <> ''
        ORDER BY p
        LIMIT 64
    ),
    updated_at = EXCLUDED.updated_at
`

// UpsertArgoCDManifestScopeIndexWithDeltaBaseQuery persists one delta
// generation's argocd_manifest_scope_index row, inheriting unchanged ArgoCD
// manifests and generator configs from its resolved base full generation ($6).
// When the base generation is already in argocd_manifest_scope_index (steady
// state), fact_records is never touched; during rolling upgrade before backfill
// completes, the base_fallback CTE probes fact_records for $6 so no inherited
// ArgoCD manifest is dropped.
const UpsertArgoCDManifestScopeIndexWithDeltaBaseQuery = `
WITH base_entry AS (
    SELECT has_argocd_manifest, has_generator_config, generator_config_paths
    FROM argocd_manifest_scope_index
    WHERE scope_id = $1
      AND generation_id = $6
),
base_fallback AS (
    SELECT
        EXISTS (
            SELECT 1
            FROM unnest(ARRAY['content', 'file', 'gcp_cloud_relationship']::text[]) AS kinds(fact_kind)
            CROSS JOIN LATERAL (
                SELECT 1
                FROM fact_records AS fact
                WHERE fact.scope_id = $1
                  AND fact.generation_id = $6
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
        ) AS has_argocd_manifest,
        EXISTS (
            SELECT 1
            FROM unnest(ARRAY['content', 'file']::text[]) AS kinds(fact_kind)
            CROSS JOIN LATERAL (
                SELECT 1
                FROM fact_records AS fact
                WHERE fact.scope_id = $1
                  AND fact.generation_id = $6
                  AND fact.fact_kind = kinds.fact_kind
                  AND (
                    lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yaml'
                    OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yml'
                    OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.json'
                  )
                LIMIT 1
            ) AS matched
        ) AS has_generator_config,
        ARRAY(
            SELECT DISTINCT cfg_path
            FROM unnest(ARRAY['content', 'file']::text[]) AS kinds(fact_kind)
            CROSS JOIN LATERAL (
                SELECT COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '') AS cfg_path
                FROM fact_records AS fact
                WHERE fact.scope_id = $1
                  AND fact.generation_id = $6
                  AND fact.fact_kind = kinds.fact_kind
                  AND (
                    lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yaml'
                    OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yml'
                    OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.json'
                  )
                LIMIT 64
            ) AS matched_paths
            WHERE cfg_path <> ''
            ORDER BY cfg_path
            LIMIT 64
        ) AS generator_config_paths
    WHERE NOT EXISTS (SELECT 1 FROM base_entry)
),
effective_base AS (
    SELECT has_argocd_manifest, has_generator_config, generator_config_paths FROM base_entry
    UNION ALL
    SELECT has_argocd_manifest, has_generator_config, generator_config_paths FROM base_fallback
)
INSERT INTO argocd_manifest_scope_index (
    scope_id, generation_id, has_argocd_manifest, has_generator_config, generator_config_paths, updated_at
)
SELECT
    $1::text,
    $2::text,
    ($3::boolean OR COALESCE((SELECT has_argocd_manifest FROM effective_base LIMIT 1), FALSE)),
    ($4::boolean OR COALESCE((SELECT has_generator_config FROM effective_base LIMIT 1), FALSE)),
    ARRAY(
        SELECT DISTINCT p
        FROM (
            SELECT unnest($5::text[]) AS p
            UNION ALL
            SELECT unnest(COALESCE((SELECT generator_config_paths FROM effective_base LIMIT 1), '{}'::text[])) AS p
        ) AS combined
        WHERE p <> ''
        ORDER BY p
        LIMIT 64
    ),
    $7::timestamptz
ON CONFLICT (scope_id, generation_id) DO UPDATE SET
    has_argocd_manifest = argocd_manifest_scope_index.has_argocd_manifest OR EXCLUDED.has_argocd_manifest,
    has_generator_config = argocd_manifest_scope_index.has_generator_config OR EXCLUDED.has_generator_config,
    generator_config_paths = ARRAY(
        SELECT DISTINCT p
        FROM (
            SELECT unnest(argocd_manifest_scope_index.generator_config_paths) AS p
            UNION ALL
            SELECT unnest(EXCLUDED.generator_config_paths) AS p
        ) AS combined
        WHERE p <> ''
        ORDER BY p
        LIMIT 64
    ),
    updated_at = EXCLUDED.updated_at
`

// UpsertArgoCDManifestScopeIndex writes one generation's index row inside its
// commit transaction. When baseGenerationID is non-empty (delta generation with
// a resolved base), it merges inherited base flags atomically in SQL.
func UpsertArgoCDManifestScopeIndex(
	ctx context.Context,
	exec db.Executor,
	entry ArgoCDManifestScopeIndexEntry,
	baseGenerationID string,
	updatedAt time.Time,
) error {
	if exec == nil {
		return fmt.Errorf("argocd manifest scope index executor is required")
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	paths := entry.GeneratorConfigPaths
	if paths == nil {
		paths = []string{}
	}
	if strings.TrimSpace(baseGenerationID) != "" {
		_, err := exec.ExecContext(
			ctx,
			UpsertArgoCDManifestScopeIndexWithDeltaBaseQuery,
			entry.ScopeID,
			entry.GenerationID,
			entry.HasArgoCDManifest,
			entry.HasGeneratorConfig,
			array.StringArray(paths),
			baseGenerationID,
			updatedAt.UTC(),
		)
		if err != nil {
			return fmt.Errorf("upsert argocd manifest scope index with delta base: %w", err)
		}
		return nil
	}
	_, err := exec.ExecContext(
		ctx,
		UpsertArgoCDManifestScopeIndexQuery,
		entry.ScopeID,
		entry.GenerationID,
		entry.HasArgoCDManifest,
		entry.HasGeneratorConfig,
		array.StringArray(paths),
		updatedAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("upsert argocd manifest scope index: %w", err)
	}
	return nil
}

type argoCDScopeIndexInstrumentsKey struct{}

// WithArgoCDScopeIndexInstruments attaches telemetry instruments to ctx so
// LoadArgoCDBearingPartitions and LoadArgoCDGeneratorConfigFacts record index
// hit/fallback counts and probe latency without altering their public
// signatures.
func WithArgoCDScopeIndexInstruments(ctx context.Context, instruments *telemetry.Instruments) context.Context {
	if instruments == nil {
		return ctx
	}
	return context.WithValue(ctx, argoCDScopeIndexInstrumentsKey{}, instruments)
}

func argoCDScopeIndexInstrumentsFromContext(ctx context.Context) *telemetry.Instruments {
	if ctx == nil {
		return nil
	}
	inst, _ := ctx.Value(argoCDScopeIndexInstrumentsKey{}).(*telemetry.Instruments)
	return inst
}

func recordArgoCDScopeIndexLookup(ctx context.Context, inst *telemetry.Instruments, operation, result string, count int64) {
	if inst == nil || inst.ArgoCDManifestScopeIndexLookups == nil || count <= 0 {
		return
	}
	inst.ArgoCDManifestScopeIndexLookups.Add(ctx, count, metric.WithAttributes(
		attribute.String("operation", operation),
		attribute.String("result", result),
	))
}

func recordArgoCDScopeProbeDuration(ctx context.Context, inst *telemetry.Instruments, operation, outcome string, elapsed time.Duration) {
	if inst == nil || inst.ArgoCDManifestScopeProbeDuration == nil {
		return
	}
	inst.ArgoCDManifestScopeProbeDuration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(
		attribute.String("operation", operation),
		attribute.String("outcome", outcome),
	))
}

func recordArgoCDScopeParityDrift(ctx context.Context, inst *telemetry.Instruments, direction string, count int64) {
	if inst == nil || inst.ArgoCDManifestScopeParityDrift == nil || count <= 0 {
		return
	}
	inst.ArgoCDManifestScopeParityDrift.Add(ctx, count, metric.WithAttributes(
		attribute.String("direction", direction),
	))
}

// ListArgoCDBearingPartitionsParityOracleQuery evaluates the delta-effective
// ArgoCD-bearing verdict directly from fact_records, resolving #7797 base full
// generations for delta generations so parity verification agrees with
// argocd_manifest_scope_index across both full and delta generations (#11942).
const ListArgoCDBearingPartitionsParityOracleQuery = `WITH latest_generations AS (
    SELECT
        latest_gen.scope_id,
        COALESCE(
            scope.active_generation_id,
            latest_gen.generation_id
        ) AS generation_id
    FROM (
        SELECT DISTINCT ON (generation.scope_id)
            generation.scope_id,
            generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = ANY($1::text[])
        ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC
    ) AS latest_gen
    LEFT JOIN ingestion_scopes AS scope
      ON scope.scope_id = latest_gen.scope_id
)
SELECT requested.scope_id, requested.generation_id
FROM (
    SELECT DISTINCT scope_id, generation_id
    FROM unnest($1::text[], $2::text[]) AS candidate(scope_id, generation_id)
) AS requested
JOIN latest_generations AS latest
  ON latest.scope_id = requested.scope_id
 AND latest.generation_id = requested.generation_id
JOIN scope_generations AS g
  ON g.scope_id = requested.scope_id
 AND g.generation_id = requested.generation_id
LEFT JOIN LATERAL (
    SELECT ARRAY(
        SELECT DISTINCT gen_id
        FROM (
            SELECT requested.generation_id AS gen_id
            UNION ALL
            SELECT base.generation_id
            FROM scope_generations AS base
            WHERE g.is_delta
              AND COALESCE(g.payload ->> 'delta_incremental', '') <> 'true'
              AND COALESCE(NULLIF(BTRIM(g.delta_union_base_commit_sha), ''), NULLIF(BTRIM(g.delta_baseline_commit_sha), '')) <> ''
              AND base.scope_id = g.scope_id
              AND base.is_delta = FALSE
              AND base.activated_at IS NOT NULL
              AND base.status IN ('active', 'completed', 'superseded')
              AND base.source_commit_sha = COALESCE(NULLIF(BTRIM(g.delta_union_base_commit_sha), ''), NULLIF(BTRIM(g.delta_baseline_commit_sha), ''))
            UNION ALL
            SELECT chain_gen.generation_id
            FROM (
                SELECT base.activated_at AS floor_activated_at
                FROM scope_generations AS base
                WHERE g.is_delta
                  AND COALESCE(g.payload ->> 'delta_incremental', '') = 'true'
                  AND base.scope_id = g.scope_id
                  AND base.is_delta = FALSE
                  AND base.activated_at IS NOT NULL
                  AND base.status IN ('active', 'completed', 'superseded')
                  AND (
                      g.activated_at IS NULL
                      OR base.activated_at < g.activated_at
                      OR (base.activated_at = g.activated_at AND base.generation_id < g.generation_id)
                  )
                  AND (
                      COALESCE(NULLIF(BTRIM(g.delta_union_base_commit_sha), ''), NULLIF(BTRIM(g.delta_baseline_commit_sha), ''), '') = ''
                      OR base.source_commit_sha = COALESCE(NULLIF(BTRIM(g.delta_union_base_commit_sha), ''), NULLIF(BTRIM(g.delta_baseline_commit_sha), ''))
                  )
                ORDER BY base.activated_at DESC, base.generation_id DESC
                LIMIT 1
            ) AS chain_floor
            JOIN scope_generations AS chain_gen
              ON chain_gen.scope_id = g.scope_id
             AND chain_gen.activated_at IS NOT NULL
             AND chain_gen.status IN ('active', 'completed', 'superseded')
             AND chain_gen.activated_at >= chain_floor.floor_activated_at
             AND (
                 g.activated_at IS NULL
                 OR chain_gen.activated_at < g.activated_at
                 OR (chain_gen.activated_at = g.activated_at AND chain_gen.generation_id < g.generation_id)
             )
        ) AS all_gens
        WHERE gen_id IS NOT NULL
    ) AS gen_ids
) AS resolved_gens ON TRUE
WHERE latest.generation_id IS NOT NULL
  AND EXISTS (
    SELECT 1
    FROM unnest(resolved_gens.gen_ids) AS gens(gen_id)
    CROSS JOIN unnest(ARRAY['content', 'file', 'gcp_cloud_relationship']::text[]) AS kinds(fact_kind)
    CROSS JOIN LATERAL (
        SELECT 1
        FROM fact_records AS fact
        WHERE gens.gen_id IS NOT NULL
          AND fact.scope_id = requested.scope_id
          AND fact.generation_id = gens.gen_id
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
`
