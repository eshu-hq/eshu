// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestReleasePartitionLeaseQueuesBehindBlockedClaimAgainstPostgres is the live
// proof for #12508: a release issued while a claim is still waiting on the
// domain advisory lock must run after that claim, so the claim cannot commit a
// lease once the release has returned. A release that skips the lock returns
// first and finds nothing to release; a release that takes the lock in the same
// statement as its UPDATE reads a snapshot older than the claim's commit and
// misses the row too. It reads the postgres-scheduled claim group's DSN, so
// the scheduled storage leg runs it rather than skipping it.
func TestReleasePartitionLeaseQueuesBehindBlockedClaimAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN to run the release queueing proof")
	}

	for _, tc := range []struct {
		name string
		// releasedRow seeds a released lease row, so the blocked claim takes
		// the ON CONFLICT update path instead of inserting.
		releasedRow bool
		// defaultIsolation raises the sessions' default isolation. The
		// release must still read committed, or its UPDATE reads a snapshot
		// older than the claim's commit.
		defaultIsolation string
	}{
		{name: "claim inserts the row"},
		{name: "claim retakes a released row", releasedRow: true},
		{name: "claim inserts the row under repeatable read default", defaultIsolation: "repeatable read"},
		{
			name:             "claim retakes a released row under repeatable read default",
			releasedRow:      true,
			defaultIsolation: "repeatable read",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			database := openReleaseQueueProofDB(ctx, t, dsn, tc.defaultIsolation)

			const domain = "release-queue-proof-domain"
			const owner = "release-queue-proof-owner"
			if tc.releasedRow {
				if _, err := database.ExecContext(ctx, `INSERT INTO shared_projection_partition_leases (
					projection_domain, partition_id, partition_count, lease_owner, lease_expires_at, updated_at
				) VALUES ($1, 0, 4, NULL, NULL, clock_timestamp())`, domain); err != nil {
					t.Fatalf("seed released lease row: %v", err)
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

			store := NewSharedIntentStore(SQLDB{DB: database})
			claimDone := make(chan error, 1)
			go func() {
				claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 4, owner, time.Minute)
				if err == nil && !claimed {
					err = fmt.Errorf("blocked claim claimed = false, want true")
				}
				claimDone <- err
			}()
			for leaseLockWaiters(ctx, t, database, domain) < 1 {
				time.Sleep(10 * time.Millisecond)
			}

			releaseDone := make(chan error, 1)
			go func() { releaseDone <- store.ReleasePartitionLease(ctx, domain, 0, 4, owner) }()
			releaseReturnedEarly := false
			for !releaseReturnedEarly && leaseLockWaiters(ctx, t, database, domain) < 2 {
				select {
				case err := <-releaseDone:
					if err != nil {
						t.Fatalf("release error = %v", err)
					}
					releaseReturnedEarly = true
				case <-time.After(10 * time.Millisecond):
				}
			}

			if err := holderTx.Rollback(); err != nil {
				t.Fatalf("release holder advisory lock: %v", err)
			}
			if err := <-claimDone; err != nil {
				t.Fatalf("blocked claim: %v", err)
			}
			if !releaseReturnedEarly {
				if err := <-releaseDone; err != nil {
					t.Fatalf("release error = %v", err)
				}
			}

			var held sql.NullString
			if err := database.QueryRowContext(ctx, `SELECT lease_owner FROM shared_projection_partition_leases WHERE projection_domain = $1`, domain).Scan(&held); err != nil {
				t.Fatalf("read lease owner: %v", err)
			}
			if held.Valid {
				t.Fatalf("lease owner = %q after release (returned before the claim: %t), want released", held.String, releaseReturnedEarly)
			}
		})
	}
}

// TestReleasePartitionLeaseCommitHonorsCallerDeadlineAgainstPostgres is the
// live proof that the release COMMIT is bounded by the caller's context
// (#12508). ReleasePartitionLease begins its transaction on the caller's
// context, and the pgx stdlib driver commits on that same context, so a COMMIT
// that stalls on the server returns to the caller at the deadline instead of
// waiting for the server. A deferred constraint trigger that sleeps makes the
// COMMIT itself stall; every statement before it runs at full speed. A release
// that began its transaction on a context without the caller's deadline waits
// out the whole stall and fails the elapsed bound.
//
// When the deadline fires mid-COMMIT, pgx closes the connection and sends the
// server a cancel request (pgconn asyncClose), so the stalled COMMIT aborts
// and the release rolls back: the lease stays held and expires on its TTL.
// The proof pins that outcome. A cancel request that cannot reach the server
// leaves the COMMIT to finish there instead; either way the caller is back
// at its deadline.
func TestReleasePartitionLeaseCommitHonorsCallerDeadlineAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN to run the release COMMIT deadline proof")
	}
	const (
		domain          = "release-commit-deadline-proof-domain"
		owner           = "release-commit-deadline-proof-owner"
		releaseDeadline = 2 * time.Second
		commitStall     = 6 * time.Second
		// slack covers connection teardown after the deadline fires.
		slack = 1500 * time.Millisecond
	)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	database := openReleaseQueueProofDB(ctx, t, dsn, "")
	store := NewSharedIntentStore(SQLDB{DB: database})
	claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 4, owner, time.Minute)
	if err != nil || !claimed {
		t.Fatalf("seed claim = (%t, %v), want (true, nil)", claimed, err)
	}
	// The trigger lives in the proof schema; dropping the schema drops it.
	for _, ddl := range []string{
		fmt.Sprintf(`CREATE FUNCTION stall_lease_release_commit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN PERFORM pg_sleep(%d); RETURN NULL; END $$`, int(commitStall.Seconds())),
		`CREATE CONSTRAINT TRIGGER stall_lease_release_commit
			AFTER UPDATE ON shared_projection_partition_leases
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
			EXECUTE FUNCTION stall_lease_release_commit()`,
	} {
		if _, err := database.ExecContext(ctx, ddl); err != nil {
			t.Fatalf("install COMMIT stall trigger: %v", err)
		}
	}

	releaseCtx, releaseCancel := context.WithTimeout(ctx, releaseDeadline)
	defer releaseCancel()
	started := time.Now()
	releaseDone := make(chan error, 1)
	go func() { releaseDone <- store.ReleasePartitionLease(releaseCtx, domain, 0, 4, owner) }()
	// The stall must sit in COMMIT, or the proof bounds some other statement.
	sawCommitStall := false
	var releaseErr error
	for waiting := true; waiting; {
		select {
		case releaseErr = <-releaseDone:
			waiting = false
		case <-time.After(20 * time.Millisecond):
			sawCommitStall = sawCommitStall || commitStallBackends(ctx, t, database) > 0
		}
	}
	elapsed := time.Since(started)

	if !sawCommitStall {
		t.Fatalf("no backend was seen sleeping in COMMIT; the trigger did not stall the release COMMIT")
	}
	if elapsed > releaseDeadline+slack {
		t.Fatalf("release returned after %s, want within %s of its %s deadline (COMMIT ignored the caller's context)", elapsed, slack, releaseDeadline)
	}
	if !errors.Is(releaseErr, context.DeadlineExceeded) {
		t.Fatalf("release error = %v, want context.DeadlineExceeded", releaseErr)
	}
	for commitStallBackends(ctx, t, database) > 0 {
		time.Sleep(50 * time.Millisecond)
	}
	if got := leaseOwner(ctx, t, database, domain); got != owner {
		t.Fatalf("lease owner after the cancelled COMMIT ended = %q, want %q (rolled back)", got, owner)
	}
}

