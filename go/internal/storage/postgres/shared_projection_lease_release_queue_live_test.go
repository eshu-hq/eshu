// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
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
