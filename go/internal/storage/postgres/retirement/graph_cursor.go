// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"context"
	"fmt"
	"strings"
)

// ParameterRetractSkippedKey is the rows_deleted count key the graph
// stage stamps (delta 1) when G5p is skipped for a shared or missing
// repository root, so the 2z census after a crash or takeover skips the
// parameter_residue arm for the same reason. It is a flag carried in the
// count map, not a deleted-row count.
const ParameterRetractSkippedKey = "parameter_retract_skipped"

const advanceGraphCursorSQL = `UPDATE repository_retirements
		SET graph_step_cursor = $5, updated_at = NOW()
		WHERE ` + leaseGuard + ` AND phase = $4 AND graph_step_cursor < $5
		RETURNING retirement_id`

const advanceGraphCursorCountedSQL = `UPDATE repository_retirements
		SET graph_step_cursor = $5,
		    rows_deleted = jsonb_set(
		        COALESCE(rows_deleted, '{}'::jsonb), ARRAY[$6],
		        to_jsonb(COALESCE((rows_deleted->>$6)::bigint, 0) + $7), true),
		    updated_at = NOW()
		WHERE ` + leaseGuard + ` AND phase = $4 AND graph_step_cursor < $5
		RETURNING retirement_id`

// AdvanceGraphCursor durably records one completed graph-retract step:
// graph_step_cursor moves to nextCursor while the caller's lease holds,
// the row is still at expectedPhase, and the stored cursor is behind
// nextCursor, so a stale owner can never rewind another owner's progress
// and a lost-acknowledgement retry (which re-claims with the newer
// cursor and skips the step) never needs to advance the same value
// twice. A non-zero countDelta merges into rows_deleted under countKey
// in the same statement, so a committed step's delete counts are never
// lost to a crash between the graph commit and the cursor write; the
// graph stage passes bounded step names (and ParameterRetractSkippedKey)
// as countKey. A stored phase or cursor that already moved past the
// caller reports ErrPhaseMismatch; a lease that no longer holds reports
// ErrLeaseLost. The distinguishing probe runs only after the advance
// matched zero rows, so the success path is one statement.
func (s Store) AdvanceGraphCursor(
	ctx context.Context,
	retirementID, leaseOwner string,
	leaseEpoch int64,
	expectedPhase string,
	nextCursor int,
	countKey string,
	countDelta int64,
) error {
	if err := validateLease(retirementID, leaseOwner); err != nil {
		return err
	}
	if strings.TrimSpace(expectedPhase) == "" {
		return fmt.Errorf("retirement advance graph cursor %s: empty expected phase", retirementID)
	}
	if nextCursor < 0 {
		return fmt.Errorf("retirement advance graph cursor %s: negative cursor %d", retirementID, nextCursor)
	}
	if countDelta < 0 {
		return fmt.Errorf("retirement advance graph cursor %s: negative count delta %d", retirementID, countDelta)
	}
	if countDelta > 0 && strings.TrimSpace(countKey) == "" {
		return fmt.Errorf("retirement advance graph cursor %s: count delta %d without a count key", retirementID, countDelta)
	}
	query := advanceGraphCursorSQL
	args := []any{retirementID, leaseOwner, leaseEpoch, expectedPhase, nextCursor}
	if countDelta > 0 {
		query = advanceGraphCursorCountedSQL
		args = append(args, countKey, countDelta)
	}
	affected, err := s.execCount(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("retirement advance graph cursor %s: %w", retirementID, err)
	}
	if affected == 1 {
		return nil
	}
	rows, err := s.database.QueryContext(ctx, phaseLeaseProbeSQL, retirementID, leaseOwner, leaseEpoch)
	if err != nil {
		return fmt.Errorf("retirement advance graph cursor probe %s: %w", retirementID, err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		return fmt.Errorf("retirement advance graph cursor %s at phase %q to cursor %d: %w",
			retirementID, expectedPhase, nextCursor, ErrPhaseMismatch)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("retirement advance graph cursor probe %s: %w", retirementID, err)
	}
	return fmt.Errorf("retirement advance graph cursor %s: %w", retirementID, ErrLeaseLost)
}
