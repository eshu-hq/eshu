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

	// StaleEpochReopenCooldown bounds how soon a row that was already reopened
	// (reopened_at stamped) may be reopened again by stale-epoch backfill.
	// During a mixed-fleet rolling upgrade, if a terminating old reducer drains
	// a reopened row without stamping projection_epoch, this cooldown prevents
	// tight-loop flapping until old pods exit while still guaranteeing eventual
	// self-healing to the target epoch.
	StaleEpochReopenCooldown = 10 * time.Minute
)

const markIntentsCompletedWithEpochSQL = `
UPDATE shared_projection_intents
SET completed_at = $1,
    projection_epoch = GREATEST(projection_epoch, $3)
WHERE intent_id = ANY($2)
`

// staleEpochLiveAcceptanceFromSQL selects the acceptance row that still names
// the intent's generation while that scope generation is not terminal (active,
// or pending activation). Its absence is the only shape that lets stale-epoch
// backfill stamp a row as permanently inactive: a superseded or failed
// generation, or an acceptance run that moved on to a newer generation.
const staleEpochLiveAcceptanceFromSQL = `
    FROM shared_projection_acceptance AS a
    JOIN scope_generations AS g
      ON g.generation_id = a.generation_id
     AND g.status IN ('active', 'pending')
    WHERE a.scope_id = intent.scope_id
      AND a.acceptance_unit_id = intent.acceptance_unit_id
      AND a.source_run_id = intent.source_run_id
      AND a.generation_id = intent.generation_id`

// staleEpochRelationshipGateOpenSQL mirrors accepted.GateOnActive: a
// cross-repo source run ("repo_dependency" or "repo_dependency:<scope>")
// carries a relationship generation ID and only holds graph authority once
// relationship_generations.status = 'active'. Code-import and
// package-consumption runs bypass the gate. starts_with avoids LIKE, where
// the '_' in the prefix would be a single-character wildcard.
const staleEpochRelationshipGateOpenSQL = `(
        NOT (intent.source_run_id = 'repo_dependency'
             OR starts_with(intent.source_run_id, 'repo_dependency:'))
        OR EXISTS (
            SELECT 1
            FROM relationship_generations AS rg
            WHERE rg.generation_id = a.generation_id
              AND rg.status = 'active'
        )
    )`

// ListStaleEpochRepoDepCandidatesSQL scans completed repo_dependency intents
// whose projection_epoch lags behind $1, skipping acceptance runs that already
// carry a pending row or were reopened within the rolling-upgrade cooldown
// cutoff ($2). The literal projection_domain = 'repo_dependency' matches
// partial index shared_projection_intents_repo_dep_epoch_idx under both custom
// and generic PostgreSQL plans.
//
// Each row is classified against the runner's production acceptance gate:
// is_active_accepted rows (active scope generation and an open relationship
// gate) are reopen candidates; rows with no live acceptance are stamp
// candidates. Rows whose acceptance is live but not yet authoritative (scope
// generation pending, or a cross-repo relationship generation not active) are
// excluded: reopening them would make the runner defer on absent acceptance
// every poll, and stamping them would skip their re-projection forever once
// they activate.
const ListStaleEpochRepoDepCandidatesSQL = `
SELECT intent.intent_id,
       intent.acceptance_unit_id,
       COALESCE(live.generation_status = 'active' AND live.relationship_gate_open, FALSE) AS is_active_accepted
FROM shared_projection_intents AS intent
LEFT JOIN LATERAL (
    SELECT g.status AS generation_status,
           ` + staleEpochRelationshipGateOpenSQL + ` AS relationship_gate_open` +
	staleEpochLiveAcceptanceFromSQL + `
) AS live ON TRUE
WHERE intent.projection_domain = 'repo_dependency'
  AND intent.completed_at IS NOT NULL
  AND intent.projection_epoch < $1
  AND (intent.reopened_at IS NULL OR intent.reopened_at <= $2)
  AND (live.generation_status IS NULL
       OR (live.generation_status = 'active' AND live.relationship_gate_open))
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
LIMIT $3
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
// The authority predicate is re-evaluated under the row lock (a fresh READ
// COMMITTED snapshot) so a generation superseded after the candidate scan is
// not reopened into an absent-acceptance deferral loop.
const reopenStaleEpochIntentsSQL = `
UPDATE shared_projection_intents AS intent
SET completed_at = NULL,
    reopened_at = $2
WHERE intent.intent_id = ANY($1)
  AND intent.completed_at IS NOT NULL
  AND intent.projection_epoch < $3
  AND (intent.reopened_at IS NULL OR intent.reopened_at <= $4)
  AND EXISTS (
    SELECT 1` + staleEpochLiveAcceptanceFromSQL + `
      AND g.status = 'active'
      AND ` + staleEpochRelationshipGateOpenSQL + `
  )
