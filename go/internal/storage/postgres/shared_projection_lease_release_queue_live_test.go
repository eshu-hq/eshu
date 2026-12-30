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
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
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
			database, _ := openReleaseQueueProofDB(ctx, t, dsn, tc.defaultIsolation)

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

			store := intentsstore.NewSharedIntentStore(SQLDB{DB: database})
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
// (#12508). ReleasePartitionLease sends its whole transaction, BEGIN through
// COMMIT, as one locked write batch on the caller's context (#12568), so a
// COMMIT that stalls on the server returns to the caller at the deadline
// instead of waiting for the server. A deferred constraint trigger that sleeps makes the
// COMMIT itself stall; every statement before it runs at full speed. A release
// that sent its batch on a context without the caller's deadline waits out the
// whole 6s stall and fails the upper elapsed bound; one that re-bound the
// batch with a shorter deadline of its own (a 1s bound) returns before the
// caller's and fails the lower elapsed bound. The live window is the 2s
// deadline minus 250ms to plus 1s, so a substituted 3s bound sits exactly at
// the ceiling: this test does not claim to kill it, or any bound inside the
// window, with real margin. The hermetic
// TestReleasePartitionLeaseRunsTheBatchUnderTheCallersDeadline pins the exact
// deadline and cancellation the batch receives, and is what kills substituted
// bounds. The live test runs once over the
// bare SQLDB and once over the InstrumentedDB the repo-dependency runner
// releases through in production, so a wrapper that drops the caller's
// context at the batch fails its subtest.
//
// When the deadline fires mid-COMMIT, pgx closes the connection and sends the
// server a cancel request (pgconn asyncClose). The proof stalls the COMMIT in
// a deferred trigger, which runs before CommitTransaction calls
// HOLD_INTERRUPTS (PostgreSQL REL_18_STABLE xact.c:2358, before
// RecordTransactionCommit at :2381), so the cancel aborts it and the release
// rolls back: the lease stays held until its TTL. That abort is specific to
// pre-commit work (deferred triggers and constraint checks; the production
// release has none). Once PostgreSQL starts writing the commit record it holds
// the cancel: a COMMIT waiting on WAL flush or synchronous replication commits
// despite it (sync rep warns "canceling wait for synchronous replication due
// to user request ... already committed locally"), as does one whose cancel
// never reaches the server. The caller's error does not say whether the
// release committed; either way the caller is back at its deadline.
func TestReleasePartitionLeaseCommitHonorsCallerDeadlineAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN to run the release COMMIT deadline proof")
	}
	for _, tc := range []struct {
		name string
		wrap func(*sql.DB) db.ExecQueryer
	}{
		{name: "SQLDB", wrap: func(d *sql.DB) db.ExecQueryer { return SQLDB{DB: d} }},
		{name: "InstrumentedDB", wrap: instrumentedProofDB},
	} {
		t.Run(tc.name, func(t *testing.T) { proveReleaseCommitHonorsDeadline(t, dsn, tc.wrap) })
	}
}

// instrumentedProofDB wraps the pool the way the reducer wires its shared
// intent store: an InstrumentedDB over SQLDB with a tracer and instruments.
func instrumentedProofDB(database *sql.DB) db.ExecQueryer {
	instruments, err := telemetry.NewInstruments(metricnoop.NewMeterProvider().Meter("release-commit-deadline-proof"))
	if err != nil {
		panic(fmt.Sprintf("build proof instruments: %v", err))
	}
	return &InstrumentedDB{
		Inner:       SQLDB{DB: database},
		Tracer:      tracenoop.NewTracerProvider().Tracer("release-commit-deadline-proof"),
		Instruments: instruments,
		StoreName:   "reducer",
	}
}