// commitStallBackends counts sessions in this database executing COMMIT while
// sleeping in pg_sleep, which only the proof's deferred trigger does.
func commitStallBackends(ctx context.Context, t *testing.T, database *sql.DB) int {
	t.Helper()
	var n int
	if err := database.QueryRowContext(ctx, `
		SELECT count(*) FROM pg_catalog.pg_stat_activity
		WHERE datname = current_database() AND state = 'active'
		  AND wait_event = 'PgSleep' AND lower(btrim(query, E' \t\n;')) = 'commit'
	`).Scan(&n); err != nil {
		t.Fatalf("count COMMIT stall backends: %v", err)
	}
	return n
}

// leaseOwner reads the domain's lease owner; "" means released.
func leaseOwner(ctx context.Context, t *testing.T, database *sql.DB, domain string) string {
	t.Helper()
	var held sql.NullString
	if err := database.QueryRowContext(ctx, `SELECT lease_owner FROM shared_projection_partition_leases WHERE projection_domain = $1`, domain).Scan(&held); err != nil {
		t.Fatalf("read lease owner: %v", err)
	}
	return held.String
}

// openReleaseQueueProofDB returns a pool scoped to a fresh schema holding the
// production shared-intent DDL. A non-empty defaultIsolation sets the pool
// sessions' default_transaction_isolation.
func openReleaseQueueProofDB(ctx context.Context, t *testing.T, dsn, defaultIsolation string) *sql.DB {
	t.Helper()
	bootstrapDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open bootstrap connection: %v", err)
	}
	schemaName := fmt.Sprintf("shared_projection_release_queue_proof_%d", time.Now().UnixNano())
	if _, err := bootstrapDB.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		_ = bootstrapDB.Close()
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() {
		if _, err := bootstrapDB.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE"); err != nil {
			t.Errorf("drop proof schema: %v", err)
		}
		if err := bootstrapDB.Close(); err != nil {
			t.Errorf("close bootstrap connection: %v", err)
		}
	})
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	scopedDSN := dsn + separator + "search_path=" + schemaName
	if defaultIsolation != "" {
		scopedDSN += "&default_transaction_isolation=" + url.PathEscape(defaultIsolation)
	}
	database, err := sql.Open("pgx", scopedDSN)
	if err != nil {
		t.Fatalf("open scoped connection pool: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	database.SetMaxOpenConns(6)
	if _, err := database.ExecContext(ctx, SharedIntentSchemaSQL()); err != nil {
		t.Fatalf("create proof tables: %v", err)
	}
	if defaultIsolation != "" {
		// Guard against a vacuous pass if the driver ever drops the option.
		var got string
		if err := database.QueryRowContext(ctx, "SHOW default_transaction_isolation").Scan(&got); err != nil {
			t.Fatalf("read default_transaction_isolation: %v", err)
		}
		if got != defaultIsolation {
			t.Fatalf("default_transaction_isolation = %q, want %q", got, defaultIsolation)
		}
	}
	return database
}

// leaseLockWaiters counts sessions waiting on the domain's claim advisory lock.
func leaseLockWaiters(ctx context.Context, t *testing.T, database *sql.DB, domain string) int {
	t.Helper()
	var waiters int
	if err := database.QueryRowContext(ctx, `
		SELECT count(*) FROM pg_catalog.pg_locks
		WHERE locktype = 'advisory' AND NOT granted AND objsubid = 2
		  AND database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database())
		  AND classid::bigint = (hashtext('shared_projection_partition_leases')::bigint + 4294967296) % 4294967296
		  AND objid::bigint = (hashtext($1)::bigint + 4294967296) % 4294967296
	`, domain).Scan(&waiters); err != nil {
		t.Fatalf("count lease lock waiters: %v", err)
	}
	return waiters
}
