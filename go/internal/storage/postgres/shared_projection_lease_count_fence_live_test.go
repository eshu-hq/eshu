// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestClaimPartitionLeaseCountFenceAfterDomainLockAgainstPostgres is the live
// proof for #12568. Two claims for one domain queue on the domain advisory
// lock; when the lock is released they run one after the other. A claim's
// partition_count check must read the leases committed while it waited, so a
// queued claim with a different count than the claim granted before it is
// refused, and a queued claim with the same count is granted. A claim whose
// count check reads a snapshot taken before the lock wait grants both counts.
// It reads the postgres-scheduled claim group's DSN, so the scheduled storage
// leg runs it rather than skipping it.
func TestClaimPartitionLeaseCountFenceAfterDomainLockAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN to run the partition-count fence proof")
	}

	for _, tc := range []struct {
		name string
		// countB is claim B's partition_count; claim A always uses 4.
		countB int
		// releasedRows seeds released lease rows for both claims, so each
		// claim takes the ON CONFLICT update path instead of inserting.
		releasedRows bool
		// defaultIsolation raises the sessions' default isolation. The
		// claim must still read committed, or its count check reads a
		// snapshot older than the other claim's commit.
		defaultIsolation string
	}{
		{name: "different counts insert", countB: 8},
		{name: "different counts retake released rows", countB: 8, releasedRows: true},
		{name: "different counts insert under repeatable read default", countB: 8, defaultIsolation: "repeatable read"},
		{
			name:             "different counts retake released rows under repeatable read default",
			countB:           8,
			releasedRows:     true,
			defaultIsolation: "repeatable read",
		},
		{name: "same count insert", countB: 4},
		{name: "same count retake released rows under repeatable read default", countB: 4, releasedRows: true, defaultIsolation: "repeatable read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			database, _ := openReleaseQueueProofDB(ctx, t, dsn, tc.defaultIsolation)

			const domain = "count-fence-proof-domain"
			const countA = 4
			if tc.releasedRows {
				if _, err := database.ExecContext(ctx, `INSERT INTO shared_projection_partition_leases (
					projection_domain, partition_id, partition_count, lease_owner, lease_expires_at, updated_at
				) VALUES ($1, 0, $2, NULL, NULL, clock_timestamp()), ($1, 1, $3, NULL, NULL, clock_timestamp())`,
					domain, countA, tc.countB); err != nil {
					t.Fatalf("seed released lease rows: %v", err)
				}
			}

			holderTx, err := database.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin holder transaction: %v", err)
			}
			defer func() { _ = holderTx.Rollback() }()
			if _, err := holderTx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('shared_projection_partition_leases'), hashtext($1))", domain); err != nil {
				t.Fatalf("acquire holder advisory lock: %v", err)
			}

			store := intentsstore.NewSharedIntentStore(SQLDB{DB: database})
			type claimResult struct {
				claimed bool
				err     error
			}
			claimA := make(chan claimResult, 1)
			claimB := make(chan claimResult, 1)
			go func() {
				claimed, err := store.ClaimPartitionLease(ctx, domain, 0, countA, "count-fence-owner-a", time.Minute)
				claimA <- claimResult{claimed, err}
			}()
			waitForLeaseLockWaiters(ctx, t, database, domain, 1)
			go func() {
				claimed, err := store.ClaimPartitionLease(ctx, domain, 1, tc.countB, "count-fence-owner-b", time.Minute)
				claimB <- claimResult{claimed, err}
			}()
			waitForLeaseLockWaiters(ctx, t, database, domain, 2)

			if err := holderTx.Rollback(); err != nil {
				t.Fatalf("release holder advisory lock: %v", err)
			}
			a, b := <-claimA, <-claimB
			if a.err != nil || b.err != nil {
				t.Fatalf("queued claims: A error = %v, B error = %v", a.err, b.err)
			}

			live := liveLeaseCounts(ctx, t, database, domain)
			if tc.countB == countA {
				if !a.claimed || !b.claimed {
					t.Fatalf("same-count queued claims: A claimed = %t, B claimed = %t, want both granted", a.claimed, b.claimed)
				}
				if len(live) != 2 {
					t.Fatalf("live leases = %v, want both partitions under count %d", live, countA)
				}
				return
			}
			if a.claimed == b.claimed {
				t.Fatalf("different-count queued claims: A (count %d) claimed = %t, B (count %d) claimed = %t, want exactly one granted; live leases = %v",
					countA, a.claimed, tc.countB, b.claimed, live)
			}
			wantCount := countA
			if b.claimed {
				wantCount = tc.countB
			}
			if len(live) != 1 || live[0].partitionCount != wantCount {
				t.Fatalf("live leases = %v, want one lease under the granted count %d", live, wantCount)
			}
		})
	}

	// Control: a claim issued after a different-count lease committed is
	// refused without any lock wait.
	t.Run("different count after commit is refused", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		database, _ := openReleaseQueueProofDB(ctx, t, dsn, "")
		store := intentsstore.NewSharedIntentStore(SQLDB{DB: database})
		const domain = "count-fence-control-domain"

		claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 4, "count-fence-owner-a", time.Minute)
		if err != nil || !claimed {
			t.Fatalf("claim A = %t, %v; want true, nil", claimed, err)
		}
		claimed, err = store.ClaimPartitionLease(ctx, domain, 1, 8, "count-fence-owner-b", time.Minute)
		if err != nil {
			t.Fatalf("claim B: %v", err)
		}
		if claimed {
			t.Fatal("claim B (count 8) granted while a count-4 lease is live")
		}
		if live := liveLeaseCounts(ctx, t, database, domain); len(live) != 1 || live[0].partitionCount != 4 {
			t.Fatalf("live leases = %v, want only the count-4 lease", live)
		}
	})
}

// liveLease is one unexpired, owned lease row.
type liveLease struct {
	partitionID    int
	partitionCount int
	owner          string
}

func (l liveLease) String() string {
	return fmt.Sprintf("%d|%d|%s", l.partitionID, l.partitionCount, l.owner)
}

// liveLeaseCounts returns the domain's live leases ordered by partition.
func liveLeaseCounts(ctx context.Context, t *testing.T, database *sql.DB, domain string) []liveLease {
	t.Helper()
	rows, err := database.QueryContext(ctx, `
		SELECT partition_id, partition_count, lease_owner
		FROM shared_projection_partition_leases
		WHERE projection_domain = $1
		  AND lease_owner IS NOT NULL
		  AND (lease_expires_at IS NULL OR lease_expires_at > clock_timestamp())
		ORDER BY partition_id`, domain)
	if err != nil {
		t.Fatalf("read live leases: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var live []liveLease
	for rows.Next() {
		var l liveLease
		if err := rows.Scan(&l.partitionID, &l.partitionCount, &l.owner); err != nil {
			t.Fatalf("scan live lease: %v", err)
		}
		live = append(live, l)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read live leases: %v", err)
	}
	return live
}

// waitForLeaseLockWaiters blocks until at least want sessions wait on the
// domain's claim advisory lock.
func waitForLeaseLockWaiters(ctx context.Context, t *testing.T, database *sql.DB, domain string, want int) {
	t.Helper()
	for leaseLockWaiters(ctx, t, database, domain) < want {
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for %d lease lock waiters: %v", want, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}
