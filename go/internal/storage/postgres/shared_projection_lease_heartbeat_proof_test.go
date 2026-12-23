// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// TestProcessPartitionOnceHeartbeatKeepsLeaseAliveAgainstPostgres proves the
// #4449 fix's runtime effect against the real
// shared_projection_partition_leases table and its ON CONFLICT DO UPDATE ...
// WHERE lease_expires_at <= $6 OR lease_owner = $4 claim query -- not just
// the in-memory ProcessPartitionOnce unit test. Set
// ESHU_SHARED_PROJECTION_HEARTBEAT_PROOF_DSN to run it; it is skipped
// otherwise, matching the sibling live proofs in this package.
//
// The proof drives ProcessPartitionOnce with a real SharedIntentStore as the
// PartitionLeaseManager, a short LeaseTTL, and an edge writer whose
// WriteEdges call blocks past the original lease's expiry. A concurrent
// "rival worker" repeatedly attempts ClaimPartitionLease under a different
// lease owner while the cycle is still running:
//
//   - Unpatched (no renewal heartbeat): the lease is claimed once and held
//     passively. Once lease_expires_at passes, the rival's claim query's
//     lease_expires_at <= $6 branch succeeds and the rival acquires the
//     lease while the original holder is still inside WriteEdges --
//     the double-write condition #4449 describes.
//   - Patched: the TTL/2 heartbeat renews lease_expires_at (via the same
//     lease_owner = $4 branch) before it can pass, so the rival's claim
//     attempts are rejected for the whole cycle.
func TestProcessPartitionOnceHeartbeatKeepsLeaseAliveAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_SHARED_PROJECTION_HEARTBEAT_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_SHARED_PROJECTION_HEARTBEAT_PROOF_DSN to run the shared projection partition lease heartbeat proof")
	}

	bootstrapDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open bootstrap connection: %v", err)
	}
	ctx := context.Background()
	schemaName := fmt.Sprintf("shared_projection_heartbeat_proof_%d", time.Now().UnixNano())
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

	scopedDSN := dsn + "?search_path=" + schemaName
	if strings.Contains(dsn, "?") {
		scopedDSN = dsn + "&search_path=" + schemaName
	}
	db, err := sql.Open("pgx", scopedDSN)
	if err != nil {
		t.Fatalf("open scoped connection pool: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(6)

	// Use the real production DDL, not a hand-copied subset, so the proof
	// exercises the actual claim/renewal SQL text.
	if _, err := db.ExecContext(ctx, SharedIntentSchemaSQL()); err != nil {
		t.Fatalf("create proof schema tables: %v", err)
	}

	store := sharedintent.PartitionLeaseManager(NewSharedIntentStore(SQLDB{DB: db}))

	const domain = "platform_infra"
	const originalOwner = "worker-original"
	const rivalOwner = "worker-rival"
	// Decision 13 timing: a 3s TTL gives the TTL/2 (1.5s) heartbeat ~1.5s
	// of slack (~2.9x the observed 526ms CI checkpoint stall), and the
	// 10s hold window (> 3x TTL, ~6 renewals) proves renewal keeps
	// winning the lease_owner = $4 branch of the claim query while a
	// rival polls every 50ms.
	leaseTTL := 3 * time.Second

	unblockWrite := make(chan struct{})
	writeEntered := make(chan struct{})
	rivalWon := make(chan struct{})
	stopRival := make(chan struct{})
	rivalDone := make(chan struct{})
	var rivalAttempts atomic.Int64

	edges := &postgresProofSlowEdgeWriter{writeBlock: unblockWrite, writeEntered: writeEntered}
	reader := &postgresProofEmptyIntentReader{}
	lookup := func(sharedintent.AcceptanceKey) (string, bool) { return "gen-1", true }

	cfg := worker.PartitionProcessorConfig{
		Domain:         domain,
		PartitionID:    0,
		PartitionCount: 1,
		LeaseOwner:     originalOwner,
		LeaseTTL:       leaseTTL,
		BatchLimit:     100,
	}

	// Seed one pending intent so the cycle reaches WriteEdges instead of
	// returning early on an empty batch.
	seedProofIntent(t, db, ctx)

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	processDone := make(chan error, 1)
	go func() {
		_, procErr := worker.ProcessPartitionOnce(
			runCtx, time.Now().UTC(), cfg, store, reader, edges,
			lookup, nil, nil, nil, nil, nil, nil,
			nil,
		)
		processDone <- procErr
	}()

	// Wait until the cycle is provably inside WriteEdges (bounded at 30s
	// since the claim timeout is 10s); an early process error fails
	// immediately instead of hanging until the bound.
	select {
	case <-writeEntered:
	case err := <-processDone:
		t.Fatalf("ProcessPartitionOnce() returned before entering WriteEdges: %v", err)
	case <-time.After(30 * time.Second):
		cancelRun()
		close(unblockWrite)
		select {
		case <-processDone:
		case <-time.After(5 * time.Second):
		}
		t.Fatal("timed out waiting for ProcessPartitionOnce to enter WriteEdges")
	}

	// Sample the lease row on the Postgres server clock only after
	// writeEntered fires, then start the rival.
	var initialOwner sql.NullString
	var initialExpiresAt time.Time
	var initialNow time.Time
	if err := db.QueryRowContext(ctx, `
		SELECT lease_owner, lease_expires_at, clock_timestamp()
		FROM shared_projection_partition_leases
		WHERE projection_domain = $1 AND partition_id = $2 AND partition_count = $3
	`, domain, 0, 1).Scan(&initialOwner, &initialExpiresAt, &initialNow); err != nil {
		close(unblockWrite)
		<-processDone
		t.Fatalf("query initial lease row: %v", err)
	}
	if !initialOwner.Valid || initialOwner.String != originalOwner {
		close(unblockWrite)
		<-processDone
		t.Fatalf("initial lease_owner = %v, want %q: the original holder must own the lease when WriteEdges is entered", initialOwner, originalOwner)
	}

	go func() {
		defer close(rivalDone)
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopRival:
				return
			case <-ticker.C:
				select {
				case <-stopRival:
					return
				default:
				}
				claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 1, rivalOwner, leaseTTL)
				if err != nil {
					continue
				}
				if claimed {
					select {
					case rivalWon <- struct{}{}:
					default:
					}
					return
				}
				rivalAttempts.Add(1)
			}
		}
	}()

	// Hold the write blocked for 10s while the rival polls; the heartbeat
	// must keep renewing the lease for the whole window.
	holdTimer := time.NewTimer(10 * time.Second)
	defer holdTimer.Stop()
	select {
	case <-rivalWon:
		close(stopRival)
		<-rivalDone
		close(unblockWrite)
		<-processDone
		t.Fatal("rival worker claimed the partition lease while the original holder was still inside WriteEdges: the partition lease is not being heartbeated")
	case err := <-processDone:
		close(stopRival)
		<-rivalDone
		close(unblockWrite)
		t.Fatalf("ProcessPartitionOnce() returned early during the hold window: %v", err)
	case <-holdTimer.C:
		// Expected: no rival win observed while the write is still blocked.
	}

	// While still holding WriteEdges blocked, assert renewal purely on the
	// Postgres server clock: the server must have moved past the initial
	// expiry, and the renewed expiry must still be in the future and
	// genuinely advanced.
	var finalOwner sql.NullString
	var finalExpiresAt time.Time
	var finalNow time.Time
	if err := db.QueryRowContext(ctx, `
		SELECT lease_owner, lease_expires_at, clock_timestamp()
		FROM shared_projection_partition_leases
		WHERE projection_domain = $1 AND partition_id = $2 AND partition_count = $3
	`, domain, 0, 1).Scan(&finalOwner, &finalExpiresAt, &finalNow); err != nil {
		close(stopRival)
		<-rivalDone
		close(unblockWrite)
		<-processDone
		t.Fatalf("query final lease row: %v", err)
	}
	if !finalOwner.Valid || finalOwner.String != originalOwner {
		close(stopRival)
		<-rivalDone
		close(unblockWrite)
		<-processDone
		t.Fatalf("final lease_owner = %v, want %q: the rival stole the lease during the hold window", finalOwner, originalOwner)
	}
	if !finalNow.After(initialExpiresAt) {
		close(stopRival)
		<-rivalDone
		close(unblockWrite)
		<-processDone
		t.Fatalf("final server now %v is not after initial expiry %v (initial server now %v): the hold window did not outlast the original lease", finalNow, initialExpiresAt, initialNow)
	}
	if !finalExpiresAt.After(finalNow) {
		close(stopRival)
		<-rivalDone
		close(unblockWrite)
		<-processDone
		t.Fatalf("final expiry %v is not after final server now %v (initial server now %v, initial expiry %v): the heartbeat did not renew the lease", finalExpiresAt, finalNow, initialNow, initialExpiresAt)
	}
	if !finalExpiresAt.After(initialExpiresAt) {
		close(stopRival)
		<-rivalDone
		close(unblockWrite)
		<-processDone
		t.Fatalf("final expiry %v is not after initial expiry %v (initial server now %v, final server now %v): the lease expiry did not advance", finalExpiresAt, initialExpiresAt, initialNow, finalNow)
	}

	close(stopRival)
	<-rivalDone
	close(unblockWrite)
	if err := <-processDone; err != nil {
		t.Fatalf("ProcessPartitionOnce() error = %v", err)
	}
	if got := rivalAttempts.Load(); got < 10 {
		t.Fatalf("rival attempts = %d, want >= 10: the rival did not meaningfully contest the lease during the hold window", got)
	}
}

