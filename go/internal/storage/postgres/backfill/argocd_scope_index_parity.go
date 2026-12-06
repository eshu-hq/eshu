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

// DefaultArgoCDScopeIndexParityClientHeadroom is added to Postgres's
// statement_timeout when setting Go's context deadline for parity audits and
// bounded index backfill batches, so Postgres returns clean SQLSTATE 57014
// before Go cancels the wire context (#11942).
const DefaultArgoCDScopeIndexParityClientHeadroom = 5 * time.Second

// ArgoCDManifestScopeParityDrift reports discrepancies observed between
// argocd_manifest_scope_index and legacy fact_records probing.
type ArgoCDManifestScopeParityDrift struct {
	IndexOnly  []ScopeGenerationPartition
	LegacyOnly []ScopeGenerationPartition
}

// CountActiveUnindexedArgoCDPartitionsQuery counts active
// relationship-eligible partitions missing from argocd_manifest_scope_index
// using only ingestion_scopes and argocd_manifest_scope_index primary keys
// (zero fact_records reads, <5ms) (#11942).
const CountActiveUnindexedArgoCDPartitionsQuery = `
SELECT COUNT(*)
FROM ingestion_scopes AS scope
WHERE scope.active_generation_id IS NOT NULL
  AND (scope.scope_kind NOT IN (` + excludedNonRelationshipScopeKindsSQL + `) OR scope.scope_kind IS NULL)
  AND NOT EXISTS (
      SELECT 1
      FROM argocd_manifest_scope_index AS idx
      WHERE idx.scope_id = scope.scope_id
        AND idx.generation_id = scope.active_generation_id
  )
`

// ListArgoCDManifestScopeIndexParitySampleQuery selects up to $3 active
// indexed (scope_id, generation_id) partitions strictly after cursor ($1, $2)
// in primary-key order for bounded cursor-rotating periodic parity auditing
// against fact_records (#11942).
const ListArgoCDManifestScopeIndexParitySampleQuery = `
SELECT idx.scope_id, idx.generation_id
FROM argocd_manifest_scope_index AS idx
JOIN LATERAL (
    SELECT 1
    FROM ingestion_scopes AS scope
    WHERE scope.scope_id = idx.scope_id
      AND scope.active_generation_id = idx.generation_id
    LIMIT 1
) AS active_scope ON TRUE
WHERE (idx.scope_id, idx.generation_id) > ($1::text, $2::text)
ORDER BY idx.scope_id ASC, idx.generation_id ASC
LIMIT $3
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

func countActiveUnindexedArgoCDPartitions(ctx context.Context, queryer db.Queryer) (int64, error) {
	rows, err := queryer.QueryContext(ctx, CountActiveUnindexedArgoCDPartitionsQuery)
	if err != nil {
		return 0, fmt.Errorf("count active unindexed argocd partitions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var count int64
	if rows.Next() {
		if err := rows.Scan(&count); err != nil {
			return 0, fmt.Errorf("scan active unindexed argocd partitions: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate active unindexed argocd partitions: %w", err)
	}
	return count, nil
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
	parityCtx, cancel := context.WithTimeout(ctx, timeout+DefaultArgoCDScopeIndexParityClientHeadroom)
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

func loadArgoCDManifestScopeIndexParitySample(
	ctx context.Context,
	queryer db.Queryer,
	cursorScopeID string,
	cursorGenID string,
	limit int,
) ([]ScopeGenerationPartition, error) {
	rows, err := queryer.QueryContext(ctx, ListArgoCDManifestScopeIndexParitySampleQuery, cursorScopeID, cursorGenID, limit)
	if err != nil {
		return nil, fmt.Errorf("sample argocd manifest scope index for parity audit: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var sample []ScopeGenerationPartition
	for rows.Next() {
		var partition ScopeGenerationPartition
		if err := rows.Scan(&partition.ScopeID, &partition.GenerationID); err != nil {
			return nil, fmt.Errorf("scan argocd manifest scope index parity sample: %w", err)
		}
		sample = append(sample, partition)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate argocd manifest scope index parity sample: %w", err)
	}
	return sample, nil
}

func (m *ArgoCDManifestScopeIndexMaintainer) advanceParityCursor(last ScopeGenerationPartition, wrap bool) {
	if wrap {
		m.parityCursorScopeID, m.parityCursorGenID = "", ""
		return
	}
	m.parityCursorScopeID, m.parityCursorGenID = last.ScopeID, last.GenerationID
}

func (m *ArgoCDManifestScopeIndexMaintainer) bisectParityAudit(
	ctx context.Context,
	verifyDB db.ExecQueryer,
	sample []ScopeGenerationPartition,
	sampleLimit int,
	batchErr error,
	batchElapsed time.Duration,
) (ArgoCDManifestScopeIndexMaintenanceReport, error) {
	var report ArgoCDManifestScopeIndexMaintenanceReport
	logger := m.Logger
	if logger == nil {
		logger = slog.Default()
	}
	wrap := len(sample) < sampleLimit
	if len(sample) == 1 {
		p := sample[0]
		recordArgoCDScopeProbeDuration(ctx, m.Instruments, "parity_audit", "timeout", batchElapsed)
		logger.WarnContext(ctx, "argocd_manifest_scope_index_parity_partition_timeout",
			"scope_id", p.ScopeID, "generation_id", p.GenerationID, "error", batchErr)
		m.advanceParityCursor(p, wrap)
		return report, nil
	}
	for i, p := range sample {
		partStart := time.Now()
		drift, err := verifyArgoCDManifestScopeIndexParityBounded(
			ctx, verifyDB, []ScopeGenerationPartition{p}, m.Instruments, m.ParityTimeout)
		if err != nil {
			if isBackfillTimeoutError(err) {
				recordArgoCDScopeProbeDuration(ctx, m.Instruments, "parity_audit", "timeout", time.Since(partStart))
				logger.WarnContext(ctx, "argocd_manifest_scope_index_parity_partition_timeout",
					"scope_id", p.ScopeID, "generation_id", p.GenerationID, "error", err)
				m.advanceParityCursor(p, i == len(sample)-1 && wrap)
				continue
			}
			recordArgoCDScopeProbeDuration(ctx, m.Instruments, "parity_audit", "error", time.Since(partStart))
			return report, err
		}
		recordArgoCDScopeProbeDuration(ctx, m.Instruments, "parity_audit", "success", time.Since(partStart))
		report.Audited++
		report.Drift.IndexOnly = append(report.Drift.IndexOnly, drift.IndexOnly...)
		report.Drift.LegacyOnly = append(report.Drift.LegacyOnly, drift.LegacyOnly...)
		m.advanceParityCursor(p, i == len(sample)-1 && wrap)
	}
	return report, nil
}
