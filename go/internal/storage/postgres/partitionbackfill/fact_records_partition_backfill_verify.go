// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// partitionRowHashExpr renders one fact_records row deterministically for
// the equivalence sweep: every column in physical order, each length-framed
// (length || ':' || value, NULL as bare 'N') so field boundaries cannot
// merge and NULL never conflates with an empty string. Timestamptz renders
// as epoch seconds (timezone-independent); payload renders as canonical
// jsonb text. chr(0) is deliberately not used: PostgreSQL text forbids it
// (SQLSTATE 54000).
const partitionRowHashExpr = `coalesce(length(domain_family)::text || ':' || domain_family, 'N') || coalesce(length(fact_id)::text || ':' || fact_id, 'N') || coalesce(length(scope_id)::text || ':' || scope_id, 'N') || coalesce(length(generation_id)::text || ':' || generation_id, 'N') || coalesce(length(fact_kind)::text || ':' || fact_kind, 'N') || coalesce(length(stable_fact_key)::text || ':' || stable_fact_key, 'N') || coalesce(length(schema_version)::text || ':' || schema_version, 'N') || coalesce(length(collector_kind)::text || ':' || collector_kind, 'N') || coalesce(length(fencing_token::text)::text || ':' || fencing_token::text, 'N') || coalesce(length(source_confidence)::text || ':' || source_confidence, 'N') || coalesce(length(source_system)::text || ':' || source_system, 'N') || coalesce(length(source_fact_key)::text || ':' || source_fact_key, 'N') || coalesce(length(source_uri)::text || ':' || source_uri, 'N') || coalesce(length(source_record_id)::text || ':' || source_record_id, 'N') || coalesce(length(extract(epoch FROM observed_at)::text)::text || ':' || extract(epoch FROM observed_at)::text, 'N') || coalesce(length(extract(epoch FROM ingested_at)::text)::text || ':' || extract(epoch FROM ingested_at)::text, 'N') || coalesce(length(is_tombstone::text)::text || ':' || is_tombstone::text, 'N') || coalesce(length(payload::text)::text || ':' || payload::text, 'N')`

// partitionChunkSnapshot is one fact_id chunk's active-delta count plus
// the live and shadow (COUNT(*), deterministic row hash) sums, all read
// under one exact MVCC snapshot.
type partitionChunkSnapshot struct {
	activeDeltas int64
	liveCount    int64
	liveHash     string
	shadowCount  int64
	shadowHash   string
}

// match reports whether live and shadow agree on the chunk.
func (s partitionChunkSnapshot) match() bool {
	return s.liveCount == s.shadowCount && s.liveHash == s.shadowHash
}

// partitionChunkSnapshotSQL renders the single-statement chunk comparison:
// the active-delta count, the live sum, and the shadow sum are CTEs of one
// SELECT, so all three share one exact MVCC snapshot even under READ
// COMMITTED and a concurrent commit can never skew them against each other.
func partitionChunkSnapshotSQL(shadowParent string) string {
	sum := func(table string) string {
		return `SELECT COUNT(*) AS n, COALESCE(SUM(hashtextextended(` + partitionRowHashExpr + `, 0)), 0)::text AS h FROM ` + table + ` WHERE fact_id > $1 AND fact_id <= $2`
	}
	return `WITH chunk_deltas AS (
    SELECT COUNT(*) AS active FROM fact_records_partition_delta WHERE fact_id > $1 AND fact_id <= $2
), live_sum AS (` + sum("fact_records") + `),
shadow_sum AS (` + sum(shadowParent) + `)
SELECT (SELECT active FROM chunk_deltas), live_sum.n, live_sum.h, shadow_sum.n, shadow_sum.h
FROM live_sum, shadow_sum`
}

