// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// leaseGuard is the predicate every post-claim mutation carries: the row
// must still be open, running, and owned by this (owner, epoch). Retirement
// id binds $1, owner $2, epoch $3 in every statement below.
const leaseGuard = `retirement_id = $1 AND readmitted_at IS NULL AND state = 'running'
		AND lease_owner = $2 AND lease_epoch = $3`

const heartbeatSQL = `UPDATE repository_retirements
		SET claim_until = NOW() + make_interval(secs => $4), updated_at = NOW()
		WHERE ` + leaseGuard + `
		RETURNING claim_until`

// Heartbeat extends the lease to now+leaseTTL and returns the new expiry.
// A lost lease reports ErrLeaseLost and extends nothing.
func (s Store) Heartbeat(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, leaseTTL time.Duration) (time.Time, error) {
	if err := validateLease(retirementID, leaseOwner); err != nil {
		return time.Time{}, err
	}
	if leaseTTL <= 0 {
		return time.Time{}, fmt.Errorf("retirement heartbeat: lease TTL must be positive, got %s", leaseTTL)
	}
	rows, err := s.database.QueryContext(ctx, heartbeatSQL, retirementID, leaseOwner, leaseEpoch, leaseTTL.Seconds())
	if err != nil {
		return time.Time{}, fmt.Errorf("retirement heartbeat %s: %w", retirementID, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return time.Time{}, fmt.Errorf("retirement heartbeat %s: %w", retirementID, err)
		}
		return time.Time{}, fmt.Errorf("retirement heartbeat %s: %w", retirementID, ErrLeaseLost)
	}
	var claimUntil time.Time
	if err := rows.Scan(&claimUntil); err != nil {
		return time.Time{}, fmt.Errorf("retirement heartbeat scan %s: %w", retirementID, err)
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, fmt.Errorf("retirement heartbeat rows %s: %w", retirementID, err)
	}
	return claimUntil.UTC(), nil
}

const compareAndSetPlanHashSQL = `UPDATE repository_retirements
		SET plan_hash = $5, updated_at = NOW()
		WHERE ` + leaseGuard + ` AND plan_hash = $4
		RETURNING retirement_id`

const planHashLeaseProbeSQL = `SELECT plan_hash FROM repository_retirements
		WHERE ` + leaseGuard

// CompareAndSetPlanHash stamps newPlanHash when the stored hash equals
// expectedPlanHash and the lease still holds. A stored hash that differs
// reports ErrPlanHashMismatch; a lease that no longer holds reports
// ErrLeaseLost. The distinguishing probe runs only after the CAS matched
// zero rows, so the success path is one statement.
func (s Store) CompareAndSetPlanHash(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, expectedPlanHash, newPlanHash string) error {
	if err := validateLease(retirementID, leaseOwner); err != nil {
		return err
	}
	affected, err := s.execCount(ctx, compareAndSetPlanHashSQL, retirementID, leaseOwner, leaseEpoch, expectedPlanHash, newPlanHash)
	if err != nil {
		return fmt.Errorf("retirement plan hash cas %s: %w", retirementID, err)
	}
	if affected == 1 {
		return nil
	}
	rows, err := s.database.QueryContext(ctx, planHashLeaseProbeSQL, retirementID, leaseOwner, leaseEpoch)
	if err != nil {
		return fmt.Errorf("retirement plan hash probe %s: %w", retirementID, err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		return fmt.Errorf("retirement plan hash cas %s: %w", retirementID, ErrPlanHashMismatch)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("retirement plan hash probe %s: %w", retirementID, err)
	}
	return fmt.Errorf("retirement plan hash cas %s: %w", retirementID, ErrLeaseLost)
}

const parkSQL = `UPDATE repository_retirements
		SET state = $4, blocked_reason = $5, lease_owner = NULL, claim_until = NULL,
		    next_attempt_at = $6, updated_at = NOW()
		WHERE ` + leaseGuard + `
		RETURNING retirement_id`

// Park releases the lease and reschedules the row: state blocked with the
// given reason, or pending when blockedReason is empty. nextAttemptAt is
// when ClaimNext may take the row again. blockedReason must come from the
// tombstone's closed blocked_reason CHECK set; any other value is refused
// by the database and parks nothing.
func (s Store) Park(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, blockedReason string, nextAttemptAt time.Time) error {
	if err := validateLease(retirementID, leaseOwner); err != nil {
		return err
	}
	state := "pending"
	if blockedReason != "" {
		state = "blocked"
	}
	affected, err := s.execCount(ctx, parkSQL, retirementID, leaseOwner, leaseEpoch, state, blockedReason, nextAttemptAt.UTC())
	if err != nil {
		return fmt.Errorf("retirement park %s: %w", retirementID, err)
	}
	if affected != 1 {
		return fmt.Errorf("retirement park %s: %w", retirementID, ErrLeaseLost)
	}
	return nil
}

const failSQL = `UPDATE repository_retirements
		SET state = 'failed', failure_class = $4, failure_details = $5::jsonb,
		    lease_owner = NULL, claim_until = NULL, updated_at = NOW()
		WHERE ` + leaseGuard + `
		RETURNING retirement_id`

// Fail releases the lease and moves the row to failed with the given
// failure class and JSON details (empty details store {}). A same-key
// re-POST resets a failed row back to pending at the mark.
func (s Store) Fail(ctx context.Context, retirementID, leaseOwner string, leaseEpoch int64, failureClass string, failureDetails []byte) error {
	if err := validateLease(retirementID, leaseOwner); err != nil {
		return err
	}
	details := string(failureDetails)
	if strings.TrimSpace(details) == "" {
		details = "{}"
	}
	affected, err := s.execCount(ctx, failSQL, retirementID, leaseOwner, leaseEpoch, failureClass, details)
	if err != nil {
		return fmt.Errorf("retirement fail %s: %w", retirementID, err)
	}
	if affected != 1 {
		return fmt.Errorf("retirement fail %s: %w", retirementID, ErrLeaseLost)
	}
	return nil
}

// validateLease rejects a mutation that names no row or no owner before it
// reaches the database; an empty owner could otherwise match a row whose
// lease_owner was never the caller's.
func validateLease(retirementID, leaseOwner string) error {
	if strings.TrimSpace(retirementID) == "" {
		return fmt.Errorf("retirement lease mutation: empty retirement id")
	}
	if strings.TrimSpace(leaseOwner) == "" {
		return fmt.Errorf("retirement lease mutation: empty lease owner")
	}
	return nil
}

// execCount runs a lease-guarded UPDATE ... RETURNING retirement_id through
// the query seam and counts the returned rows: 1 means the guard held.
func (s Store) execCount(ctx context.Context, query string, args ...any) (int64, error) {
	rows, err := s.database.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	var affected int64
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return 0, fmt.Errorf("scan: %w", err)
		}
		affected++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return affected, nil
}
