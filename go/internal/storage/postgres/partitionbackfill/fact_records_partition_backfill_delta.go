// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	selectPartitionDeltaBatchSQL = `
SELECT seq, domain_family, fact_id
FROM fact_records_partition_delta
ORDER BY seq ASC
LIMIT $1
`
	updatePartitionProgressDeltaSQL = `
UPDATE fact_records_partition_backfill_progress
SET deltas_replayed = deltas_replayed + $2,
    updated_at = NOW()
WHERE marker_name = $1
`
	countPartitionPendingDeltasSQL = `
SELECT COUNT(*)
FROM fact_records_partition_delta
`
	deletePartitionDeltaSeqsSQL = `
DELETE FROM fact_records_partition_delta
WHERE seq = ANY($1::bigint[])
`
)

// partitionDeltaKey is one deduplicated (domain_family, fact_id) delta.
type partitionDeltaKey struct {
	family string
	factID string
}

// runDeltaUnit replays one bounded seq-ordered delta batch: distinct keys
// are reconciled against live truth (present rows upserted into the
// shadow parent, absent rows deleted from it, so deletes never resurrect),
// then exactly the replayed seqs are deleted in the same transaction. An
// empty delta table flips the phase to validate_fks with a reset cursor.
func (r *partitionBackfillRunner) runDeltaUnit(ctx context.Context, report *Report) (bool, string, error) {
	tx, err := r.beginner.Begin(ctx)
	if err != nil {
		return false, "", fmt.Errorf("begin fact_records partition delta batch: %w", err)
	}
	progress, err := loadAndLockPartitionProgress(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if progress.phase != factRecordsPartitionPhaseDeltaDrain {
		_ = tx.Rollback()
		return false, progress.phase, nil
	}

	seqs, keys, err := selectPartitionDeltaBatch(ctx, tx, r.config.DeltaBatchSize)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if len(seqs) == 0 {
		if _, err := tx.ExecContext(ctx, advancePartitionProgressPhaseSQL, ReadyMarker, factRecordsPartitionPhaseValidateFKs); err != nil {
			_ = tx.Rollback()
			return false, "", fmt.Errorf("advance partition backfill to validate_fks: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return false, "", fmt.Errorf("commit partition backfill phase advance to validate_fks: %w", err)
		}
		r.config.Logger.Info("fact_records partition backfill: delta_drain complete, entering validate_fks")
		return false, factRecordsPartitionPhaseValidateFKs, nil
	}

	distinct := deduplicatePartitionDeltaKeys(keys)
	if err := replayPartitionDeltaKeys(ctx, tx, r.target, distinct); err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	// Delete exactly the seqs this batch read and replayed. A seq-range
	// DELETE (seq <= max) would silently eat a delta row that committed
	// after this transaction's SELECT under READ COMMITTED with
	// out-of-order BIGSERIAL commits, losing the replay forever.
	if _, err := tx.ExecContext(ctx, deletePartitionDeltaSeqsSQL, partitionInt64ArrayLiteral(seqs)); err != nil {
		_ = tx.Rollback()
		return false, "", fmt.Errorf("delete consumed fact_records_partition_delta rows: %w", err)
	}
	if _, err := tx.ExecContext(ctx, updatePartitionProgressDeltaSQL, ReadyMarker, len(seqs)); err != nil {
		_ = tx.Rollback()
		return false, "", fmt.Errorf("update fact_records_partition_backfill_progress deltas: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, "", fmt.Errorf("commit fact_records partition delta batch: %w", err)
	}
	report.DeltasReplayed += int64(len(seqs))
	return false, factRecordsPartitionPhaseDeltaDrain, nil
}

func selectPartitionDeltaBatch(ctx context.Context, tx db.Transaction, limit int) ([]int64, []partitionDeltaKey, error) {
	rows, err := tx.QueryContext(ctx, selectPartitionDeltaBatchSQL, limit)
	if err != nil {
		return nil, nil, fmt.Errorf("select fact_records_partition_delta batch: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var (
		seqs []int64
		keys []partitionDeltaKey
	)
	for rows.Next() {
		var (
			seq int64
			key partitionDeltaKey
		)
		if err := rows.Scan(&seq, &key.family, &key.factID); err != nil {
			return nil, nil, fmt.Errorf("scan fact_records_partition_delta batch: %w", err)
		}
		seqs = append(seqs, seq)
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate fact_records_partition_delta batch: %w", err)
	}
	return seqs, keys, nil
}

// partitionInt64ArrayLiteral renders seqs as the Postgres bigint[] literal
// the consumed-delta DELETE binds: "{1,42,999}". Integers render
// unquoted, so no element can escape the literal.
func partitionInt64ArrayLiteral(seqs []int64) string {
	parts := make([]string, len(seqs))
	for i, seq := range seqs {
		parts[i] = strconv.FormatInt(seq, 10)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func deduplicatePartitionDeltaKeys(keys []partitionDeltaKey) []partitionDeltaKey {
	seen := make(map[partitionDeltaKey]bool, len(keys))
	distinct := make([]partitionDeltaKey, 0, len(keys))
	for _, key := range keys {
		if seen[key] {
			continue
		}
		seen[key] = true
		distinct = append(distinct, key)
	}
	return distinct
}

// replayPartitionDeltaKeys reconciles distinct delta keys against live
// truth in two statements: rows present on live are upserted into the
// shadow parent (ON CONFLICT DO UPDATE converges every field), rows absent
// on live are deleted from the shadow parent (zero delete-resurrection).
// The op column is informational; live truth is authoritative.
func replayPartitionDeltaKeys(ctx context.Context, tx db.Transaction, target partitionShadowTarget, keys []partitionDeltaKey) error {
	if len(keys) == 0 {
		return nil
	}
	families := make([]string, len(keys))
	factIDs := make([]string, len(keys))
	for i, key := range keys {
		families[i] = key.family
		factIDs[i] = key.factID
	}
	upsert := `INSERT INTO ` + target.qualifiedParent() + ` (` + partitionFactColumns + `)
