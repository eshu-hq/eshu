// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// DefaultPurgeTxTimeout bounds one claimed purge transaction (#10822
// S4). The runner also caps it by the live lease deadline, so the
// transaction can never outlive the lease that fences it.
const DefaultPurgeTxTimeout = 2 * time.Minute

const (
	// purgeClaimedTombstoneSQL locks the runner-claimed tombstone for
	// the lease-guarded purge (#10822 S4). The guard is the full lease:
	// open, running at purge, owned by ($2, $3), and unexpired, so a
	// stale owner never takes the row lock ahead of its new owner. The
	// rows_deleted ledger rides along under the FOR UPDATE lock so the
	// finalize merge adds to exactly the counts prior stages committed.
	purgeClaimedTombstoneSQL = `SELECT retirement_id, repo_id, rows_deleted::text
		FROM repository_retirements
		WHERE retirement_id = $1 AND readmitted_at IS NULL AND state = 'running'
		  AND phase = 'purge' AND lease_owner = $2 AND lease_epoch = $3
		  AND claim_until > clock_timestamp()
		FOR UPDATE`

	// purgeClaimedProbeSQL classifies a claimed-purge claim that
	// matched no row, like AdvancePhase's probe: it reports the stored
	// state/phase and whether the caller's lease still holds, so the
	// caller can tell an already-complete row (idempotent) from a phase
	// mismatch under a live lease and from a lost lease.
	purgeClaimedProbeSQL = `SELECT state, phase,
			(state = 'running' AND lease_owner = $2 AND lease_epoch = $3
			 AND claim_until > clock_timestamp())
		FROM repository_retirements
		WHERE retirement_id = $1 AND readmitted_at IS NULL`

	// PurgeFinalizeTombstoneSQL completes the runner-claimed tombstone
	// in the purge transaction (#10822 S4): complete/done, the lease and
	// any blocked/failure residue cleared, and the additively merged
	// ledger ($4, computed in Go under the tombstone row lock so prior
	// stage counts can never be overwritten by a purge recount of zero).
	// The full lease guard makes a lost lease affect zero rows.
	PurgeFinalizeTombstoneSQL = `UPDATE repository_retirements
		SET state = 'complete', phase = 'done', retired_at = clock_timestamp(),
			rows_deleted = $4::jsonb, lease_owner = NULL, claim_until = NULL,
			blocked_reason = '', failure_class = '', failure_details = '{}'::jsonb,
			updated_at = clock_timestamp()
		WHERE retirement_id = $1 AND readmitted_at IS NULL AND state = 'running'
		  AND phase = 'purge' AND lease_owner = $2 AND lease_epoch = $3
		  AND claim_until > clock_timestamp()`
)

// ClaimedPurgeClaim is the lease-locked tombstone a claimed purge owns:
// the repository its scopes partition under and the ledger prior stages
// committed, read under the row lock the finalize merge builds on.
type ClaimedPurgeClaim struct {
	RepoID      string
	RowsDeleted map[string]int64
}

// ClaimedPurgeProbeResult reports an idempotent already-complete probe
// when the lease-guarded claim matched no row because a prior attempt
// had already finalized complete/done.
type ClaimedPurgeProbeResult struct {
	Completed       bool
	AlreadyComplete bool
}

