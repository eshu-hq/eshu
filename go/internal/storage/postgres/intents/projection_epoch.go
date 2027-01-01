// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	repoDependencyProjectionDomain = "repo_dependency"
	staleEpochCandidateMultiplier  = 8
	minStaleEpochCandidateScan     = 128
)

const markIntentsCompletedWithEpochSQL = `
UPDATE shared_projection_intents
SET completed_at = $1,
    projection_epoch = GREATEST(projection_epoch, $3)
WHERE intent_id = ANY($2)
`

// ListStaleEpochRepoDepCandidatesSQL scans completed repo_dependency intents
// whose projection_epoch lags behind $1, skipping acceptance runs that already
// carry a pending row. The literal projection_domain = 'repo_dependency' matches
// partial index shared_projection_intents_repo_dep_epoch_idx under both custom
// and generic PostgreSQL plans.
const ListStaleEpochRepoDepCandidatesSQL = `
SELECT intent.intent_id,
       intent.acceptance_unit_id,
       EXISTS (
           SELECT 1
           FROM shared_projection_acceptance AS a
           JOIN scope_generations AS g
             ON g.generation_id = a.generation_id
            AND g.status = 'active'
           WHERE a.scope_id = intent.scope_id
             AND a.acceptance_unit_id = intent.acceptance_unit_id
             AND a.source_run_id = intent.source_run_id
             AND a.generation_id = intent.generation_id
       ) AS is_active_accepted
FROM shared_projection_intents AS intent
WHERE intent.projection_domain = 'repo_dependency'
  AND intent.completed_at IS NOT NULL
  AND intent.projection_epoch < $1
  AND NOT EXISTS (
      SELECT 1
      FROM shared_projection_intents AS pending
      WHERE pending.scope_id = intent.scope_id
        AND pending.acceptance_unit_id = intent.acceptance_unit_id
        AND pending.source_run_id = intent.source_run_id
        AND pending.projection_domain = 'repo_dependency'
        AND pending.completed_at IS NULL
  )
ORDER BY intent.projection_epoch ASC,
         intent.acceptance_unit_id ASC,
         intent.created_at DESC,
         intent.intent_id DESC
LIMIT $2
`

const lockStaleEpochIntentIDsSQL = `
SELECT intent_id
FROM shared_projection_intents
WHERE intent_id = ANY($1)
ORDER BY intent_id
FOR UPDATE SKIP LOCKED
`

// reopenStaleEpochIntentsSQL clears completed_at and stamps reopened_at (#9320)
// so RepoDependencyProjectionRunner drains the acceptance unit again on its
// next cycle and re-writes its Neo4j edges under the new projection epoch.
const reopenStaleEpochIntentsSQL = `
UPDATE shared_projection_intents
SET completed_at = NULL,
    reopened_at = $2
WHERE intent_id = ANY($1)
  AND completed_at IS NOT NULL
  AND projection_epoch < $3
`

// stampInactiveStaleEpochIntentsSQL advances projection_epoch on completed
// rows whose generation is no longer active/accepted so superseded rows do not
// linger below targetEpoch and repeatedly enter the stale-epoch scan.
const stampInactiveStaleEpochIntentsSQL = `
UPDATE shared_projection_intents
SET projection_epoch = GREATEST(projection_epoch, $2)
WHERE intent_id = ANY($1)
  AND completed_at IS NOT NULL
  AND projection_epoch < $2
`

