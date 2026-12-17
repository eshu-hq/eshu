// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// DefaultArgoCDScopeIndexBackfillBatchLimit bounds each resumable backfill
// batch when a caller passes batchLimit <= 0.
const (
	DefaultArgoCDScopeIndexBackfillBatchLimit = 32
	DefaultArgoCDScopeIndexBackfillTimeout    = 60 * time.Second
	DefaultArgoCDScopeIndexParitySampleLimit  = 4
	DefaultArgoCDScopeIndexParityTimeout      = 15 * time.Second
	defaultArgoCDScopeIndexFastPollInterval   = time.Second
	defaultArgoCDScopeIndexIdlePollInterval   = time.Minute
)

// BackfillArgoCDManifestScopeIndexBatchQuery populates up to $1 unindexed
// (scope_id, generation_id) generations into argocd_manifest_scope_index in one
// idempotent statement (#11942).
//
// Invariants:
//   - Full generations (is_delta = FALSE) are selected before delta generations
//     so base rows land before their deltas; delta generations whose base is
//     not yet indexed still fall back to probing the base generation's
//     fact_records via the exact #7797 base-resolution rule.
//   - FOR NO KEY UPDATE OF g SKIP LOCKED ensures peer backfill workers skip
//     each other's in-flight candidate generations cleanly (zero duplicate
//     work) while still allowing concurrent FK checks (FOR KEY SHARE) and
//     skipping generations being deleted by retention.
//   - Ordering the INSERT by (scope_id COLLATE "C", generation_id COLLATE "C")
//     gives concurrent workers an identical lock order on conflict, and
//     monotonic OR updates ensure a concurrent pending retry's TRUE is never
//     overwritten to FALSE.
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
    FOR NO KEY UPDATE OF g SKIP LOCKED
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
WHERE argocd_manifest_scope_index.has_argocd_manifest IS DISTINCT FROM (argocd_manifest_scope_index.has_argocd_manifest OR EXCLUDED.has_argocd_manifest)
   OR argocd_manifest_scope_index.has_generator_config IS DISTINCT FROM (argocd_manifest_scope_index.has_generator_config OR EXCLUDED.has_generator_config)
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
	backfillCtx, cancel := context.WithTimeout(
		ctx,
		DefaultArgoCDScopeIndexBackfillTimeout+DefaultArgoCDScopeIndexParityClientHeadroom,
	)
	defer cancel()
	now := time.Now().UTC()
	var result sqlResultLike
	if beginner, ok := database.(db.Beginner); ok {
		tx, err := beginner.Begin(backfillCtx)
		if err != nil {
			return 0, fmt.Errorf("begin argocd manifest scope index backfill tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(
			backfillCtx,
			fmt.Sprintf("SET LOCAL statement_timeout = '%d'", DefaultArgoCDScopeIndexBackfillTimeout.Milliseconds()),
		); err != nil {
			return 0, fmt.Errorf("set argocd manifest scope index backfill timeout: %w", err)
		}
		result, err = tx.ExecContext(backfillCtx, BackfillArgoCDManifestScopeIndexBatchQuery, batchLimit, now)
		if err != nil {
			return 0, fmt.Errorf("backfill argocd manifest scope index (batch=%d): %w", batchLimit, err)
		}
		if err := tx.Commit(); err != nil {
			return 0, fmt.Errorf("commit argocd manifest scope index backfill tx: %w", err)
		}
	} else {
		var err error
		result, err = database.ExecContext(backfillCtx, BackfillArgoCDManifestScopeIndexBatchQuery, batchLimit, now)
		if err != nil {
			return 0, fmt.Errorf("backfill argocd manifest scope index (batch=%d): %w", batchLimit, err)
		}
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("backfill argocd manifest scope index rows affected: %w", err)
	}
	return affected, nil
}

type sqlResultLike interface {
	RowsAffected() (int64, error)
}

// ArgoCDManifestScopeIndexMaintenanceReport summarizes one maintenance pass.
type ArgoCDManifestScopeIndexMaintenanceReport struct {
	Backfilled int64
	Audited    int
	Drift      ArgoCDManifestScopeParityDrift
}

// ArgoCDManifestScopeIndexMaintainer drains pre-existing unindexed generations
// into argocd_manifest_scope_index in bounded batches and runs a cursor-rotating,
// timeout-bounded periodic parity audit once caught up (#11942). When
// TryLeadership is configured, only the elected reducer replica runs each pass.
type ArgoCDManifestScopeIndexMaintainer struct {
	DB                db.ExecQueryer
	BatchLimit        int
	ParitySampleLimit int
	ParityTimeout     time.Duration
	FastPollInterval  time.Duration
	IdlePollInterval  time.Duration
	Instruments       *telemetry.Instruments
	Logger            *slog.Logger
	// TryLeadership, when non-nil, acquires a single-replica advisory lock
	// around each pass and invokes fn with the pass context and session-bound
	// ExecQueryer (falling back to DB when nil). Returning (false, nil) skips
	// the pass cleanly when another replica holds leadership. Callers MUST
	// acquire the session lock from a dedicated pool separate from DB so
	// read-side parity/coverage queries on DB never self-deadlock when
	// ESHU_POSTGRES_MAX_OPEN_CONNS=1.
	TryLeadership func(ctx context.Context, fn func(context.Context, db.ExecQueryer) error) (ran bool, err error)
	// Gate optionally pauses heavy passes (#12922). Nil means ungated.
	Gate MaintenanceGate

	parityCursorScopeID string
	parityCursorGenID   string
}