// ClaimPurgeTombstone locks the tombstone under the full lease guard
// (open, running at phase purge, owned by leaseOwner/leaseEpoch, and
// unexpired), or returns nil when the guard matches no row
// (ProbeClaimedPurge then classifies why).
func ClaimPurgeTombstone(
	ctx context.Context,
	tx db.Transaction,
	retirementID, leaseOwner string,
	leaseEpoch int64,
) (*ClaimedPurgeClaim, error) {
	rows, err := tx.QueryContext(ctx, purgeClaimedTombstoneSQL, retirementID, leaseOwner, leaseEpoch)
	if err != nil {
		return nil, fmt.Errorf("retirement claimed purge claim tombstone: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("retirement claimed purge claim tombstone: %w", err)
		}
		return nil, nil
	}
	var scannedID, repoID, ledgerJSON string
	if err := rows.Scan(&scannedID, &repoID, &ledgerJSON); err != nil {
		return nil, fmt.Errorf("retirement claimed purge claim scan: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("retirement claimed purge claim rows: %w", err)
	}
	claim := &ClaimedPurgeClaim{RepoID: repoID}
	if strings.TrimSpace(ledgerJSON) != "" {
		if err := json.Unmarshal([]byte(ledgerJSON), &claim.RowsDeleted); err != nil {
			return nil, fmt.Errorf("retirement claimed purge ledger %s: %w", retirementID, err)
		}
	}
	return claim, nil
}

// ProbeClaimedPurge classifies a claimed purge whose lease-guarded
// claim matched no row, matching AdvancePhase: an already complete/done
// row is an idempotent completion, a row the caller's lease still holds
// is ErrPhaseMismatch, and anything else is ErrLeaseLost so the purge
// never touches a row it does not own.
func ProbeClaimedPurge(
	ctx context.Context,
	tx db.Transaction,
	retirementID, leaseOwner string,
	leaseEpoch int64,
) (ClaimedPurgeProbeResult, error) {
	rows, err := tx.QueryContext(ctx, purgeClaimedProbeSQL, retirementID, leaseOwner, leaseEpoch)
	if err != nil {
		return ClaimedPurgeProbeResult{}, fmt.Errorf("retirement claimed purge probe %s: %w", retirementID, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return ClaimedPurgeProbeResult{}, fmt.Errorf("retirement claimed purge probe %s: %w", retirementID, err)
		}
		return ClaimedPurgeProbeResult{}, fmt.Errorf("retirement claimed purge %s: %w", retirementID, ErrLeaseLost)
	}
	var state, phase string
	var leaseHeld bool
	if err := rows.Scan(&state, &phase, &leaseHeld); err != nil {
		return ClaimedPurgeProbeResult{}, fmt.Errorf("retirement claimed purge probe scan %s: %w", retirementID, err)
	}
	if err := rows.Err(); err != nil {
		return ClaimedPurgeProbeResult{}, fmt.Errorf("retirement claimed purge probe rows %s: %w", retirementID, err)
	}
	if state == "complete" && phase == "done" {
		return ClaimedPurgeProbeResult{Completed: true, AlreadyComplete: true}, nil
	}
	if leaseHeld {
		return ClaimedPurgeProbeResult{}, fmt.Errorf("retirement claimed purge %s at phase %q, want purge: %w",
			retirementID, phase, ErrPhaseMismatch)
	}
	return ClaimedPurgeProbeResult{}, fmt.Errorf("retirement claimed purge %s: %w", retirementID, ErrLeaseLost)
}

// MergeLedgerAdditive adds the purge counts over the prior stages'
// ledger without mutating either input: every prior key survives, and a
// key both sides carry sums, so the barrier's shared-intent totals can
// never be overwritten by the purge recounting the empty table as zero.
func MergeLedgerAdditive(prior, purge map[string]int64) map[string]int64 {
	merged := make(map[string]int64)
	for table, count := range prior {
		merged[table] = count
	}
	for table, count := range purge {
		merged[table] += count
	}
	return merged
}

// FinalizeClaimedTombstone completes the tombstone under the full lease
// guard. Zero affected rows means the lease was lost after the claim
// (the guard re-checks claim_until), and the caller rolls back the
// purge transaction.
func FinalizeClaimedTombstone(
	ctx context.Context,
	tx db.Transaction,
	retirementID, leaseOwner string,
	leaseEpoch int64,
	merged map[string]int64,
) error {
	ledgerJSON, err := json.Marshal(merged)
	if err != nil {
		return fmt.Errorf("retirement claimed purge ledger: %w", err)
	}
	result, err := tx.ExecContext(ctx, PurgeFinalizeTombstoneSQL,
		retirementID, leaseOwner, leaseEpoch, string(ledgerJSON))
	if err != nil {
		return fmt.Errorf("retirement claimed purge finalize tombstone: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("retirement claimed purge finalize rows: %w", err)
	}
	if affected != 1 {
		return fmt.Errorf("retirement claimed purge %s: %w", retirementID, ErrLeaseLost)
	}
	return nil
}

// ResolvePurgeTxTimeout resolves the purge transaction deadline:
// requested when positive (else DefaultPurgeTxTimeout), capped by the
// remaining lease window when claimUntil is non-zero. An already-expired
// lease reports ErrLeaseLost before opening a transaction.
func ResolvePurgeTxTimeout(
	retirementID string,
	requested time.Duration,
	claimUntil, now time.Time,
) (time.Duration, error) {
	timeout := requested
	if timeout <= 0 {
		timeout = DefaultPurgeTxTimeout
	}
	if !claimUntil.IsZero() {
		remaining := claimUntil.Sub(now)
		if remaining <= 0 {
			return 0, fmt.Errorf("retirement claimed purge %s: lease expired at %s: %w",
				retirementID, claimUntil.Format(time.RFC3339), ErrLeaseLost)
		}
		timeout = min(timeout, remaining)
	}
	return timeout, nil
}

// ResolvePurgeMaxGenerations validates the single-transaction generation
// bound: negative is refused, zero selects defaultMax, and positive uses
// requested.
func ResolvePurgeMaxGenerations(retirementID string, requested, defaultMax int) (int, error) {
	if requested < 0 {
		return 0, fmt.Errorf("retirement claimed purge %s: negative generation bound %d", retirementID, requested)
	}
	if requested == 0 {
		return defaultMax, nil
	}
	return requested, nil
}