func proveReleaseCommitHonorsDeadline(t *testing.T, dsn string, wrap func(*sql.DB) db.ExecQueryer) {
	t.Helper()
	const (
		domain          = "release-commit-deadline-proof-domain"
		owner           = "release-commit-deadline-proof-owner"
		releaseDeadline = 2 * time.Second
		commitStall     = 6 * time.Second
		// earlySlack is how far before the deadline the release may return:
		// a release whose batch was bounded by a shorter context than the
		// caller's returns early and fails the lower bound.
		earlySlack = 250 * time.Millisecond
		// lateSlack covers connection teardown after the deadline fires,
		// plus scheduler and GC stalls on shared hosted runners. At 1s the
		// ceiling is 3s: only the 6s no-cancel stall is killed live with
		// real margin (3s past the ceiling). A substituted 3s batch bound
		// returns at the ceiling itself, so killing it is not claimed
		// here; the hermetic deadline test kills substituted bounds.
		lateSlack = 1 * time.Second
		// drainSlack is how long past the stall the proof waits for the stalled
		// backend's transaction to finish before reading lease ownership.
		drainSlack = 1500 * time.Millisecond
	)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	database, schemaName := openReleaseQueueProofDB(ctx, t, dsn, "")
	store := intentsstore.NewSharedIntentStore(wrap(database))
	claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 4, owner, time.Minute)
	if err != nil || !claimed {
		t.Fatalf("seed claim = (%t, %v), want (true, nil)", claimed, err)
	}
	// The trigger DDL below names the proof schema's table explicitly
	// (%[1]s.shared_projection_partition_leases), so it cannot attach to a
	// same-named table in another schema. This check stays as a second guard
	// that the pool's search_path is the proof schema, which the unqualified
	// statements the release itself runs depend on.
	var currentSchema string
	if err := database.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&currentSchema); err != nil {
		t.Fatalf("read current_schema: %v", err)
	}
	if currentSchema != schemaName {
		t.Fatalf("current_schema() = %q, want proof schema %q before installing the stall trigger", currentSchema, schemaName)
	}
	// The trigger and its function are schema-qualified, so dropping the proof
	// schema drops them.
	for _, ddl := range []string{
		fmt.Sprintf(`CREATE FUNCTION %[1]s.stall_lease_release_commit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN PERFORM pg_sleep(%[2]d); RETURN NULL; END $$`, schemaName, int(commitStall.Seconds())),
		fmt.Sprintf(`CREATE CONSTRAINT TRIGGER stall_lease_release_commit
			AFTER UPDATE ON %[1]s.shared_projection_partition_leases
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
			EXECUTE FUNCTION %[1]s.stall_lease_release_commit()`, schemaName),
	} {
		if _, err := database.ExecContext(ctx, ddl); err != nil {
			t.Fatalf("install COMMIT stall trigger: %v", err)
		}
	}

	// Sample started first and derive the deadline from that one instant,
	// so the elapsed bounds below measure against the same origin the
	// context deadline counts from.
	started := time.Now()
	releaseCtx, releaseCancel := context.WithDeadline(ctx, started.Add(releaseDeadline))
	defer releaseCancel()
	releaseDone := make(chan error, 1)
	go func() { releaseDone <- store.ReleasePartitionLease(releaseCtx, domain, 0, 4, owner) }()
	// The stall must sit in COMMIT, or the proof bounds some other statement.
	var stallPID int
	var releaseErr error
	for waiting := true; waiting; {
		select {
		case releaseErr = <-releaseDone:
			waiting = false
		case <-time.After(20 * time.Millisecond):
			if stallPID == 0 {
				stallPID = findCommitStallBackendPID(ctx, t, database, schemaName)
			}
		}
	}
	elapsed := time.Since(started)
	t.Logf("release returned %s after start (deadline %s)", elapsed, releaseDeadline)

	if stallPID == 0 {
		t.Fatalf("no backend was seen sleeping in COMMIT; the trigger did not stall the release COMMIT")
	}
	// Both bounds matter. The upper bound fails a COMMIT that ignored the
	// caller's context; the lower bound fails a batch that swapped in a shorter
	// deadline of its own (a context stripped of the caller's deadline and
	// re-bounded, or an early cancel), which would otherwise pass the upper bound.
	if elapsed < releaseDeadline-earlySlack {
		t.Fatalf("release returned after %s, before its %s deadline minus %s (the transaction ran under a shorter bound than the caller's)", elapsed, releaseDeadline, earlySlack)
	}
	if elapsed > releaseDeadline+lateSlack {
		t.Fatalf("release returned after %s, want within %s of its %s deadline (COMMIT ignored the caller's context)", elapsed, lateSlack, releaseDeadline)
	}
	if !errors.Is(releaseErr, context.DeadlineExceeded) {
		t.Fatalf("release error = %v, want context.DeadlineExceeded", releaseErr)
	}
	// Wait until the stalled backend's transaction is gone (pid gone, or idle
	// with no backend_xid), not only until PgSleep ends, so a slow rollback or
	// a commit that survived a lost cancel finishes before the ownership read.
	drainBy := started.Add(commitStall + drainSlack)
	for backendTransactionInFlight(ctx, t, database, schemaName, stallPID) {
		if time.Now().After(drainBy) {
			t.Fatalf("COMMIT stall backend %d still had a transaction in flight %s after the release started, longer than the %s stall", stallPID, time.Since(started), commitStall)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := leaseOwner(ctx, t, database, domain); got != owner {
		t.Fatalf("lease owner after the cancelled COMMIT ended = %q, want %q (rolled back)", got, owner)
	}
}

// findCommitStallBackendPID returns the PID of this proof's session executing
// COMMIT while sleeping in pg_sleep, which only the proof's deferred trigger
// does, or 0 if none is currently sleeping there. Sessions are scoped by
// application_name, which openReleaseQueueProofDB sets to the proof's unique
// schema name, so a concurrent session cannot be misidentified.
func findCommitStallBackendPID(ctx context.Context, t *testing.T, database *sql.DB, applicationName string) int {
	t.Helper()
	var pid int
	err := database.QueryRowContext(ctx, `
		SELECT pid FROM pg_catalog.pg_stat_activity
		WHERE datname = current_database() AND application_name = $1
		  AND state = 'active'
		  AND wait_event = 'PgSleep' AND lower(btrim(query, E' \t\n;')) = 'commit'
		LIMIT 1
	`, applicationName).Scan(&pid)
	if errors.Is(err, sql.ErrNoRows) {
		return 0
	}
	if err != nil {
		t.Fatalf("find COMMIT stall backend PID: %v", err)
	}
	return pid
}

// backendTransactionInFlight reports whether pid still has a transaction in
// flight: false once the backend is gone from pg_stat_activity, or is idle
// with no backend_xid.
func backendTransactionInFlight(ctx context.Context, t *testing.T, database *sql.DB, applicationName string, pid int) bool {
	t.Helper()
	var (
		state  string
		hasXID bool
	)
	err := database.QueryRowContext(ctx, `
		SELECT COALESCE(state, ''), backend_xid IS NOT NULL
		FROM pg_catalog.pg_stat_activity
		WHERE datname = current_database() AND application_name = $1 AND pid = $2
	`, applicationName, pid).Scan(&state, &hasXID)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		t.Fatalf("inspect COMMIT stall backend %d: %v", pid, err)
	}
	return state != "idle" || hasXID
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
// production shared-intent DDL, and that schema's name. The pool's sessions
// carry the schema name as application_name, so the proof can tell its own
// sessions apart in pg_stat_activity. A non-empty defaultIsolation sets the
// sessions' default_transaction_isolation.
func openReleaseQueueProofDB(ctx context.Context, t *testing.T, dsn, defaultIsolation string) (*sql.DB, string) {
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
	scopedDSN := dsn + separator + "search_path=" + schemaName + "&application_name=" + schemaName
	if defaultIsolation != "" {
		scopedDSN += "&default_transaction_isolation=" + url.PathEscape(defaultIsolation)
	}
	database, err := sql.Open("pgx", scopedDSN)
	if err != nil {
		t.Fatalf("open scoped connection pool: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	database.SetMaxOpenConns(6)
	if _, err := database.ExecContext(ctx, intentsstore.SharedIntentSchemaSQL()); err != nil {
		t.Fatalf("create proof tables: %v", err)
	}
	var gotName string
	if err := database.QueryRowContext(ctx, "SHOW application_name").Scan(&gotName); err != nil {
		t.Fatalf("read application_name: %v", err)
	}
	if gotName != schemaName {
		t.Fatalf("application_name = %q, want %q", gotName, schemaName)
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
	return database, schemaName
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