// snapshotPartitionChunk reads one chunk's active-delta count and both
// (COUNT(*), hash) sums in a single statement.
//
// The hash sum renders as exact numeric text: SUM(int8) widens to numeric
// past the int64 range, which no int64 scan can hold.
func snapshotPartitionChunk(ctx context.Context, tx db.Transaction, target partitionShadowTarget, cursor, last string) (partitionChunkSnapshot, error) {
	var snap partitionChunkSnapshot
	rows, err := tx.QueryContext(ctx, partitionChunkSnapshotSQL(target.qualifiedParent()), cursor, last)
	if err != nil {
		return snap, fmt.Errorf("snapshot partition verify chunk (%q, %q]: %w", cursor, last, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return snap, fmt.Errorf("snapshot partition verify chunk (%q, %q]: %w", cursor, last, err)
		}
		return snap, fmt.Errorf("snapshot partition verify chunk (%q, %q]: no row", cursor, last)
	}
	if err := rows.Scan(&snap.activeDeltas, &snap.liveCount, &snap.liveHash, &snap.shadowCount, &snap.shadowHash); err != nil {
		return snap, fmt.Errorf("scan partition verify chunk (%q, %q]: %w", cursor, last, err)
	}
	if err := rows.Err(); err != nil {
		return snap, fmt.Errorf("iterate partition verify chunk (%q, %q]: %w", cursor, last, err)
	}
	return snap, nil
}

