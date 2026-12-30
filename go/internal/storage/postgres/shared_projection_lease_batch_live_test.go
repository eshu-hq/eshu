// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/jackc/pgx/v5"
)

// TestPartitionLeaseBatchSendsOneFlushAgainstPostgres is the regression guard
// for the claim and release wire shape (#12568). Once a connection has
// prepared the lease statements, each claim and each release must reach the
// server as exactly one client write: BEGIN, the domain lock, the lease
// statement, and COMMIT go out together, so the domain lock is never held
// across a client round trip. A claim or release split into separate round
// trips writes once per statement and fails here. In pgx's default
// cache_statement exec mode (this proof sets no exec mode) the single write
// must also fit one TCP segment (at most 1200 bytes, under the 1220-byte MSS
// of a 1280 MTU path), so it cannot arrive at the server in part. It runs
// over the bare
// SQLDB the relationship backstop uses and the InstrumentedDB the
// repo-dependency runner uses.
func TestPartitionLeaseBatchSendsOneFlushAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN to run the partition lease one-flush proof")
	}
	for _, tc := range []struct {
		name string
		wrap func(*sql.DB) db.ExecQueryer
	}{
		{name: "SQLDB", wrap: func(d *sql.DB) db.ExecQueryer { return SQLDB{DB: d} }},
		{name: "InstrumentedDB", wrap: leaseBatchInstrumentedDB},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			proof := openLeaseBatchProofDB(ctx, t, dsn)
			store := intentsstore.NewSharedIntentStore(tc.wrap(proof.pool))
			const domain = "lease-batch-flush-proof-domain"
			const owner = "lease-batch-flush-proof-owner"

			// Warm the connection: the first batch prepares its statements in
			// a round trip of its own, before any lock is taken.
			if claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 4, owner, time.Minute); err != nil || !claimed {
				t.Fatalf("warm claim = (%t, %v), want (true, nil)", claimed, err)
			}
			if err := store.ReleasePartitionLease(ctx, domain, 0, 4, owner); err != nil {
				t.Fatalf("warm release: %v", err)
			}
			dials := proof.dials.Load()

			for round := range 3 {
				proof.resetWrites()
				if claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 4, owner, time.Minute); err != nil || !claimed {
					t.Fatalf("round %d claim = (%t, %v), want (true, nil)", round, claimed, err)
				}
				proof.requireOneSegmentWrite(t, fmt.Sprintf("round %d warm claim", round))
				proof.resetWrites()
				if err := store.ReleasePartitionLease(ctx, domain, 0, 4, owner); err != nil {
					t.Fatalf("round %d release: %v", round, err)
				}
				proof.requireOneSegmentWrite(t, fmt.Sprintf("round %d warm release", round))
			}
			if got := proof.dials.Load(); got != dials {
				t.Fatalf("connection dials = %d after the warm rounds, want %d: a batch discarded its connection", got, dials)
			}
		})
	}
}

// TestPartitionLeaseBatchMidBatchErrorLeavesPoolCleanAgainstPostgres proves
// the error path of the claim and release batch (#12568). A trigger fails the
// lease statement after the domain lock is granted, which leaves the batch's
// transaction aborted on the server. The call must report the server error,
// write nothing, and return the connection to the pool idle or discard it: a
// pooled session left "idle in transaction (aborted)" fails here. The same
// pool then claims or releases normally once the trigger is gone.
func TestPartitionLeaseBatchMidBatchErrorLeavesPoolCleanAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN to run the partition lease mid-batch error proof")
	}
	const domain = "lease-batch-error-proof-domain"
	const owner = "lease-batch-error-proof-owner"

	t.Run("claim", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		proof := openLeaseBatchProofDB(ctx, t, dsn)
		store := intentsstore.NewSharedIntentStore(SQLDB{DB: proof.pool})
		proof.installFailingTrigger(ctx, t, "INSERT OR UPDATE")

		claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 4, owner, time.Minute)
		if claimed {
			t.Fatal("claim reported claimed after its upsert failed")
		}
		requireLeaseBatchProofError(t, err)
		proof.requireCleanSessions(ctx, t)
		if got := proof.ownedLeases(ctx, t, domain); got != 0 {
			t.Fatalf("owned lease rows after a failed claim = %d, want 0", got)
		}

		proof.dropFailingTrigger(ctx, t)
		if claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 4, owner, time.Minute); err != nil || !claimed {
			t.Fatalf("claim after the failure = (%t, %v), want (true, nil)", claimed, err)
		}
	})

	t.Run("release", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		proof := openLeaseBatchProofDB(ctx, t, dsn)
		store := intentsstore.NewSharedIntentStore(SQLDB{DB: proof.pool})
		if claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 4, owner, time.Minute); err != nil || !claimed {
			t.Fatalf("seed claim = (%t, %v), want (true, nil)", claimed, err)
		}
		proof.installFailingTrigger(ctx, t, "UPDATE")

		requireLeaseBatchProofError(t, store.ReleasePartitionLease(ctx, domain, 0, 4, owner))
		proof.requireCleanSessions(ctx, t)
		if got := proof.ownedLeases(ctx, t, domain); got != 1 {
			t.Fatalf("owned lease rows after a failed release = %d, want the claim's 1", got)
		}

		proof.dropFailingTrigger(ctx, t)
		if err := store.ReleasePartitionLease(ctx, domain, 0, 4, owner); err != nil {
			t.Fatalf("release after the failure: %v", err)
		}
		if got := proof.ownedLeases(ctx, t, domain); got != 0 {
			t.Fatalf("owned lease rows after the release = %d, want 0", got)
		}
	})
}