// TestProcessPartitionOnceReleasesLeaseRowAfterNormalCycleAgainstPostgres
// proves a bug introduced by the #4449 heartbeat fix itself (flagged in PR
// #4524 review, Copilot on shared_projection_worker.go:306): ProcessPartitionOnce
// reassigns its ctx variable to the heartbeat-derived leaseCtx, and the
// deferred ReleasePartitionLease call closed over that same ctx variable.
// stopHeartbeat() cancels leaseCtx before the deferred release runs, so the
// release's real UPDATE ... SET lease_owner = NULL ... query ran with an
// already-cancelled context.
//
//   - Unpatched: sql.DB.ExecContext rejects the query immediately with
//     "context canceled" before it reaches Postgres, the UPDATE never runs,
//     and the row keeps its lease_owner/lease_expires_at until the lease's
//     own TTL naturally elapses -- another worker cannot claim the partition
//     in the meantime, defeating the point of releasing early.
//   - Patched: the release runs with a live (pre-heartbeat) context, the
//     UPDATE commits, and the row is immediately claimable again.
//
// This test uses a fast cycle (no slow WriteEdges) so it isolates the
// release-context bug from the renewal behavior already proven above.
func TestProcessPartitionOnceReleasesLeaseRowAfterNormalCycleAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_SHARED_PROJECTION_HEARTBEAT_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_SHARED_PROJECTION_HEARTBEAT_PROOF_DSN to run the shared projection partition lease release proof")
	}

	bootstrapDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open bootstrap connection: %v", err)
	}
	ctx := context.Background()
	schemaName := fmt.Sprintf("shared_projection_release_proof_%d", time.Now().UnixNano())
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

	scopedDSN := dsn + "?search_path=" + schemaName
	if strings.Contains(dsn, "?") {
		scopedDSN = dsn + "&search_path=" + schemaName
	}
	db, err := sql.Open("pgx", scopedDSN)
	if err != nil {
		t.Fatalf("open scoped connection pool: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(6)

	if _, err := db.ExecContext(ctx, SharedIntentSchemaSQL()); err != nil {
		t.Fatalf("create proof schema tables: %v", err)
	}

	store := sharedintent.PartitionLeaseManager(NewSharedIntentStore(SQLDB{DB: db}))

	const domain = "platform_infra"
	const owner = "worker-release-proof"
	leaseTTL := 30 * time.Second // long TTL: any release must come from the explicit release, not natural expiry

	edges := &postgresProofSlowEdgeWriter{writeBlock: closedChan()}
	reader := &postgresProofEmptyIntentReader{}
	lookup := func(sharedintent.AcceptanceKey) (string, bool) { return "gen-1", true }

	cfg := worker.PartitionProcessorConfig{
		Domain:         domain,
		PartitionID:    0,
		PartitionCount: 1,
		LeaseOwner:     owner,
		LeaseTTL:       leaseTTL,
		BatchLimit:     100,
	}

	seedProofIntent(t, db, ctx)

	if _, err := worker.ProcessPartitionOnce(
		ctx, time.Now().UTC(), cfg, store, reader, edges,
		lookup, nil, nil, nil, nil, nil, nil,
		nil,
	); err != nil {
		t.Fatalf("ProcessPartitionOnce() error = %v", err)
	}

	var leaseOwner sql.NullString
	var leaseExpiresAt sql.NullTime
	if err := db.QueryRowContext(ctx, `
		SELECT lease_owner, lease_expires_at
		FROM shared_projection_partition_leases
		WHERE projection_domain = $1 AND partition_id = $2 AND partition_count = $3
	`, domain, 0, 1).Scan(&leaseOwner, &leaseExpiresAt); err != nil {
		t.Fatalf("query lease row: %v", err)
	}

	if leaseOwner.Valid {
		t.Fatalf(
			"lease_owner = %q, want NULL: ReleasePartitionLease ran with a cancelled context and its UPDATE never committed, so the row still shows the original holder as owner and stays held until the %s TTL naturally elapses",
			leaseOwner.String, leaseTTL,
		)
	}
	if leaseExpiresAt.Valid {
		t.Fatalf("lease_expires_at = %v, want NULL: the release UPDATE did not commit", leaseExpiresAt.Time)
	}

	// A rival can now claim the released partition immediately, proving the
	// row is genuinely releasable rather than merely reporting released=true
	// from a call whose underlying query silently no-op'd.
	claimed, err := store.ClaimPartitionLease(ctx, domain, 0, 1, "worker-rival-after-release", leaseTTL)
	if err != nil {
		t.Fatalf("rival ClaimPartitionLease() error = %v", err)
	}
	if !claimed {
		t.Fatal("rival could not claim the partition immediately after ProcessPartitionOnce returned: the lease was not actually released")
	}
}

// TestCodeCallProjectionRunnerReleasesIdleLeaseAgainstPostgres proves the
// dedicated code-call runner releases an empty partition through a live
// context. The custom wait blocks after the first cycle so the database row
// can be inspected before the runner attempts another claim.
func TestCodeCallProjectionRunnerReleasesIdleLeaseAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_SHARED_PROJECTION_HEARTBEAT_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_SHARED_PROJECTION_HEARTBEAT_PROOF_DSN to run the code-call partition lease release proof")
	}

	bootstrapDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open bootstrap connection: %v", err)
	}
	ctx := context.Background()
	schemaName := fmt.Sprintf("code_call_release_proof_%d", time.Now().UnixNano())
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

	scopedDSN := dsn + "?search_path=" + schemaName
	if strings.Contains(dsn, "?") {
		scopedDSN = dsn + "&search_path=" + schemaName
	}
	db, err := sql.Open("pgx", scopedDSN)
	if err != nil {
		t.Fatalf("open scoped connection pool: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(ctx, SharedIntentSchemaSQL()); err != nil {
		t.Fatalf("create proof schema tables: %v", err)
	}

	store := NewSharedIntentStore(SQLDB{DB: db})
	cycleComplete := make(chan struct{}, 1)
	runCtx, cancel := context.WithCancel(ctx)
	runner := projection.Runner{
		IntentReader: &postgresProofNoCodeCallIntentReader{},
		LeaseManager: store,
		EdgeWriter:   &postgresProofSlowEdgeWriter{writeBlock: closedChan()},
		AcceptedGen:  func(sharedintent.AcceptanceKey) (string, bool) { return "gen-1", true },
		Config: projection.RunnerConfig{
			LeaseOwner:     "code-call-release-proof",
			PollInterval:   time.Millisecond,
			LeaseTTL:       30 * time.Second,
			BatchLimit:     10,
			PartitionCount: 1,
			Workers:        1,
		},
		Wait: func(waitCtx context.Context, _ time.Duration) error {
			cycleComplete <- struct{}{}
			<-waitCtx.Done()
			return waitCtx.Err()
		},
	}

	runDone := make(chan error, 1)
	go func() { runDone <- runner.Run(runCtx) }()
	select {
	case <-cycleComplete:
	case <-time.After(5 * time.Second):
		cancel()
		<-runDone
		t.Fatal("code-call runner did not complete its first idle partition cycle")
	}

	var leaseOwner sql.NullString
	var leaseExpiresAt sql.NullTime
	if err := db.QueryRowContext(ctx, `
		SELECT lease_owner, lease_expires_at
		FROM shared_projection_partition_leases
		WHERE projection_domain = $1 AND partition_id = 0 AND partition_count = 1
	`, reducercontract.DomainCodeCalls).Scan(&leaseOwner, &leaseExpiresAt); err != nil {
		cancel()
		<-runDone
		t.Fatalf("query code-call lease row: %v", err)
	}
	cancel()
	if err := <-runDone; err != nil {
		t.Fatalf("CodeCallProjectionRunner.Run() error = %v", err)
	}
	if leaseOwner.Valid || leaseExpiresAt.Valid {
		t.Fatalf("idle code-call lease remains active: owner=%v expires_at=%v", leaseOwner, leaseExpiresAt)
	}

	claimed, err := store.ClaimPartitionLease(
		ctx,
		reducercontract.DomainCodeCalls,
		0,
		1,
		"code-call-release-proof-rival",
		30*time.Second,
	)
	if err != nil {
		t.Fatalf("rival ClaimPartitionLease() error = %v", err)
	}
	if !claimed {
		t.Fatal("rival could not immediately claim released code-call partition")
	}
}