// recopyPartitionChunk converges one mismatched chunk from live truth:
// present rows are upserted, shadow rows missing on live are deleted.
func recopyPartitionChunk(ctx context.Context, tx db.Transaction, target partitionShadowTarget, cursor, last string) error {
	parent := target.qualifiedParent()
	upsert := `INSERT INTO ` + parent + ` (` + partitionFactColumns + `)
SELECT ` + partitionFactColumns + `
FROM fact_records
WHERE fact_id > $1
  AND fact_id <= $2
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
	if _, err := tx.ExecContext(ctx, upsert, cursor, last); err != nil {
		return fmt.Errorf("re-copy mismatched partition verify chunk: %w", err)
	}
	remove := `DELETE FROM ` + parent + ` AS s
WHERE s.fact_id > $1
  AND s.fact_id <= $2
  AND NOT EXISTS (
      SELECT 1
      FROM fact_records AS f
      WHERE f.domain_family = s.domain_family
        AND f.fact_id = s.fact_id
  )`
	if _, err := tx.ExecContext(ctx, remove, cursor, last); err != nil {
		return fmt.Errorf("delete retired rows from mismatched partition verify chunk: %w", err)
	}
	return nil
}

const (
	selectPartitionVerifyIDsSQL = `
SELECT fact_id
FROM fact_records
WHERE fact_id > $1
ORDER BY fact_id ASC
LIMIT $2
`
	updatePartitionProgressVerifyCursorSQL = `
UPDATE fact_records_partition_backfill_progress
SET cursor_fact_id = $2,
    updated_at = NOW()
WHERE marker_name = $1
`
)

// runVerifyUnit compares one bounded fact_id chunk between live
// fact_records and the shadow parent (COUNT(*) plus deterministic row
// hash). The chunk-delta check and both sums share one statement and one
// exact MVCC snapshot, so concurrent commits can never skew the three
// readings against each other. A chunk with active delta keys routes back
// to delta_drain (the drain's return to verify resets the cursor for a
// full re-sweep). A mismatch with no active delta keys re-copies the chunk
// and re-snapshots at once; newly arrived deltas route to delta_drain, a
// surviving mismatch fails closed. An exhausted sweep with zero pending
// deltas and zero tail shadow rows stamps the ready marker.
func (r *partitionBackfillRunner) runVerifyUnit(ctx context.Context, report *Report) (bool, string, error) {
	tx, err := r.beginner.Begin(ctx)
	if err != nil {
		return false, "", fmt.Errorf("begin fact_records partition verify chunk: %w", err)
	}
	progress, err := loadAndLockPartitionProgress(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if progress.phase != factRecordsPartitionPhaseVerify {
		_ = tx.Rollback()
		return false, progress.phase, nil
	}

	ids, err := selectPartitionVerifyIDs(ctx, tx, progress.cursorFactID, r.config.BatchSize)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if len(ids) == 0 {
		return r.finishPartitionVerifySweep(ctx, tx, report)
	}
	last := ids[len(ids)-1]

	snap, err := snapshotPartitionChunk(ctx, tx, r.target, progress.cursorFactID, last)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if snap.activeDeltas > 0 {
		if _, err := tx.ExecContext(ctx, advancePartitionProgressPhaseSQL, ReadyMarker, factRecordsPartitionPhaseDeltaDrain); err != nil {
			_ = tx.Rollback()
			return false, "", fmt.Errorf("route partition verify chunk with active deltas to delta_drain: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return false, "", fmt.Errorf("commit partition verify reroute to delta_drain: %w", err)
		}
		r.config.Logger.Info("fact_records partition backfill: verify chunk has active deltas, draining first",
			"cursor_fact_id", progress.cursorFactID, "active_deltas", snap.activeDeltas)
		return false, factRecordsPartitionPhaseDeltaDrain, nil
	}

	if !snap.match() {
		report.VerifyMismatches++
		if err := recopyPartitionChunk(ctx, tx, r.target, progress.cursorFactID, last); err != nil {
			_ = tx.Rollback()
			return false, "", err
		}
		snap, err = snapshotPartitionChunk(ctx, tx, r.target, progress.cursorFactID, last)
		if err != nil {
			_ = tx.Rollback()
			return false, "", err
		}
		if snap.activeDeltas > 0 {
			if _, err := tx.ExecContext(ctx, advancePartitionProgressPhaseSQL, ReadyMarker, factRecordsPartitionPhaseDeltaDrain); err != nil {
				_ = tx.Rollback()
				return false, "", fmt.Errorf("route partition verify chunk with re-check deltas to delta_drain: %w", err)
			}
			if err := tx.Commit(); err != nil {
				return false, "", fmt.Errorf("commit partition verify reroute to delta_drain: %w", err)
			}
			r.config.Logger.Info("fact_records partition backfill: verify chunk gained deltas during re-copy, draining first",
				"cursor_fact_id", progress.cursorFactID, "active_deltas", snap.activeDeltas)
			return false, factRecordsPartitionPhaseDeltaDrain, nil
		}
		if !snap.match() {
			_ = tx.Rollback()
			return false, "", fmt.Errorf("fact_records partition verify chunk (%q, %q] mismatches after re-copy: shadow cannot converge", progress.cursorFactID, last)
		}
	}
	if _, err := tx.ExecContext(ctx, updatePartitionProgressVerifyCursorSQL, ReadyMarker, last); err != nil {
		_ = tx.Rollback()
		return false, "", fmt.Errorf("update fact_records_partition_backfill_progress verify cursor: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, "", fmt.Errorf("commit fact_records partition verify chunk: %w", err)
	}
	report.VerifyChunks++
	report.CursorFactID = last
	return false, factRecordsPartitionPhaseVerify, nil
}

func selectPartitionVerifyIDs(ctx context.Context, tx db.Transaction, cursor string, limit int) ([]string, error) {
	rows, err := tx.QueryContext(ctx, selectPartitionVerifyIDsSQL, cursor, limit)
	if err != nil {
		return nil, fmt.Errorf("select partition verify chunk: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan partition verify chunk: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate partition verify chunk: %w", err)
	}
	return ids, nil
}

// finishPartitionVerifySweep stamps the ready marker when an exhausted
// sweep meets zero pending deltas and zero tail shadow rows past the sweep
// cursor, else routes back to delta_drain for a full re-sweep. Tail shadow
// orphans (rows past MAX(live.fact_id), or the whole shadow when live is
// empty) are deleted when absent on live before the reroute, so the marker
// is never stamped while they exist.
func (r *partitionBackfillRunner) finishPartitionVerifySweep(ctx context.Context, tx db.Transaction, report *Report) (bool, string, error) {
	progress, err := loadAndLockPartitionProgress(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	pending, err := countPartitionPendingDeltas(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if pending > 0 {
		if _, err := tx.ExecContext(ctx, advancePartitionProgressPhaseSQL, ReadyMarker, factRecordsPartitionPhaseDeltaDrain); err != nil {
			_ = tx.Rollback()
			return false, "", fmt.Errorf("route partition verify completion with pending deltas to delta_drain: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return false, "", fmt.Errorf("commit partition verify reroute to delta_drain: %w", err)
		}
		r.config.Logger.Info("fact_records partition backfill: sweep complete with pending deltas, draining for a re-sweep",
			"pending_deltas", pending)
		return false, factRecordsPartitionPhaseDeltaDrain, nil
	}
	tail, err := countPartitionTailShadowRows(ctx, tx, r.target, progress.cursorFactID)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if tail > 0 {
		cleaned, err := deletePartitionTailShadowOrphans(ctx, tx, r.target, progress.cursorFactID)
		if err != nil {
			_ = tx.Rollback()
			return false, "", err
		}
		if _, err := tx.ExecContext(ctx, advancePartitionProgressPhaseSQL, ReadyMarker, factRecordsPartitionPhaseDeltaDrain); err != nil {
			_ = tx.Rollback()
			return false, "", fmt.Errorf("route partition verify completion with tail shadow rows to delta_drain: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return false, "", fmt.Errorf("commit partition verify reroute to delta_drain: %w", err)
		}
		r.config.Logger.Info("fact_records partition backfill: sweep complete with tail shadow rows, cleaning and draining for a re-sweep",
			"cursor_fact_id", progress.cursorFactID, "tail_shadow_rows", tail, "orphans_cleaned", cleaned)
		return false, factRecordsPartitionPhaseDeltaDrain, nil
	}

	res, err := tx.ExecContext(ctx, markShadowReadySQL, ReadyMarker, ContractVersion)
	if err != nil {
		_ = tx.Rollback()
		return false, "", fmt.Errorf("mark fact_records_partition_backfill_markers ready: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return false, "", fmt.Errorf("count stamped fact_records_partition_backfill_markers rows: %w", err)
	}
	if _, err := tx.ExecContext(ctx, updatePartitionProgressVerifyCursorSQL, ReadyMarker, ""); err != nil {
		_ = tx.Rollback()
		return false, "", fmt.Errorf("reset fact_records_partition_backfill_progress cursor: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, "", fmt.Errorf("commit fact_records partition shadow ready marker: %w", err)
	}

	r.config.Logger.Info("fact_records partition backfill: shadow verified, ready marker stamped")
	report.Ready = true
	report.MarkedReady = affected == 1
	report.CursorFactID = ""
	return true, factRecordsPartitionPhaseReady, nil
}

// countPartitionPendingDeltas returns the rows still waiting in the delta
// table. Scan and iteration errors are returned, never discarded.
func countPartitionPendingDeltas(ctx context.Context, tx db.Transaction) (int64, error) {
	rows, err := tx.QueryContext(ctx, countPartitionPendingDeltasSQL)
	if err != nil {
		return 0, fmt.Errorf("count pending fact_records_partition_delta rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, fmt.Errorf("count pending fact_records_partition_delta rows: %w", err)
		}
		return 0, fmt.Errorf("count pending fact_records_partition_delta rows: no row")
	}
	var pending int64
	if err := rows.Scan(&pending); err != nil {
		return 0, fmt.Errorf("scan pending fact_records_partition_delta rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate pending fact_records_partition_delta rows: %w", err)
	}
	return pending, nil
}

// countPartitionTailShadowRows counts shadow-parent rows past the sweep
// cursor: rows no chunk ever compared. When live fact_records is empty the
// cursor is "" and the count covers the entire shadow table.
func countPartitionTailShadowRows(ctx context.Context, tx db.Transaction, target partitionShadowTarget, cursor string) (int64, error) {
	stmt := `SELECT COUNT(*) FROM ` + target.qualifiedParent() + ` WHERE fact_id > $1`
	rows, err := tx.QueryContext(ctx, stmt, cursor)
	if err != nil {
		return 0, fmt.Errorf("count tail shadow rows past %q: %w", cursor, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, fmt.Errorf("count tail shadow rows past %q: %w", cursor, err)
		}
		return 0, fmt.Errorf("count tail shadow rows past %q: no row", cursor)
	}
	var tail int64
	if err := rows.Scan(&tail); err != nil {
		return 0, fmt.Errorf("scan tail shadow rows past %q: %w", cursor, err)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate tail shadow rows past %q: %w", cursor, err)
	}
	return tail, nil
}

// deletePartitionTailShadowOrphans deletes tail shadow rows absent on live
// and returns the cleaned count. Tail rows present on live (legitimate
// concurrent inserts whose deltas are still pending) are left for the
// drain-and-resweep cycle to converge.
func deletePartitionTailShadowOrphans(ctx context.Context, tx db.Transaction, target partitionShadowTarget, cursor string) (int64, error) {
	parent := target.qualifiedParent()
	stmt := `DELETE FROM ` + parent + ` AS s
WHERE s.fact_id > $1
  AND NOT EXISTS (
      SELECT 1
      FROM fact_records AS f
      WHERE f.domain_family = s.domain_family
        AND f.fact_id = s.fact_id
  )`
	res, err := tx.ExecContext(ctx, stmt, cursor)
	if err != nil {
		return 0, fmt.Errorf("delete tail shadow orphans past %q: %w", cursor, err)
	}
	cleaned, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count cleaned tail shadow orphans past %q: %w", cursor, err)
	}
	return cleaned, nil
}