// TestPartitionLeaseBatchCancelDuringLockWaitAgainstPostgres proves a claim
// or release cancelled while it waits on the domain lock returns promptly
// after the cancel, leaves no lock waiter and no open session behind, writes
// nothing, and leaves the pool usable (#12568). The cancel lands only after
// the server shows the call waiting on the lock, so the proof cannot pass on
// a call that never reached the wait. The batch is sent on the caller's
// context; on cancel pgx closes the connection and sends a cancel request,
// and the pool discards that connection.
func TestPartitionLeaseBatchCancelDuringLockWaitAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN to run the partition lease cancel proof")
	}
	const domain = "lease-batch-cancel-proof-domain"
	const owner = "lease-batch-cancel-proof-owner"

	for _, tc := range []struct {
		name string
		// seedClaim claims the lease first, so the cancelled call is a release.
		seedClaim bool
		run       func(context.Context, *intentsstore.SharedIntentStore) (bool, error)
		// wantOwned is the owned lease count once the holder lets go.
		wantOwned int
	}{
		{
			name: "claim",
			run: func(ctx context.Context, store *intentsstore.SharedIntentStore) (bool, error) {
				return store.ClaimPartitionLease(ctx, domain, 0, 4, owner, time.Minute)
			},
		},
		{
			name:      "release",
			seedClaim: true,
			run: func(ctx context.Context, store *intentsstore.SharedIntentStore) (bool, error) {
				return false, store.ReleasePartitionLease(ctx, domain, 0, 4, owner)
			},
			wantOwned: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			proof := openLeaseBatchProofDB(ctx, t, dsn)
			store := intentsstore.NewSharedIntentStore(SQLDB{DB: proof.pool})
			if tc.seedClaim {
				if claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 4, owner, time.Minute); err != nil || !claimed {
					t.Fatalf("seed claim = (%t, %v), want (true, nil)", claimed, err)
				}
			}

			holderTx, err := proof.admin.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin holder transaction: %v", err)
			}
			defer func() { _ = holderTx.Rollback() }()
			if _, err := holderTx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('shared_projection_partition_leases'), hashtext($1))", domain); err != nil {
				t.Fatalf("acquire holder advisory lock: %v", err)
			}

			callCtx, callCancel := context.WithCancel(ctx)
			defer callCancel()
			type callResult struct {
				claimed bool
				err     error
			}
			done := make(chan callResult, 1)
			go func() {
				claimed, err := tc.run(callCtx, store)
				done <- callResult{claimed: claimed, err: err}
			}()
			waitForLeaseLockWaiters(ctx, t, proof.admin, domain, 1)
			cancelledAt := time.Now()
			callCancel()
			res := <-done
			elapsed := time.Since(cancelledAt)
			if res.claimed {
				t.Fatal("cancelled call reported claimed")
			}
			if !errors.Is(res.err, context.Canceled) {
				t.Fatalf("cancelled call error = %v, want context.Canceled", res.err)
			}
			if elapsed > 2*time.Second {
				t.Fatalf("cancelled call returned %s after the cancel, want promptly", elapsed)
			}
			waitForLeaseBatchCondition(ctx, t, "no lease lock waiters", func() bool {
				return leaseLockWaiters(ctx, t, proof.admin, domain) == 0
			})
			proof.requireCleanSessions(ctx, t)

			if err := holderTx.Rollback(); err != nil {
				t.Fatalf("release holder advisory lock: %v", err)
			}
			if got := proof.ownedLeases(ctx, t, domain); got != tc.wantOwned {
				t.Fatalf("owned lease rows after the cancelled %s = %d, want %d", tc.name, got, tc.wantOwned)
			}
			if tc.seedClaim {
				if err := store.ReleasePartitionLease(ctx, domain, 0, 4, owner); err != nil {
					t.Fatalf("release on the same pool after the cancel: %v", err)
				}
			} else if claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 4, owner, time.Minute); err != nil || !claimed {
				t.Fatalf("claim on the same pool after the cancel = (%t, %v), want (true, nil)", claimed, err)
			}
		})
	}
}