// RunOnce executes one bounded backfill batch and, when no unindexed
// generations remain, audits the next keyset-rotated slice of active indexed
// partitions under a bounded timeout.
func (m *ArgoCDManifestScopeIndexMaintainer) RunOnce(ctx context.Context) (ArgoCDManifestScopeIndexMaintenanceReport, error) {
	var report ArgoCDManifestScopeIndexMaintenanceReport
	if m == nil || (m.DB == nil && m.TryLeadership == nil) {
		return report, fmt.Errorf("argocd manifest scope index maintainer database is required")
	}
	if m.TryLeadership != nil {
		_, err := m.TryLeadership(ctx, func(passCtx context.Context, passDB db.ExecQueryer) error {
			if passDB == nil {
				passDB = m.DB
			}
			var passErr error
			report, passErr = m.runPass(passCtx, passDB)
			return passErr
		})
		return report, err
	}
	return m.runPass(ctx, m.DB)
}

func (m *ArgoCDManifestScopeIndexMaintainer) runPass(
	ctx context.Context,
	database db.ExecQueryer,
) (ArgoCDManifestScopeIndexMaintenanceReport, error) {
	var report ArgoCDManifestScopeIndexMaintenanceReport
	if database == nil {
		return report, fmt.Errorf("argocd manifest scope index maintainer database is required")
	}
	backfilled, err := BackfillArgoCDManifestScopeIndex(ctx, database, m.BatchLimit)
	if err != nil {
		return report, err
	}
	report.Backfilled = backfilled
	verifyDB := m.DB
	if verifyDB == nil {
		verifyDB = database
	}
	unindexed, err := countActiveUnindexedArgoCDPartitions(ctx, verifyDB)
	if err != nil {
		return report, err
	}
	if unindexed > 0 {
		recordArgoCDScopeIndexLookup(ctx, m.Instruments, "coverage_audit", "conservative_unindexed", unindexed)
	}
	if backfilled > 0 {
		return report, nil
	}
	sampleLimit := m.ParitySampleLimit
	if sampleLimit <= 0 {
		sampleLimit = DefaultArgoCDScopeIndexParitySampleLimit
	}
	sample, err := loadArgoCDManifestScopeIndexParitySample(
		ctx,
		verifyDB,
		m.parityCursorScopeID,
		m.parityCursorGenID,
		sampleLimit,
	)
	if err != nil {
		return report, err
	}
	if len(sample) == 0 {
		m.parityCursorScopeID, m.parityCursorGenID = "", ""
		return report, nil
	}
	batchStart := time.Now()
	drift, err := verifyArgoCDManifestScopeIndexParityBounded(ctx, verifyDB, sample, m.Instruments, m.ParityTimeout)
	if err == nil {
		recordArgoCDScopeProbeDuration(ctx, m.Instruments, "parity_audit", "success", time.Since(batchStart))
		report.Audited = len(sample)
		report.Drift = drift
		m.advanceParityCursor(sample[len(sample)-1], len(sample) < sampleLimit)
		return report, nil
	}
	if !isBackfillTimeoutError(err) {
		recordArgoCDScopeProbeDuration(ctx, m.Instruments, "parity_audit", "error", time.Since(batchStart))
		return report, err
	}
	return m.bisectParityAudit(ctx, verifyDB, sample, sampleLimit, err, time.Since(batchStart))
}

// Run drives RunOnce periodically until ctx is canceled, polling rapidly while
// historical backfill batches remain and slowing to IdlePollInterval once
// caught up.
func (m *ArgoCDManifestScopeIndexMaintainer) Run(ctx context.Context) error {
	fastInterval := m.FastPollInterval
	if fastInterval <= 0 {
		fastInterval = defaultArgoCDScopeIndexFastPollInterval
	}
	idleInterval := m.IdlePollInterval
	if idleInterval <= 0 {
		idleInterval = defaultArgoCDScopeIndexIdlePollInterval
	}
	for {
		report, err := m.runGatedOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if m.Logger != nil {
				m.Logger.Error("argocd manifest scope index maintenance pass failed", "error", err)
			}
		} else if m.Logger != nil {
			if report.Backfilled > 0 {
				m.Logger.Info("argocd manifest scope index backfill batch completed", "backfilled_rows", report.Backfilled)
			} else if len(report.Drift.IndexOnly) > 0 || len(report.Drift.LegacyOnly) > 0 {
				m.Logger.Warn(
					"argocd manifest scope index parity drift detected",
					"audited_partitions", report.Audited,
					"index_only", len(report.Drift.IndexOnly),
					"legacy_only", len(report.Drift.LegacyOnly),
				)
			}
		}
		delay := idleInterval
		if err == nil && report.Backfilled > 0 {
			delay = fastInterval
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
