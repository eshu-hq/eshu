// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement //nolint:dirgate // pre-existing claim-store front door; the sibling store/ leaf is the single-transaction retirement store (#13538)

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ErrLeaseLost reports a lease-guarded mutation whose (lease_owner,
// lease_epoch) no longer owns the row: the lease expired and another
// claimer took over, the row left the running state, or it was readmitted.
// The mutation wrote nothing.
var ErrLeaseLost = errors.New("repository retirement lease lost")

// ErrPlanHashMismatch reports a plan-hash compare-and-set whose expected
// hash does not match the stored one while the caller's lease still holds.
// The caller must fail closed rather than resume under a different plan.
var ErrPlanHashMismatch = errors.New("repository retirement plan hash mismatch")

// ErrPhaseMismatch reports a phase advance whose expected phase does not
// match the stored one while the caller's lease still holds: the row
// already moved past (or never reached) the caller's phase.
var ErrPhaseMismatch = errors.New("repository retirement phase mismatch")

// ClaimedRetirement is one claimed tombstone row: the lease the claim
// issued plus the durable resume state the runner's stages key on.
type ClaimedRetirement struct {
	// RetirementID is the tombstone key.
	RetirementID string
	// RepoID is the retired repository identity (scope partition key).
	RepoID string
	// ScopeID is the retired default-branch scope.
	ScopeID string
	// State is the post-claim state, always "running".
	State string
	// Phase is the durable retirement phase the claim resumed at.
	Phase string
	// IntentBarrierAt is the 2b intent-delete barrier stamp; zero until
	// the barrier stage stamps it for the first time.
	IntentBarrierAt time.Time
	// GraphStepCursor is the durable graph-retraction step cursor.
	GraphStepCursor int
	// LeaseOwner is the owner the claim issued the lease to.
	LeaseOwner string
	// LeaseEpoch is the fencing token every later mutation must present.
	LeaseEpoch int64
	// ClaimUntil is the lease expiry the claim (or last heartbeat) set.
	ClaimUntil time.Time
	// AttemptCount is the post-claim attempt count.
	AttemptCount int
	// FencedAt is when the phase-1 fence committed this tombstone.
	FencedAt time.Time
	// TakeoverAt is when a claim last took over an expired running lease;
	// zero when no takeover has happened.
	TakeoverAt time.Time
	// TookOver reports whether this claim took over an expired running
	// lease (the row's previous state was running).
	TookOver bool
	// PlanHash is the stored plan identity, empty until first stamped.
	PlanHash string
	// GraphRepoRoot is the captured repository root, empty when the fence
	// captured none.
	GraphRepoRoot string
	// GraphScopeIDs are the captured scope ids the graph phase keys on.
	GraphScopeIDs []string
	// RowsDeleted is the durable per-table/step delete-count ledger
	// (rows_deleted JSON): the barrier bumps its intent-table keys, the
	// graph stage its step keys, and ParameterRetractSkippedKey flags a
	// skipped G5p so the census can skip the same arm after a resume.
	RowsDeleted map[string]int64
	// NextAttemptAt is the stored due time the claim selected on.
	NextAttemptAt time.Time
	// RequestedAt is when the operator requested the retirement.
	RequestedAt time.Time
}

// Store owns the repository_retirements claim statements for the runner,
// plus the S2 chunked shared-intent delete, through the narrow
// db.ExecQueryer seam.
type Store struct {
	database db.ExecQueryer
}

// NewStore binds the claim store to the database.
func NewStore(database db.ExecQueryer) Store {
	return Store{database: database}
}

// claimNextSQL selects one due open fenced row under FOR UPDATE SKIP LOCKED
// and updates it in the same statement, so concurrent claimers take
// disjoint rows. Column references in the SET list read the pre-update row,
// so takeover_at keys on the state the CTE locked.
const claimNextSQL = `WITH due AS (
		SELECT retirement_id, state AS prev_state
		FROM repository_retirements
		WHERE readmitted_at IS NULL AND fenced_at IS NOT NULL
		  AND state IN ('pending', 'running', 'blocked', 'repairing_graph')
		  AND ((state IN ('pending', 'blocked', 'repairing_graph') AND next_attempt_at <= NOW())
		    OR (state = 'running' AND (claim_until IS NULL OR claim_until <= NOW())))
		ORDER BY next_attempt_at ASC, requested_at ASC, retirement_id ASC
		FOR UPDATE SKIP LOCKED
		LIMIT 1
	)
	UPDATE repository_retirements AS r
	SET state = 'running',
	    lease_owner = $1,
	    lease_epoch = r.lease_epoch + 1,
	    claim_until = NOW() + make_interval(secs => $2),
	    attempt_count = r.attempt_count + 1,
	    takeover_at = CASE WHEN d.prev_state = 'running' THEN NOW() ELSE r.takeover_at END,
	    blocked_reason = '',
	    updated_at = NOW()
	FROM due AS d
	WHERE r.retirement_id = d.retirement_id
	RETURNING r.retirement_id, r.repo_id, r.scope_id, r.state, r.phase,
	    r.graph_step_cursor, r.lease_owner, r.lease_epoch, r.claim_until,
	    r.attempt_count, r.fenced_at, r.takeover_at, r.plan_hash,
	    r.graph_repo_root, r.graph_scope_ids::text, r.next_attempt_at,
	    r.requested_at, (d.prev_state = 'running'), r.intent_barrier_at,
	    r.rows_deleted::text`

// ClaimNext claims one due open fenced tombstone for leaseOwner until
// now+leaseTTL, or returns nil when none is due. Taking over an expired
// running lease increments lease_epoch past the stale owner's token, so
// every stale-owner mutation afterwards reports ErrLeaseLost.
func (s Store) ClaimNext(ctx context.Context, leaseOwner string, leaseTTL time.Duration) (*ClaimedRetirement, error) {
	if strings.TrimSpace(leaseOwner) == "" {
		return nil, fmt.Errorf("retirement claim: empty lease owner")
	}
	if leaseTTL <= 0 {
		return nil, fmt.Errorf("retirement claim: lease TTL must be positive, got %s", leaseTTL)
	}
	rows, err := s.database.QueryContext(ctx, claimNextSQL, leaseOwner, leaseTTL.Seconds())
	if err != nil {
		return nil, fmt.Errorf("retirement claim: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("retirement claim: %w", err)
		}
		return nil, nil
	}
	rec, err := scanClaimed(rows)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("retirement claim rows: %w", err)
	}
	return rec, nil
}