SELECT ` + partitionFactColumnsWithTable(`f`) + `
FROM fact_records AS f
JOIN unnest($1::text[], $2::text[]) AS k(domain_family, fact_id)
  ON f.domain_family = k.domain_family AND f.fact_id = k.fact_id
ON CONFLICT (domain_family, fact_id) DO UPDATE SET
    scope_id = EXCLUDED.scope_id,
    generation_id = EXCLUDED.generation_id,
    fact_kind = EXCLUDED.fact_kind,
    stable_fact_key = EXCLUDED.stable_fact_key,
    schema_version = EXCLUDED.schema_version,
    collector_kind = EXCLUDED.collector_kind,
    fencing_token = EXCLUDED.fencing_token,
    source_confidence = EXCLUDED.source_confidence,
    source_system = EXCLUDED.source_system,
    source_fact_key = EXCLUDED.source_fact_key,
    source_uri = EXCLUDED.source_uri,
    source_record_id = EXCLUDED.source_record_id,
    observed_at = EXCLUDED.observed_at,
    ingested_at = EXCLUDED.ingested_at,
    is_tombstone = EXCLUDED.is_tombstone,
    payload = EXCLUDED.payload`
	if _, err := tx.ExecContext(ctx, upsert, array.StringArray(families), array.StringArray(factIDs)); err != nil {
		return fmt.Errorf("upsert shadow parent from live fact_records: %w", err)
	}
	remove := `DELETE FROM ` + target.qualifiedParent() + ` AS s
USING unnest($1::text[], $2::text[]) AS k(domain_family, fact_id)
WHERE s.domain_family = k.domain_family
  AND s.fact_id = k.fact_id
  AND NOT EXISTS (
      SELECT 1
      FROM fact_records AS f
      WHERE f.domain_family = s.domain_family
        AND f.fact_id = s.fact_id
  )`
	if _, err := tx.ExecContext(ctx, remove, array.StringArray(families), array.StringArray(factIDs)); err != nil {
		return fmt.Errorf("delete retired rows from shadow parent: %w", err)
	}
	return nil
}

func partitionFactColumnsWithTable(alias string) string {
	cols := []string{"fact_id", "scope_id", "generation_id", "fact_kind", "stable_fact_key", "schema_version", "collector_kind", "fencing_token", "source_confidence", "source_system", "source_fact_key", "source_uri", "source_record_id", "observed_at", "ingested_at", "is_tombstone", "payload", "domain_family"}
	qualified := make([]string, len(cols))
	for i, col := range cols {
		qualified[i] = alias + "." + col
	}
	return joinPartitionColumns(qualified)
}

func joinPartitionColumns(cols []string) string {
	out := ""
	for i, col := range cols {
		if i > 0 {
			out += ", "
		}
		out += col
	}
	return out
}
