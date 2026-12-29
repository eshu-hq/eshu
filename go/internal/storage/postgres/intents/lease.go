// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// claimPartitionLeaseSQL is the claim's upsert. It runs in the claim batch
// after lockPartitionLeaseDomainSQL is granted, never in the same statement as
// the lock: the NOT EXISTS partition_count fence is an uncorrelated subquery
// that PostgreSQL evaluates once, against the statement's snapshot, so a lock
// taken inside this statement would leave the fence reading a snapshot from
// before the lock wait. That missed leases the previous lock holder committed
// under a different partition_count, and two counts could both win (#12568).
// The ON CONFLICT arbiter sees the latest row versions, but it only conflicts
// on the same partition.
const claimPartitionLeaseSQL = `
INSERT INTO shared_projection_partition_leases (
    projection_domain, partition_id, partition_count,
    lease_owner, lease_expires_at, claimed_at, updated_at
) SELECT $1, $2, $3, $4, clock_timestamp() + ($5::double precision * INTERVAL '1 second'), clock_timestamp(), $6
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

// LockPartitionLeaseDomainSQL exposes lockPartitionLeaseDomainSQL for
// sibling-package lease tests that assert lock-then-upsert batch ordering.
const LockPartitionLeaseDomainSQL = lockPartitionLeaseDomainSQL

// lockPartitionLeaseDomainSQL takes the domain lock that orders every claim
// and release in one projection domain; both take it before they touch a lease
// row. It returns the seconds from transaction start (the batch's BEGIN) until
// the lock was granted. The lock runs in a materialized CTE so the wait is
// read only after the grant.
const lockPartitionLeaseDomainSQL = `
WITH domain_lock AS MATERIALIZED (
    SELECT pg_advisory_xact_lock(hashtext('shared_projection_partition_leases'), hashtext($1))
)
SELECT EXTRACT(EPOCH FROM clock_timestamp() - transaction_timestamp())::double precision
FROM domain_lock
`

// Query summaries naming the claim and release batches on their postgres.exec
// spans (#12508, #12568). Each span carries the batch's server-measured lock
// wait, so lock wait reads apart from the batch's total time.
const (
	// PartitionLeaseClaimSummary is the span summary for partition lease claim batches.
	PartitionLeaseClaimSummary = "shared_partition_lease_claim"
	// PartitionLeaseReleaseSummary is the span summary for partition lease release batches.
	PartitionLeaseReleaseSummary = "shared_partition_lease_release"

	partitionLeaseClaimSummary   = PartitionLeaseClaimSummary
	partitionLeaseReleaseSummary = PartitionLeaseReleaseSummary
)

// ClaimPartitionLease attempts to claim a partition lease. Returns true if the
// lease was successfully claimed, false if it is held by another worker or a
// live lease in the domain holds a different partition_count.
//
// The claim is one READ COMMITTED transaction sent as one locked write batch
// (db.LockedWriteBatcher): BEGIN, the domain lock, the upsert, and COMMIT go
// to the server in one flush. The lock and the upsert are separate statements,
// so the upsert's partition_count fence reads a snapshot taken after the lock
// is granted and sees every lease the previous lock holder committed (#12568).
// No client round trip falls inside the lock: the domain lock is held only
// while the server runs the upsert and the commit. Lock order is the
// release's: domain lock, then lease row. The store's handle must implement
// db.LockedWriteBatcher (SQLDB and InstrumentedDB do); otherwise the claim
// returns db.ErrLockedWriteBatchUnsupported and runs no statement.
//
// claimed is true only when the upsert wrote the lease row and the batch
// committed; on any error claimed is false and the cause is wrapped. A commit
// whose outcome is lost (the connection drops after COMMIT is sent) can still
// have granted the lease; callers treat the error as not claimed, and the
// lease expires on TTL unless the caller releases it.
//
// The expiry is bound as a TTL duration and computed server-side at commit
// (clock_timestamp() + TTL), never client-side at call time: a claim parked
// behind the domain advisory lock must keep its full TTL once granted instead
// of burning it while blocked (#6760). Rival-row liveness is judged with the
// same server clock so a claim blocked past a rival expiry takes the lease
// instead of reporting a stale false negative (#6765).
func (s *SharedIntentStore) ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string, leaseTTL time.Duration) (bool, error) {
	result, err := s.execPartitionLeaseBatch(ctx, "claim", db.LockedWriteBatch{
		Summary:  partitionLeaseClaimSummary,
		LockSQL:  lockPartitionLeaseDomainSQL,
		LockArgs: []any{domain},
		WriteSQL: claimPartitionLeaseSQL,
		WriteArgs: []any{
			domain,
			partitionID,
			partitionCount,
			leaseOwner,
			leaseTTL.Seconds(),
			time.Now().UTC(),
		},
	})
	if err != nil {
		return false, err
	}
	return result.RowsAffected == 1, nil
}

// ReleasePartitionLease releases a partition lease owned by the given worker.
//
// The release is one READ COMMITTED transaction sent as one locked write
// batch, like the claim: BEGIN, the domain lock, the UPDATE, and COMMIT in one
// flush (#12508). A claim holding the lock when the release asks for it
// commits first, and the UPDATE's snapshot starts after that commit. One
// statement cannot do both, because its snapshot would predate the claim's
// commit. A claim already waiting on the lock went first in
// TestReleasePartitionLeaseQueuesBehindBlockedClaimAgainstPostgres, but
// PostgreSQL does not document the grant order among lock waiters, so that
// case is tested, not guaranteed. A claim that asks for the lock only after
// this release holds it can still commit; its lease expires on TTL. The
// store's handle must implement db.LockedWriteBatcher; otherwise release
// returns db.ErrLockedWriteBatchUnsupported and runs no statement.
//
// ctx bounds the whole batch, COMMIT included, so the caller returns when the
// context is cancelled or reaches its deadline. There pgx closes the
// connection and sends a cancel request. A COMMIT cancelled while PostgreSQL
// still runs pre-commit work (deferred triggers and constraint checks; this
// release has none) aborts, and the lease stays held until its TTL. Once
// PostgreSQL starts writing the commit record (HOLD_INTERRUPTS in
// CommitTransaction), it holds the cancel: a COMMIT waiting on WAL flush or
// synchronous replication commits despite it, as does one whose cancel never
// reaches the server. The caller's error does not say whether the release
// committed.
func (s *SharedIntentStore) ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, leaseOwner string) error {
	_, err := s.execPartitionLeaseBatch(ctx, "release", db.LockedWriteBatch{
		Summary:  partitionLeaseReleaseSummary,
		LockSQL:  lockPartitionLeaseDomainSQL,
		LockArgs: []any{domain},
		WriteSQL: releasePartitionLeaseSQL,
		WriteArgs: []any{
			domain,
			partitionID,
			partitionCount,
			leaseOwner,
			time.Now().UTC(),
		},
	})
	return err
}

// execPartitionLeaseBatch sends a claim or release batch through the store's
// handle, which must implement db.LockedWriteBatcher. There is no fallback to
// a single statement (whose partition_count fence or release UPDATE would read
// a snapshot from before the lock wait) or to separate round trips (which
// would hold the domain lock across them).
func (s *SharedIntentStore) execPartitionLeaseBatch(ctx context.Context, op string, batch db.LockedWriteBatch) (db.LockedWriteResult, error) {
	batcher, ok := s.database.(db.LockedWriteBatcher)
	if !ok {
		return db.LockedWriteResult{}, fmt.Errorf("%s partition lease over %T: %w", op, s.database, db.ErrLockedWriteBatchUnsupported)
	}
	result, err := batcher.ExecLockedWriteBatch(ctx, batch)
	if err != nil {
		return result, fmt.Errorf("%s partition lease: %w", op, err)
	}
	return result, nil
}