// scanClaimed scans one claimNextSQL result row.
func scanClaimed(rows db.Rows) (*ClaimedRetirement, error) {
	var rec ClaimedRetirement
	var leaseOwner, graphRoot sql.NullString
	var fencedAt, takeoverAt, intentBarrierAt sql.NullTime
	var scopeIDs, rowsDeleted string
	if err := rows.Scan(
		&rec.RetirementID, &rec.RepoID, &rec.ScopeID, &rec.State, &rec.Phase,
		&rec.GraphStepCursor, &leaseOwner, &rec.LeaseEpoch, &rec.ClaimUntil,
		&rec.AttemptCount, &fencedAt, &takeoverAt, &rec.PlanHash,
		&graphRoot, &scopeIDs, &rec.NextAttemptAt, &rec.RequestedAt, &rec.TookOver,
		&intentBarrierAt, &rowsDeleted,
	); err != nil {
		return nil, fmt.Errorf("retirement claim scan: %w", err)
	}
	rec.LeaseOwner = leaseOwner.String
	rec.GraphRepoRoot = graphRoot.String
	if fencedAt.Valid {
		rec.FencedAt = fencedAt.Time.UTC()
	}
	if takeoverAt.Valid {
		rec.TakeoverAt = takeoverAt.Time.UTC()
	}
	if intentBarrierAt.Valid {
		rec.IntentBarrierAt = intentBarrierAt.Time.UTC()
	}
	rec.ClaimUntil = rec.ClaimUntil.UTC()
	rec.NextAttemptAt = rec.NextAttemptAt.UTC()
	rec.RequestedAt = rec.RequestedAt.UTC()
	if scopeIDs != "" {
		if err := json.Unmarshal([]byte(scopeIDs), &rec.GraphScopeIDs); err != nil {
			return nil, fmt.Errorf("retirement claim graph scope ids: %w", err)
		}
	}
	if rowsDeleted != "" {
		if err := json.Unmarshal([]byte(rowsDeleted), &rec.RowsDeleted); err != nil {
			return nil, fmt.Errorf("retirement claim rows deleted: %w", err)
		}
	}
	return &rec, nil
}