`

// stampInactiveStaleEpochIntentsSQL advances projection_epoch on completed
// rows whose generation is no longer live/accepted so superseded rows do not
// linger below targetEpoch and repeatedly enter the stale-epoch scan. The
// NOT EXISTS live-acceptance predicate is repeated under the row lock so a row
// that became accepted (or activated) between the candidate scan and this
// UPDATE stays below targetEpoch and is reopened by a later pass instead of
// being silently skipped.
const stampInactiveStaleEpochIntentsSQL = `
UPDATE shared_projection_intents AS intent
SET projection_epoch = GREATEST(intent.projection_epoch, $2)
WHERE intent.intent_id = ANY($1)
  AND intent.completed_at IS NOT NULL
  AND intent.projection_epoch < $2
  AND NOT EXISTS (
    SELECT 1` + staleEpochLiveAcceptanceFromSQL + `
  )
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
// targetEpoch (honoring StaleEpochReopenCooldown so mixed-fleet rolling
// upgrades never flap), and monotonically advances rows with no live
// acceptance (superseded, failed, or moved-on generations) scanned in the
// same window so steady-state probes return zero rows. "Active accepted"
// matches the runner's accepted.GateOnActive authority; rows still awaiting
// scope or relationship generation activation are left untouched until they
// activate. The one-row-per-unit bound holds per call (per transaction), not
// across overlapping calls; the runner invokes it only from the partition-0
// lease holder and drains every pending row of a unit together.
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

	nowUTC := now.UTC()
	cooldownCutoff := nowUTC.Add(-StaleEpochReopenCooldown)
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

	reopenIDs, inactiveIDs, err := listStaleEpochCandidates(ctx, tx, targetEpoch, cooldownCutoff, limit, scanLimit)
	if err != nil {
		return 0, 0, err
	}
	if len(reopenIDs) == 0 && len(inactiveIDs) == 0 {
		return 0, 0, nil
	}

	// Lock all target intent IDs in one globally sorted FOR UPDATE SKIP LOCKED
	// statement so reopen and inactive-stamp sets never take out-of-order row locks.
	allIDs := make([]string, 0, len(reopenIDs)+len(inactiveIDs))
	allIDs = append(allIDs, reopenIDs...)
	allIDs = append(allIDs, inactiveIDs...)
	sort.Strings(allIDs)

	lockedSet, err := lockStaleEpochIDSet(ctx, tx, allIDs)
	if err != nil {
		return 0, 0, err
	}
	lockedReopen := filterLockedIDs(reopenIDs, lockedSet)
	lockedInactive := filterLockedIDs(inactiveIDs, lockedSet)

	reopenedCount, err := reopenLockedStaleEpochIDs(ctx, tx, lockedReopen, nowUTC, targetEpoch, cooldownCutoff)
	if err != nil {
		return 0, 0, err
	}
	stampedCount, err := stampLockedInactiveEpochIDs(ctx, tx, lockedInactive, targetEpoch)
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
	cooldownCutoff time.Time,
	unitLimit int,
	scanLimit int,
) ([]string, []string, error) {
	rows, err := tx.QueryContext(ctx, ListStaleEpochRepoDepCandidatesSQL, targetEpoch, cooldownCutoff, scanLimit)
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

func lockStaleEpochIDSet(ctx context.Context, tx db.ExecQueryer, ids []string) (map[string]struct{}, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, lockStaleEpochIntentIDsSQL, ids)
	if err != nil {
		return nil, fmt.Errorf("lock stale-epoch intent ids: %w", err)
	}
	defer func() { _ = rows.Close() }()

	locked := make(map[string]struct{}, len(ids))
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, fmt.Errorf("scan locked stale-epoch intent id: %w", scanErr)
		}
		locked[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate locked stale-epoch intent ids: %w", err)
	}
	return locked, nil
}

func filterLockedIDs(ids []string, locked map[string]struct{}) []string {
	if len(ids) == 0 || len(locked) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, ok := locked[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

func reopenLockedStaleEpochIDs(
	ctx context.Context,
	tx db.ExecQueryer,
	locked []string,
	reopenedAt time.Time,
	targetEpoch int,
	cooldownCutoff time.Time,
) (int, error) {
	if len(locked) == 0 {
		return 0, nil
	}
	res, err := tx.ExecContext(ctx, reopenStaleEpochIntentsSQL, locked, reopenedAt, targetEpoch, cooldownCutoff)
	if err != nil {
		return 0, fmt.Errorf("reopen stale-epoch intents: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count reopened stale-epoch intents: %w", err)
	}
	return int(affected), nil
}

func stampLockedInactiveEpochIDs(
	ctx context.Context,
	tx db.ExecQueryer,
	locked []string,
	targetEpoch int,
) (int, error) {
	if len(locked) == 0 {
		return 0, nil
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