// MarkIntentsCompletedWithEpoch marks intents as completed and monotonically
// advances their projection_epoch to at least projectionEpoch.
func (s *SharedIntentStore) MarkIntentsCompletedWithEpoch(
	ctx context.Context,
	intentIDs []string,
	completedAt time.Time,
	projectionEpoch int,
) (int64, error) {
	if len(intentIDs) == 0 {
		return 0, nil
	}
	if projectionEpoch <= 0 {
		return s.MarkIntentsCompleted(ctx, intentIDs, completedAt)
	}

	result, err := s.database.ExecContext(ctx, markIntentsCompletedWithEpochSQL, completedAt, intentIDs, projectionEpoch)
	if err != nil {
		return 0, fmt.Errorf("mark shared intents completed at epoch %d: %w", projectionEpoch, err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count completed shared intents at epoch %d: %w", projectionEpoch, err)
	}
	return affected, nil
}

// ReopenStaleEpochIntents reopens at most limit distinct active accepted
// repo_dependency acceptance units whose completed intents lag behind
// targetEpoch, and monotonically advances inactive/superseded rows scanned in
// the same window so steady-state probes return zero rows.
func (s *SharedIntentStore) ReopenStaleEpochIntents(
	ctx context.Context,
	domain string,
	targetEpoch int,
	limit int,
	now time.Time,
) (int, int, error) {
	if domain != repoDependencyProjectionDomain {
		return 0, 0, fmt.Errorf("stale-epoch reopen unsupported for domain %q", domain)
	}
	if targetEpoch <= 0 || limit <= 0 {
		return 0, 0, nil
	}
	beginner, ok := s.database.(db.Beginner)
	if !ok {
		return 0, 0, errors.New("stale-epoch reopen requires db.Beginner")
	}

	scanLimit := max(limit*staleEpochCandidateMultiplier, minStaleEpochCandidateScan)

	tx, err := beginner.Begin(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("begin stale-epoch reopen tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	reopenIDs, inactiveIDs, err := listStaleEpochCandidates(ctx, tx, targetEpoch, limit, scanLimit)
	if err != nil {
		return 0, 0, err
	}
	if len(reopenIDs) == 0 && len(inactiveIDs) == 0 {
		return 0, 0, nil
	}

	reopenedCount, err := lockAndReopenStaleEpochIDs(ctx, tx, reopenIDs, now.UTC(), targetEpoch)
	if err != nil {
		return 0, 0, err
	}
	stampedCount, err := lockAndStampInactiveEpochIDs(ctx, tx, inactiveIDs, targetEpoch)
	if err != nil {
		return 0, 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, fmt.Errorf("commit stale-epoch reopen tx: %w", err)
	}
	committed = true
	return reopenedCount, stampedCount, nil
}

func listStaleEpochCandidates(
	ctx context.Context,
	tx db.ExecQueryer,
	targetEpoch int,
	unitLimit int,
	scanLimit int,
) ([]string, []string, error) {
	rows, err := tx.QueryContext(ctx, ListStaleEpochRepoDepCandidatesSQL, targetEpoch, scanLimit)
	if err != nil {
		return nil, nil, fmt.Errorf("list stale-epoch repo_dependency candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()

	reopenUnits := make(map[string]struct{}, unitLimit)
	reopenIDs := make([]string, 0, unitLimit)
	inactiveByUnit := make(map[string][]string)

	for rows.Next() {
		var (
			intentID         string
			acceptanceUnitID string
			isActiveAccepted bool
		)
		if scanErr := rows.Scan(&intentID, &acceptanceUnitID, &isActiveAccepted); scanErr != nil {
			return nil, nil, fmt.Errorf("scan stale-epoch repo_dependency candidate: %w", scanErr)
		}
		if isActiveAccepted {
			if _, seen := reopenUnits[acceptanceUnitID]; !seen && len(reopenUnits) < unitLimit {
				reopenUnits[acceptanceUnitID] = struct{}{}
				reopenIDs = append(reopenIDs, intentID)
			}
			continue
		}
		inactiveByUnit[acceptanceUnitID] = append(inactiveByUnit[acceptanceUnitID], intentID)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate stale-epoch repo_dependency candidates: %w", err)
	}

	inactiveIDs := make([]string, 0, len(inactiveByUnit))
	for unitID, ids := range inactiveByUnit {
		if _, reopening := reopenUnits[unitID]; reopening {
			continue
		}
		inactiveIDs = append(inactiveIDs, ids...)
	}
	sort.Strings(reopenIDs)
	sort.Strings(inactiveIDs)
	return reopenIDs, inactiveIDs, nil
}

func lockStaleEpochIDs(ctx context.Context, tx db.ExecQueryer, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, lockStaleEpochIntentIDsSQL, ids)
	if err != nil {
		return nil, fmt.Errorf("lock stale-epoch intent ids: %w", err)
	}
	defer func() { _ = rows.Close() }()

	locked := make([]string, 0, len(ids))
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, fmt.Errorf("scan locked stale-epoch intent id: %w", scanErr)
		}
		locked = append(locked, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate locked stale-epoch intent ids: %w", err)
	}
	return locked, nil
}

func lockAndReopenStaleEpochIDs(
	ctx context.Context,
	tx db.ExecQueryer,
	ids []string,
	reopenedAt time.Time,
	targetEpoch int,
) (int, error) {
	locked, err := lockStaleEpochIDs(ctx, tx, ids)
	if err != nil || len(locked) == 0 {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, reopenStaleEpochIntentsSQL, locked, reopenedAt, targetEpoch)
	if err != nil {
		return 0, fmt.Errorf("reopen stale-epoch intents: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count reopened stale-epoch intents: %w", err)
	}
	return int(affected), nil
}

func lockAndStampInactiveEpochIDs(
	ctx context.Context,
	tx db.ExecQueryer,
	ids []string,
	targetEpoch int,
) (int, error) {
	locked, err := lockStaleEpochIDs(ctx, tx, ids)
	if err != nil || len(locked) == 0 {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, stampInactiveStaleEpochIntentsSQL, locked, targetEpoch)
	if err != nil {
		return 0, fmt.Errorf("stamp inactive stale-epoch intents: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count stamped inactive stale-epoch intents: %w", err)
	}
	return int(affected), nil
}