// leaseBatchInstrumentedDB wraps the pool the way the reducer wires its shared
// intent store: an InstrumentedDB over SQLDB with a tracer and instruments.
func leaseBatchInstrumentedDB(database *sql.DB) db.ExecQueryer {
	instruments, err := telemetry.NewInstruments(metricnoop.NewMeterProvider().Meter("lease-batch-proof"))
	if err != nil {
		panic(fmt.Sprintf("build proof instruments: %v", err))
	}
	return &InstrumentedDB{
		Inner:       SQLDB{DB: database},
		Tracer:      tracenoop.NewTracerProvider().Tracer("lease-batch-proof"),
		Instruments: instruments,
		StoreName:   "reducer",
	}
}

// leaseBatchProofDB is a one-connection pool scoped to a fresh proof schema.
// It counts dials and client writes on the pool's sockets and records each
// write's byte length; admin is a separate pool for the proof's own reads and
// lock holding.
type leaseBatchProofDB struct {
	pool   *sql.DB
	admin  *sql.DB
	schema string
	dials  *atomic.Int64
	writes *atomic.Int64
	sizes  *writeSizes
}

// resetWrites clears the write count and the recorded write sizes.
func (p *leaseBatchProofDB) resetWrites() {
	p.writes.Store(0)
	p.sizes.reset()
}

// requireOneSegmentWrite asserts the operation since the last reset made
// exactly one client write of at most 1200 bytes (one TCP segment on a 1280
// MTU path in pgx's default cache_statement exec mode), and logs the
// measured size.
func (p *leaseBatchProofDB) requireOneSegmentWrite(t *testing.T, what string) {
	t.Helper()
	if got := p.writes.Load(); got != 1 {
		t.Fatalf("%s made %d client writes, want 1", what, got)
	}
	sizes := p.sizes.snapshot()
	if len(sizes) != 1 {
		t.Fatalf("%s recorded %d write sizes, want 1", what, len(sizes))
	}
	t.Logf("%s single write size = %d bytes", what, sizes[0])
	if sizes[0] > 1200 {
		t.Fatalf("%s single write is %d bytes, want at most 1200 (one TCP segment)", what, sizes[0])
	}
}

// writeSizes records the byte length of each client write.
type writeSizes struct {
	mu    sync.Mutex
	sizes []int
}

func (w *writeSizes) record(n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sizes = append(w.sizes, n)
}

func (w *writeSizes) reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sizes = nil
}

func (w *writeSizes) snapshot() []int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.sizes)
}

// countingConn counts the writes made on one client socket and records each
// write's byte length.
type countingConn struct {
	net.Conn
	writes *atomic.Int64
	sizes  *writeSizes
}

func (c *countingConn) Write(b []byte) (int, error) {
	c.writes.Add(1)
	c.sizes.record(len(b))
	return c.Conn.Write(b)
}

func openLeaseBatchProofDB(ctx context.Context, t *testing.T, dsn string) *leaseBatchProofDB {
	t.Helper()
	return openLeaseBatchProofDBMode(ctx, t, dsn, "")
}

