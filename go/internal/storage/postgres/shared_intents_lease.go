// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const claimPartitionLeaseSQL = `
WITH domain_claim_lock AS (
    SELECT pg_advisory_xact_lock(hashtext('shared_projection_partition_leases'), hashtext($1))
)
INSERT INTO shared_projection_partition_leases (
    projection_domain, partition_id, partition_count,
    lease_owner, lease_expires_at, claimed_at, updated_at
) SELECT $1, $2, $3, $4, clock_timestamp() + ($5::double precision * INTERVAL '1 second'), clock_timestamp(), $6
FROM domain_claim_lock
WHERE NOT EXISTS (
    SELECT 1
    FROM shared_projection_partition_leases
    WHERE projection_domain = $1
      AND partition_count <> $3
      AND lease_owner IS NOT NULL
      AND (lease_expires_at IS NULL OR lease_expires_at > clock_timestamp())
)
ON CONFLICT (projection_domain, partition_id, partition_count) DO UPDATE
SET lease_owner = EXCLUDED.lease_owner,
    lease_expires_at = EXCLUDED.lease_expires_at,
    -- Claim-epoch rule for the retirement barrier (#8659): the same owner
    -- keeps its epoch across heartbeats, every other take starts a fresh
    -- one. A release nulls the owner, so the next claim after a release
    -- (NULL = claimant is never true) always starts fresh even for the
    -- same worker: epochs turn over every worker cycle, which is what
    -- lets the 2b' wait terminate on healthy workers instead of holding
    -- on a pre-barrier epoch forever.
    claimed_at = CASE WHEN shared_projection_partition_leases.lease_owner = EXCLUDED.lease_owner
                      THEN shared_projection_partition_leases.claimed_at
                      ELSE clock_timestamp() END,
    updated_at = EXCLUDED.updated_at
WHERE shared_projection_partition_leases.lease_expires_at IS NULL
   OR shared_projection_partition_leases.lease_expires_at <= clock_timestamp()
   OR shared_projection_partition_leases.lease_owner = $4
RETURNING projection_domain
`

const releasePartitionLeaseSQL = `
UPDATE shared_projection_partition_leases
SET lease_owner = NULL,
    lease_expires_at = NULL,
    updated_at = $5
WHERE projection_domain = $1
  AND partition_id = $2
  AND partition_count = $3
  AND lease_owner = $4
`

// pinLeaseReadCommittedSQL pins the release transaction to READ COMMITTED, so
// the UPDATE takes its snapshot after the domain lock is granted even when the
// server's default isolation is stricter. It must be the first statement.
const pinLeaseReadCommittedSQL = `SET TRANSACTION ISOLATION LEVEL READ COMMITTED`

// boundLeaseReleaseIdleSQL bounds idle-in-transaction time for the release
// transaction only (is_local = true). The release holds the domain lock across
// client round trips; if the client stalls or its network drops mid-release,
// the server ends the session after this bound, which drops the lock, instead
// of blocking every claim in the domain until TCP notices the dead peer. The
// bound is at least every caller's release timeout (the repo-dependency
// runner's 10s, the backstop's 5s), so it never cuts off a live release.
const boundLeaseReleaseIdleSQL = `SELECT set_config('idle_in_transaction_session_timeout', '10s', true)`

// lockPartitionLeaseDomainSQL takes the same domain lock the claim's
// domain_claim_lock CTE takes.
const lockPartitionLeaseDomainSQL = `SELECT pg_advisory_xact_lock(hashtext('shared_projection_partition_leases'), hashtext($1))`

// Query summaries naming the release transaction's domain lock and UPDATE on
// their postgres.exec spans, so lock wait reads apart from the UPDATE (#12508).
// The isolation pin runs first and gets no span.
const (
	partitionLeaseReleaseLockSummary   = "shared_partition_lease_release_lock"
	partitionLeaseReleaseUpdateSummary = "shared_partition_lease_release_update"
)

// errPartitionLeaseReleaseNeedsBeginner reports a ReleasePartitionLease call on
// a store whose handle cannot begin a transaction, such as a store built over a
// db.Transaction. Release never falls back to a lone UPDATE: that UPDATE could
// run before an in-flight claim commits and leave the claim's lease held
// (#12508).
var errPartitionLeaseReleaseNeedsBeginner = errors.New("partition lease release needs a handle that can begin a transaction")

// ClaimPartitionLease attempts to claim a partition lease. Returns true if the
// lease was successfully claimed, false if it is held by another worker.
//
// The expiry is bound as a TTL duration and computed server-side at commit
// (clock_timestamp() + TTL), never client-side at call time: a claim parked
// behind the domain advisory lock must keep its full TTL once granted instead
// of burning it while blocked (#6760). Rival-row liveness is judged with the
// same server clock so a claim blocked past a rival expiry takes the lease
// instead of reporting a stale false negative (#6765).
func (s *SharedIntentStore) ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string, leaseTTL time.Duration) (bool, error) {
	now := time.Now().UTC()

	rows, err := s.database.QueryContext(
		ctx, claimPartitionLeaseSQL,
		domain,
		partitionID,
		partitionCount,
		leaseOwner,
		leaseTTL.Seconds(),
		now,
	)
	if err != nil {
		return false, fmt.Errorf("claim partition lease: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, fmt.Errorf("claim partition lease: %w", err)
		}
		return false, nil
	}

	var projectionDomain string
	if err := rows.Scan(&projectionDomain); err != nil {
		return false, fmt.Errorf("scan lease claim result: %w", err)
	}

	return true, rows.Err()
}

// ReleasePartitionLease releases a partition lease owned by the given worker.
//
// It runs as a transaction that takes the domain claim lock before the UPDATE
// (#12508): a claim holding that lock when the release asks for it commits
// first, and the UPDATE's snapshot starts after that commit. One statement
// cannot do both, because its snapshot would predate the claim's commit. A
// claim already waiting on the lock went first in
// TestReleasePartitionLeaseQueuesBehindBlockedClaimAgainstPostgres, but
// PostgreSQL does not document the grant order among lock waiters, so that
// case is tested, not guaranteed. A claim that asks for the lock only after
// this release holds it can still commit; its lease expires on TTL. Lock order
// matches the claim (domain lock, then lease row).
//
// The store's handle must implement db.Beginner; otherwise release returns
// errPartitionLeaseReleaseNeedsBeginner. The transaction costs five more round
// trips than a lone UPDATE; release runs once per claim, so callers pay it once
// per lease cycle (the backstop: once per shard per pass). Before it takes the
// domain lock it bounds idle-in-transaction time to 10s on the server, so a
// client that stalls mid-release cannot hold the lock past that bound. ctx
// bounds the COMMIT too, because the pgx stdlib driver commits on the context
// Begin received, so the caller returns when the context is cancelled or
// reaches its deadline. There pgx sends a cancel request. A COMMIT cancelled
// while PostgreSQL still runs pre-commit work (deferred triggers and
// constraint checks; this release has none) aborts, and the lease stays held
// until its TTL. Once PostgreSQL starts writing the commit record
// (HOLD_INTERRUPTS in CommitTransaction), it holds the cancel: a COMMIT
// waiting on WAL flush or synchronous replication commits despite it, as does
// one whose cancel never reaches the server. The caller's error does not say
// whether the release committed.
func (s *SharedIntentStore) ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string) error {
	beginner, ok := s.database.(db.Beginner)
	if !ok {
		return fmt.Errorf("release partition lease over %T: %w", s.database, errPartitionLeaseReleaseNeedsBeginner)
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("release partition lease: begin: %w", err)
	}
	// Rollback after a successful Commit is a no-op.
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, pinLeaseReadCommittedSQL); err != nil {
		return fmt.Errorf("release partition lease: pin isolation: %w", err)
	}
	if _, err := tx.ExecContext(ctx, boundLeaseReleaseIdleSQL); err != nil {
		return fmt.Errorf("release partition lease: bound idle transaction: %w", err)
	}
	lockCtx := withTransactionExecSpan(ctx, partitionLeaseReleaseLockSummary)
	if _, err := tx.ExecContext(lockCtx, lockPartitionLeaseDomainSQL, domain); err != nil {
		return fmt.Errorf("release partition lease: lock domain: %w", err)
	}
	if _, err := tx.ExecContext(
		withTransactionExecSpan(ctx, partitionLeaseReleaseUpdateSummary), releasePartitionLeaseSQL,
		domain,
		partitionID,
		partitionCount,
		leaseOwner,
		time.Now().UTC(),
	); err != nil {
		return fmt.Errorf("release partition lease: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("release partition lease: commit: %w", err)
	}
	return nil
}