func closedChan() <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

func seedProofIntent(t *testing.T, db *sql.DB, ctx context.Context) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
		INSERT INTO shared_projection_intents (
			intent_id, projection_domain, partition_key, scope_id,
			acceptance_unit_id, repository_id, source_run_id, generation_id,
			payload, created_at
		) VALUES (
			'intent-heartbeat-proof', 'platform_infra', 'pk-a', 'scope-a',
			'repo-a', 'repo-a', 'run-1', 'gen-1',
			'{"platform_id":"p1","action":"upsert"}'::jsonb, now()
		)
	`); err != nil {
		t.Fatalf("seed proof intent: %v", err)
	}
}

type postgresProofSlowEdgeWriter struct {
	writeBlock <-chan struct{}

	writeEntered     chan struct{}
	writeEnteredOnce sync.Once
}

func (s *postgresProofSlowEdgeWriter) RetractEdges(context.Context, string, []sharedintent.Row, string) error {
	return nil
}

func (s *postgresProofSlowEdgeWriter) WriteEdges(ctx context.Context, _ string, _ []sharedintent.Row, _ string) (sharedintent.WriteReport, error) {
	if s.writeEntered != nil {
		s.writeEnteredOnce.Do(func() { close(s.writeEntered) })
	}
	select {
	case <-s.writeBlock:
		return sharedintent.WriteReport{}, nil
	case <-ctx.Done():
		return sharedintent.WriteReport{}, ctx.Err()
	}
}

// postgresProofEmptyIntentReader wraps a real Postgres-backed listing so the
// selection phase reads through the same SQL path as production, then no-ops
// MarkIntentsCompleted (this proof only needs to reach WriteEdges, not
// complete the full cycle bookkeeping).
type postgresProofEmptyIntentReader struct{}

type postgresProofNoCodeCallIntentReader struct{}

func (r *postgresProofNoCodeCallIntentReader) ListPendingDomainIntents(context.Context, string, int) ([]sharedintent.Row, error) {
	return nil, nil
}

func (r *postgresProofNoCodeCallIntentReader) ListPendingAcceptanceUnitIntents(context.Context, sharedintent.AcceptanceKey, string, int) ([]sharedintent.Row, error) {
	return nil, nil
}

func (r *postgresProofNoCodeCallIntentReader) MarkIntentsCompleted(context.Context, []string, time.Time) (int64, error) {
	return 0, nil
}

func (r *postgresProofEmptyIntentReader) ListPendingDomainIntents(context.Context, string, int) ([]sharedintent.Row, error) {
	return []sharedintent.Row{
		{
			IntentID:         "intent-heartbeat-proof",
			ProjectionDomain: "platform_infra",
			PartitionKey:     "pk-a",
			ScopeID:          "scope-a",
			AcceptanceUnitID: "repo-a",
			RepositoryID:     "repo-a",
			SourceRunID:      "run-1",
			GenerationID:     "gen-1",
			Payload:          map[string]any{"platform_id": "p1", "action": "upsert"},
			CreatedAt:        time.Now().UTC(),
		},
	}, nil
}

func (r *postgresProofEmptyIntentReader) MarkIntentsCompleted(context.Context, []string, time.Time) (int64, error) {
	return 0, nil
}