// openLeaseBatchProofDBMode opens the proof pool; a non-empty execMode sets
// default_query_exec_mode on the pool's DSN.
func openLeaseBatchProofDBMode(ctx context.Context, t *testing.T, dsn, execMode string) *leaseBatchProofDB {
	t.Helper()
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open admin connection: %v", err)
	}
	schema := fmt.Sprintf("shared_projection_lease_batch_proof_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		_ = admin.Close()
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop proof schema: %v", err)
		}
		if err := admin.Close(); err != nil {
			t.Errorf("close admin connection: %v", err)
		}
	})
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	params := "search_path=" + schema + "&application_name=" + schema
	if execMode != "" {
		params += "&default_query_exec_mode=" + execMode
	}
	config, err := pgx.ParseConfig(dsn + separator + params)
	if err != nil {
		t.Fatalf("parse proof DSN: %v", err)
	}
	if execMode == "simple_protocol" && config.DefaultQueryExecMode != pgx.QueryExecModeSimpleProtocol {
		t.Fatalf("parsed DefaultQueryExecMode = %v, want %v: DSN default_query_exec_mode did not take effect", config.DefaultQueryExecMode, pgx.QueryExecModeSimpleProtocol)
	}
	proof := &leaseBatchProofDB{admin: admin, schema: schema, dials: &atomic.Int64{}, writes: &atomic.Int64{}, sizes: &writeSizes{}}
	dial := config.DialFunc
	config.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		proof.dials.Add(1)
		return &countingConn{Conn: conn, writes: proof.writes, sizes: proof.sizes}, nil
	}
	// No liveness ping on checkout: it is a client write of its own.
	proof.pool = stdlib.OpenDB(*config, stdlib.OptionShouldPing(func(context.Context, stdlib.ShouldPingParams) bool { return false }))
	t.Cleanup(func() { _ = proof.pool.Close() })
	proof.pool.SetMaxOpenConns(1)
	proof.pool.SetMaxIdleConns(1)
	if _, err := proof.pool.ExecContext(ctx, intentsstore.SharedIntentSchemaSQL()); err != nil {
		t.Fatalf("create proof tables: %v", err)
	}
	return proof
}

// installFailingTrigger makes every lease row write of the given events fail
// with leaseBatchProofFailure.
func (p *leaseBatchProofDB) installFailingTrigger(ctx context.Context, t *testing.T, events string) {
	t.Helper()
	for _, ddl := range []string{
		fmt.Sprintf(`CREATE FUNCTION %s.fail_lease_write() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN RAISE EXCEPTION '%s'; END $$`, p.schema, leaseBatchProofFailure),
		fmt.Sprintf(`CREATE TRIGGER fail_lease_write BEFORE %s ON %s.shared_projection_partition_leases
			FOR EACH ROW EXECUTE FUNCTION %s.fail_lease_write()`, events, p.schema, p.schema),
	} {
		if _, err := p.admin.ExecContext(ctx, ddl); err != nil {
			t.Fatalf("install failing lease trigger: %v", err)
		}
	}
}

func (p *leaseBatchProofDB) dropFailingTrigger(ctx context.Context, t *testing.T) {
	t.Helper()
	if _, err := p.admin.ExecContext(ctx, fmt.Sprintf(
		"DROP TRIGGER fail_lease_write ON %s.shared_projection_partition_leases", p.schema)); err != nil {
		t.Fatalf("drop failing lease trigger: %v", err)
	}
}

// leaseBatchProofFailure is the message the failing lease trigger raises.
const leaseBatchProofFailure = "lease batch proof failure"

func requireLeaseBatchProofError(t *testing.T, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Message != leaseBatchProofFailure {
		t.Fatalf("error = %v, want the trigger's %q server error", err, leaseBatchProofFailure)
	}
}

// requireCleanSessions waits until no session of the proof pool sits inside a
// transaction or holds an advisory lock. A discarded connection's backend can
// take a moment to exit; a pooled one left in a transaction never does.
func (p *leaseBatchProofDB) requireCleanSessions(ctx context.Context, t *testing.T) {
	t.Helper()
	waitForLeaseBatchCondition(ctx, t, "no proof session in a transaction or holding an advisory lock", func() bool {
		var inTx, locks int
		if err := p.admin.QueryRowContext(ctx, `
			SELECT
			  (SELECT count(*) FROM pg_catalog.pg_stat_activity
			   WHERE application_name = $1 AND state LIKE 'idle in transaction%'),
			  (SELECT count(*) FROM pg_catalog.pg_locks l
			   JOIN pg_catalog.pg_stat_activity a ON a.pid = l.pid
			   WHERE a.application_name = $1 AND l.locktype = 'advisory')`,
			p.schema).Scan(&inTx, &locks); err != nil {
			t.Fatalf("read proof sessions: %v", err)
		}
		return inTx == 0 && locks == 0
	})
}

// ownedLeases counts the domain's lease rows that still name an owner.
func (p *leaseBatchProofDB) ownedLeases(ctx context.Context, t *testing.T, domain string) int {
	t.Helper()
	var owned int
	if err := p.admin.QueryRowContext(ctx, fmt.Sprintf(`SELECT count(*) FROM %s.shared_projection_partition_leases
		WHERE projection_domain = $1 AND lease_owner IS NOT NULL`, p.schema), domain).Scan(&owned); err != nil {
		t.Fatalf("count owned leases: %v", err)
	}
	return owned
}

// waitForLeaseBatchCondition polls cond for up to five seconds.
func waitForLeaseBatchCondition(ctx context.Context, t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", what, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}
