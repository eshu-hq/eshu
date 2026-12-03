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
// LoadArgoCDBearingPartitions falls back to ListArgoCDBearingPartitionsQuery
// for only that unindexed subset.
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

// ArgoCDManifestScopeParityDrift reports discrepancies observed between
// argocd_manifest_scope_index and legacy fact_records probing.
type ArgoCDManifestScopeParityDrift struct {
	IndexOnly  []ScopeGenerationPartition
	LegacyOnly []ScopeGenerationPartition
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
    SELECT base.generation_id
    FROM scope_generations AS base
    WHERE g.is_delta
      AND COALESCE(NULLIF(BTRIM(g.delta_union_base_commit_sha), ''), NULLIF(BTRIM(g.delta_baseline_commit_sha), '')) <> ''
      AND base.scope_id = g.scope_id
      AND base.is_delta = FALSE
      AND base.activated_at IS NOT NULL
      AND base.status IN ('active', 'completed', 'superseded')
      AND base.source_commit_sha = COALESCE(NULLIF(BTRIM(g.delta_union_base_commit_sha), ''), NULLIF(BTRIM(g.delta_baseline_commit_sha), ''))
    ORDER BY (base.status IN ('active', 'completed')) DESC, base.ingested_at DESC, base.generation_id DESC
    LIMIT 1
) AS resolved_base ON TRUE
WHERE latest.generation_id IS NOT NULL
  AND EXISTS (
    SELECT 1
    FROM unnest(ARRAY[requested.generation_id, resolved_base.generation_id]::text[]) AS gens(gen_id)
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

// VerifyArgoCDManifestScopeIndexParity compares indexed verdicts in
// argocd_manifest_scope_index against the delta-effective fact_records oracle
// (ListArgoCDBearingPartitionsParityOracleQuery) for candidatePartitions,
// emitting eshu_dp_argocd_manifest_scope_parity_drift_total for any
// discrepancy.
func VerifyArgoCDManifestScopeIndexParity(
	ctx context.Context,
	queryer db.Queryer,
	candidatePartitions []ScopeGenerationPartition,
	instruments *telemetry.Instruments,
) (ArgoCDManifestScopeParityDrift, error) {
	if queryer == nil || len(candidatePartitions) == 0 {
		return ArgoCDManifestScopeParityDrift{}, nil
	}
	indexedBearing, indexedSeen, _, err := queryArgoCDManifestScopeIndex(ctx, queryer, candidatePartitions)
	if err != nil {
		return ArgoCDManifestScopeParityDrift{}, err
	}
	if len(indexedSeen) == 0 {
		return ArgoCDManifestScopeParityDrift{}, nil
	}
	legacyBearing, err := queryArgoCDBearingPartitionsWithSQL(ctx, queryer, ListArgoCDBearingPartitionsParityOracleQuery, indexedSeen)
	if err != nil {
		return ArgoCDManifestScopeParityDrift{}, err
	}
	var drift ArgoCDManifestScopeParityDrift
	for _, partition := range indexedSeen {
		_, inIndex := indexedBearing[partition]
		_, inLegacy := legacyBearing[partition]
		switch {
		case inIndex && !inLegacy:
			drift.IndexOnly = append(drift.IndexOnly, partition)
		case !inIndex && inLegacy:
			drift.LegacyOnly = append(drift.LegacyOnly, partition)
		}
	}
	recordArgoCDScopeParityDrift(ctx, instruments, "index_only", int64(len(drift.IndexOnly)))
	recordArgoCDScopeParityDrift(ctx, instruments, "legacy_only", int64(len(drift.LegacyOnly)))
	return drift, nil
}

func verifyArgoCDManifestScopeIndexParityBounded(
	ctx context.Context,
	database db.ExecQueryer,
	sample []ScopeGenerationPartition,
	instruments *telemetry.Instruments,
	timeout time.Duration,
) (ArgoCDManifestScopeParityDrift, error) {
	if timeout <= 0 {
		timeout = DefaultArgoCDScopeIndexParityTimeout
	}
	parityCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if beginner, ok := database.(db.Beginner); ok {
		tx, err := beginner.Begin(parityCtx)
		if err != nil {
			return ArgoCDManifestScopeParityDrift{}, fmt.Errorf("begin argocd parity audit transaction: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(parityCtx, "SET TRANSACTION READ ONLY"); err != nil {
			return ArgoCDManifestScopeParityDrift{}, fmt.Errorf("set argocd parity audit read only: %w", err)
		}
		timeoutMS := max(timeout.Milliseconds(), int64(1))
		if _, err := tx.ExecContext(parityCtx, fmt.Sprintf("SET LOCAL statement_timeout = '%d'", timeoutMS)); err != nil {
			return ArgoCDManifestScopeParityDrift{}, fmt.Errorf("set argocd parity audit statement_timeout: %w", err)
		}
		return VerifyArgoCDManifestScopeIndexParity(parityCtx, tx, sample, instruments)
	}
	return VerifyArgoCDManifestScopeIndexParity(parityCtx, database, sample, instruments)
}
