// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
)

var (
	errHeartbeatProofRivalStoleLease = errors.New("rival worker claimed the partition lease while the original holder was still inside WriteEdges: the partition lease is not being heartbeated")
	errHeartbeatProofRivalError      = errors.New("rival claim partition lease failed")
	errHeartbeatProofEarlyExit       = errors.New("ProcessPartitionOnce exited unexpectedly")
	errHeartbeatProofStartupTimeout  = errors.New("timed out waiting for ProcessPartitionOnce to enter WriteEdges")
	errHeartbeatProofSafetyTimeout   = errors.New("timed out waiting for heartbeat proof completion")
	errHeartbeatProofLeaseState      = errors.New("unexpected partition lease state")
)

type heartbeatProofLeaseSnapshot struct {
	Owner     string
	HasOwner  bool
	ExpiresAt time.Time
	HasExpiry bool
	DBNow     time.Time
}

type heartbeatProofResult struct {
	ProcessResult   worker.PartitionProcessResult
	InitialSnapshot heartbeatProofLeaseSnapshot
	HoldSnapshot    heartbeatProofLeaseSnapshot
	Renewals        int
}

type heartbeatProofConfig struct {
	Domain             string
	PartitionID        int
	PartitionCount     int
	OriginalOwner      string
	RivalOwner         string
	LeaseTTL           time.Duration
	RivalPollInterval  time.Duration
	TargetRenewals     int
	StartupTimeout     time.Duration
	SafetyTimeout      time.Duration
	ExpiryBuffer       time.Duration
	WorkerLeaseManager sharedintent.PartitionLeaseManager
	RivalLeaseManager  sharedintent.PartitionLeaseManager
	Reader             worker.IntentReader
	AcceptedGen        sharedintent.AcceptedGenerationLookup
	ReadLeaseSnapshot  func(ctx context.Context) (heartbeatProofLeaseSnapshot, error)
	RunPartition       func(
		ctx context.Context,
		cfg worker.PartitionProcessorConfig,
		leaseManager sharedintent.PartitionLeaseManager,
		reader worker.IntentReader,
		edges sharedintent.EdgeWriter,
		lookup sharedintent.AcceptedGenerationLookup,
	) (worker.PartitionProcessResult, error)
}

type heartbeatProofLeaseObserver struct {
	inner           sharedintent.PartitionLeaseManager
	originalOwner   string
	targetRenewals  int
	mu              sync.Mutex
	originalClaims  int
	renewals        int
	renewalsReached chan struct{}
	reachedOnce     sync.Once
}

func newHeartbeatProofLeaseObserver(
	inner sharedintent.PartitionLeaseManager,
	originalOwner string,
	targetRenewals int,
) *heartbeatProofLeaseObserver {
	return &heartbeatProofLeaseObserver{
		inner:           inner,
		originalOwner:   originalOwner,
		targetRenewals:  targetRenewals,
		renewalsReached: make(chan struct{}),
	}
}

func (o *heartbeatProofLeaseObserver) ClaimPartitionLease(
	ctx context.Context,
	domain string,
	partitionID, partitionCount int,
	leaseOwner string,
	leaseTTL time.Duration,
) (bool, error) {
	claimed, err := o.inner.ClaimPartitionLease(ctx, domain, partitionID, partitionCount, leaseOwner, leaseTTL)
	if err != nil || !claimed || leaseOwner != o.originalOwner {
		return claimed, err
	}
	o.mu.Lock()
	o.originalClaims++
	if o.originalClaims > 1 {
		o.renewals = o.originalClaims - 1
		if o.targetRenewals > 0 && o.renewals >= o.targetRenewals {
			o.reachedOnce.Do(func() {
				close(o.renewalsReached)
			})
		}
	}
	o.mu.Unlock()
	return claimed, nil
}

func (o *heartbeatProofLeaseObserver) ReleasePartitionLease(
	ctx context.Context,
	domain string,
	partitionID, partitionCount int,
	leaseOwner string,
) error {
	return o.inner.ReleasePartitionLease(ctx, domain, partitionID, partitionCount, leaseOwner)
}

func (o *heartbeatProofLeaseObserver) Renewals() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.renewals
}

type heartbeatProofProcessOutcome struct {
	result worker.PartitionProcessResult
	err    error
}

func wrapHeartbeatProofEarlyExit(stage string, res worker.PartitionProcessResult, err error) error {
	if err != nil {
		return fmt.Errorf("%w %s (lease_acquired=%t): %w", errHeartbeatProofEarlyExit, stage, res.LeaseAcquired, err)
	}
	return fmt.Errorf("%w %s without error (lease_acquired=%t)", errHeartbeatProofEarlyExit, stage, res.LeaseAcquired)
}

func queryHeartbeatProofLeaseSnapshot(
	ctx context.Context,
	db *sql.DB,
	domain string,
	partitionID, partitionCount int,
) (heartbeatProofLeaseSnapshot, error) {
	var owner sql.NullString
	var expiresAt sql.NullTime
	var dbNow time.Time
	if err := db.QueryRowContext(ctx, `
		SELECT lease_owner, lease_expires_at, clock_timestamp()
		FROM shared_projection_partition_leases
		WHERE projection_domain = $1 AND partition_id = $2 AND partition_count = $3
	`, domain, partitionID, partitionCount).Scan(&owner, &expiresAt, &dbNow); err != nil {
		return heartbeatProofLeaseSnapshot{}, err
	}
	return heartbeatProofLeaseSnapshot{
		Owner:     owner.String,
		HasOwner:  owner.Valid,
		ExpiresAt: expiresAt.Time,
		HasExpiry: expiresAt.Valid,
		DBNow:     dbNow,
	}, nil
}

func runSharedProjectionHeartbeatProof(ctx context.Context, cfg heartbeatProofConfig) (heartbeatProofResult, error) {
	if cfg.WorkerLeaseManager == nil {
		return heartbeatProofResult{}, fmt.Errorf("%w: WorkerLeaseManager is required", errHeartbeatProofLeaseState)
	}
	if cfg.RivalLeaseManager == nil {
		return heartbeatProofResult{}, fmt.Errorf("%w: RivalLeaseManager is required", errHeartbeatProofLeaseState)
	}
	if cfg.ReadLeaseSnapshot == nil {
		return heartbeatProofResult{}, fmt.Errorf("%w: ReadLeaseSnapshot is required", errHeartbeatProofLeaseState)
	}
	if cfg.TargetRenewals < 1 {
		return heartbeatProofResult{}, fmt.Errorf("%w: TargetRenewals must be >= 1, got %d", errHeartbeatProofLeaseState, cfg.TargetRenewals)
	}
	if cfg.LeaseTTL <= 0 {
		return heartbeatProofResult{}, fmt.Errorf("%w: LeaseTTL must be > 0, got %s", errHeartbeatProofLeaseState, cfg.LeaseTTL)
	}
	if cfg.RivalPollInterval <= 0 {
		return heartbeatProofResult{}, fmt.Errorf("%w: RivalPollInterval must be > 0, got %s", errHeartbeatProofLeaseState, cfg.RivalPollInterval)
	}
	if cfg.ExpiryBuffer == 0 {
		cfg.ExpiryBuffer = 50 * time.Millisecond
	}
	if cfg.StartupTimeout <= 0 {
		cfg.StartupTimeout = 15 * time.Second
	}
	if cfg.SafetyTimeout <= 0 {
		cfg.SafetyTimeout = 30 * time.Second
	}
	if cfg.Reader == nil {
		cfg.Reader = &postgresProofEmptyIntentReader{}
	}
	if cfg.AcceptedGen == nil {
		cfg.AcceptedGen = func(sharedintent.AcceptanceKey) (string, bool) { return "gen-1", true }
	}
	if cfg.RunPartition == nil {
		cfg.RunPartition = func(
			runCtx context.Context,
			procCfg worker.PartitionProcessorConfig,
			leaseManager sharedintent.PartitionLeaseManager,
			reader worker.IntentReader,
			edges sharedintent.EdgeWriter,
			lookup sharedintent.AcceptedGenerationLookup,
		) (worker.PartitionProcessResult, error) {
			return worker.ProcessPartitionOnce(
				runCtx, time.Now().UTC(), procCfg, leaseManager, reader, edges,
				lookup, nil, nil, nil, nil, nil, nil,
				nil,
			)
		}
	}

	observer := newHeartbeatProofLeaseObserver(cfg.WorkerLeaseManager, cfg.OriginalOwner, cfg.TargetRenewals)
	writeEntered := make(chan struct{})
	unblockWrite := make(chan struct{})
	edges := &postgresProofSlowEdgeWriter{
		writeEntered: writeEntered,
		writeBlock:   unblockWrite,
	}

	var unblockOnce sync.Once
	unblock := func() {
		unblockOnce.Do(func() {
			close(unblockWrite)
		})
	}

	stopRivalCh := make(chan struct{})
	rivalDone := make(chan struct{})
	rivalStarted := false
	var stopRivalOnce sync.Once
	stopRival := func() {
		stopRivalOnce.Do(func() {
			close(stopRivalCh)
			if rivalStarted {
				<-rivalDone
			}
		})
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	processDone := make(chan heartbeatProofProcessOutcome, 1)
	processJoined := false
	var joinProcessOnce sync.Once
	defer func() {
		stopRival()
		unblock()
		cancelRun()
		joinProcessOnce.Do(func() {
			if !processJoined {
				<-processDone
				processJoined = true
			}
		})
	}()

	procCfg := worker.PartitionProcessorConfig{
		Domain:         cfg.Domain,
		PartitionID:    cfg.PartitionID,
		PartitionCount: cfg.PartitionCount,
		LeaseOwner:     cfg.OriginalOwner,
		LeaseTTL:       cfg.LeaseTTL,
		BatchLimit:     100,
	}
	go func() {
		res, err := cfg.RunPartition(runCtx, procCfg, observer, cfg.Reader, edges, cfg.AcceptedGen)
		processDone <- heartbeatProofProcessOutcome{result: res, err: err}
	}()

	// Deterministic startup barrier: wait until ProcessPartitionOnce has claimed
	// the lease and entered WriteEdges before reading the initial lease state
	// or launching the rival worker.
	startupTimer := time.NewTimer(cfg.StartupTimeout)
	defer startupTimer.Stop()
	select {
	case <-writeEntered:
	case procRes := <-processDone:
		processJoined = true
		return heartbeatProofResult{}, wrapHeartbeatProofEarlyExit("before entering WriteEdges", procRes.result, procRes.err)
	case <-startupTimer.C:
		return heartbeatProofResult{}, fmt.Errorf(
			"%w: waited %s", errHeartbeatProofStartupTimeout, cfg.StartupTimeout,
		)
	}

	initialSnap, err := cfg.ReadLeaseSnapshot(ctx)
	if err != nil {
		return heartbeatProofResult{}, fmt.Errorf("read initial lease snapshot: %w", err)
	}
	if !initialSnap.HasOwner || initialSnap.Owner != cfg.OriginalOwner {
		return heartbeatProofResult{}, fmt.Errorf(
			"%w: initial lease_owner=%q (valid=%t), want %q",
			errHeartbeatProofLeaseState, initialSnap.Owner, initialSnap.HasOwner, cfg.OriginalOwner,
		)
	}
	if !initialSnap.HasExpiry {
		return heartbeatProofResult{}, fmt.Errorf("%w: initial lease_expires_at is NULL", errHeartbeatProofLeaseState)
	}
	initialRemaining := initialSnap.ExpiresAt.Sub(initialSnap.DBNow)
	initialExpiryDeadline := time.Now().Add(initialRemaining + cfg.ExpiryBuffer)

	rivalWon := make(chan struct{}, 1)
	rivalErr := make(chan error, 1)
	postExpiryRejected := make(chan struct{})
	var postExpiryOnce sync.Once

	rivalStarted = true
	go func() {
		defer close(rivalDone)
		ticker := time.NewTicker(cfg.RivalPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopRivalCh:
				return
			case <-ticker.C:
				select {
				case <-stopRivalCh:
					return
				default:
				}
				attemptStart := time.Now()
				claimed, claimErr := cfg.RivalLeaseManager.ClaimPartitionLease(
					ctx, cfg.Domain, cfg.PartitionID, cfg.PartitionCount, cfg.RivalOwner, cfg.LeaseTTL,
				)
				if claimErr != nil {
					select {
					case rivalErr <- claimErr:
					default:
					}
					return
				}
				if claimed {
					select {
					case rivalWon <- struct{}{}:
					default:
					}
					return
				}
				if attemptStart.After(initialExpiryDeadline) {
					postExpiryOnce.Do(func() {
						close(postExpiryRejected)
					})
				}
			}
		}
	}()

	safetyTimer := time.NewTimer(cfg.SafetyTimeout)
	defer safetyTimer.Stop()

	renewalsCh := observer.renewalsReached
	postExpiryCh := postExpiryRejected
	for renewalsCh != nil || postExpiryCh != nil {
		select {
		case <-rivalWon:
			return heartbeatProofResult{}, errHeartbeatProofRivalStoleLease
		case err := <-rivalErr:
			return heartbeatProofResult{}, fmt.Errorf("%w: %w", errHeartbeatProofRivalError, err)
		case procRes := <-processDone:
			processJoined = true
			return heartbeatProofResult{}, wrapHeartbeatProofEarlyExit("before hold completed", procRes.result, procRes.err)
		case <-safetyTimer.C:
			return heartbeatProofResult{}, fmt.Errorf(
				"%w: waited %s (renewals=%d/%d, post_expiry_rejected=%t)",
				errHeartbeatProofSafetyTimeout, cfg.SafetyTimeout, observer.Renewals(), cfg.TargetRenewals, postExpiryCh == nil,
			)
		case <-renewalsCh:
			renewalsCh = nil
		case <-postExpiryCh:
			postExpiryCh = nil
		}
	}

	// Stop the rival before inspecting the still-held lease row so no final
	// rival claim races with teardown assertions.
	stopRival()
	select {
	case <-rivalWon:
		return heartbeatProofResult{}, errHeartbeatProofRivalStoleLease
	default:
	}
	select {
	case err := <-rivalErr:
		return heartbeatProofResult{}, fmt.Errorf("%w: %w", errHeartbeatProofRivalError, err)
	default:
	}
	select {
	case procRes := <-processDone:
		processJoined = true
		return heartbeatProofResult{}, wrapHeartbeatProofEarlyExit("before WriteEdges was unblocked", procRes.result, procRes.err)
	default:
	}

	holdSnap, err := cfg.ReadLeaseSnapshot(ctx)
	if err != nil {
		return heartbeatProofResult{}, fmt.Errorf("read post-hold lease snapshot: %w", err)
	}
	if !holdSnap.HasOwner || holdSnap.Owner != cfg.OriginalOwner {
		return heartbeatProofResult{}, fmt.Errorf(
			"%w: post-hold lease_owner=%q (valid=%t), want %q",
			errHeartbeatProofLeaseState, holdSnap.Owner, holdSnap.HasOwner, cfg.OriginalOwner,
		)
	}
	if !holdSnap.HasExpiry || !holdSnap.ExpiresAt.After(initialSnap.ExpiresAt) {
		return heartbeatProofResult{}, fmt.Errorf(
			"%w: post-hold lease_expires_at=%v (valid=%t) did not advance past initial %v",
			errHeartbeatProofLeaseState, holdSnap.ExpiresAt, holdSnap.HasExpiry, initialSnap.ExpiresAt,
		)
	}
	if !holdSnap.DBNow.After(initialSnap.ExpiresAt) {
		return heartbeatProofResult{}, fmt.Errorf(
			"%w: post-hold clock_timestamp=%v is not past initial lease_expires_at=%v",
			errHeartbeatProofLeaseState, holdSnap.DBNow, initialSnap.ExpiresAt,
		)
	}

	unblock()
	procRes := <-processDone
	processJoined = true
	if procRes.err != nil {
		return heartbeatProofResult{}, fmt.Errorf("ProcessPartitionOnce() error: %w", procRes.err)
	}
	if !procRes.result.LeaseAcquired {
		return heartbeatProofResult{}, fmt.Errorf("%w: ProcessPartitionOnce returned LeaseAcquired=false", errHeartbeatProofLeaseState)
	}

	return heartbeatProofResult{
		ProcessResult:   procRes.result,
		InitialSnapshot: initialSnap,
		HoldSnapshot:    holdSnap,
		Renewals:        observer.Renewals(),
	}, nil
}

// TestProcessPartitionOnceHeartbeatKeepsLeaseAliveAgainstPostgres proves the
// #4449 fix's runtime effect against the real
// shared_projection_partition_leases table and its ON CONFLICT DO UPDATE ...
// WHERE lease_expires_at <= $6 OR lease_owner = $4 claim query -- not just
// the in-memory ProcessPartitionOnce unit test. Set
// ESHU_SHARED_PROJECTION_HEARTBEAT_PROOF_DSN to run it; it is skipped
// otherwise, matching the sibling live proofs in this package.
//
// The proof drives ProcessPartitionOnce with a real SharedIntentStore as the
// PartitionLeaseManager, a 4s LeaseTTL (2s TTL/2 heartbeat), and an edge
// writer whose WriteEdges call blocks past the original lease's expiry. Once
// ProcessPartitionOnce has claimed the lease and entered WriteEdges, a
// concurrent "rival worker" repeatedly attempts ClaimPartitionLease under a
// different lease owner while the cycle is still running:
//
//   - Unpatched (no renewal heartbeat): the lease is claimed once and held
//     passively. Once lease_expires_at passes, the rival's claim query's
//     lease_expires_at <= $6 branch succeeds and the rival acquires the
//     lease while the original holder is still inside WriteEdges --
//     the double-write condition #4449 describes.
//   - Patched: the TTL/2 heartbeat renews lease_expires_at (via the same
//     lease_owner = $4 branch) before it can pass, so the rival's claim
//     attempts are rejected past the initial expiry for the whole cycle.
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
	if _, err := db.ExecContext(ctx, intentsstore.SharedIntentSchemaSQL()); err != nil {
		t.Fatalf("create proof schema tables: %v", err)
	}

	// Seed one pending intent before starting ProcessPartitionOnce so the cycle
	// reaches WriteEdges instead of returning early on an empty batch.
	seedProofIntent(t, db, ctx)

	rawStore := sharedintent.PartitionLeaseManager(intentsstore.NewSharedIntentStore(SQLDB{DB: db}))

	const (
		domain            = "platform_infra"
		partitionID       = 0
		partitionCount    = 1
		originalOwner     = "worker-original"
		rivalOwner        = "worker-rival"
		leaseTTL          = 4 * time.Second
		rivalPollInterval = 150 * time.Millisecond
		targetRenewals    = 2
		startupTimeout    = 15 * time.Second
		safetyTimeout     = 30 * time.Second
		expiryBuffer      = 50 * time.Millisecond
	)

	res, err := runSharedProjectionHeartbeatProof(ctx, heartbeatProofConfig{
		Domain:             domain,
		PartitionID:        partitionID,
		PartitionCount:     partitionCount,
		OriginalOwner:      originalOwner,
		RivalOwner:         rivalOwner,
		LeaseTTL:           leaseTTL,
		RivalPollInterval:  rivalPollInterval,
		TargetRenewals:     targetRenewals,
		StartupTimeout:     startupTimeout,
		SafetyTimeout:      safetyTimeout,
		ExpiryBuffer:       expiryBuffer,
		WorkerLeaseManager: rawStore,
		RivalLeaseManager:  rawStore,
		ReadLeaseSnapshot: func(qCtx context.Context) (heartbeatProofLeaseSnapshot, error) {
			return queryHeartbeatProofLeaseSnapshot(qCtx, db, domain, partitionID, partitionCount)
		},
	})
	if err != nil {
		t.Fatalf("heartbeat lease proof failed: %v", err)
	}
	if !res.ProcessResult.LeaseAcquired {
		t.Fatal("ProcessPartitionOnce() LeaseAcquired = false, want true")
	}
	if res.Renewals < targetRenewals {
		t.Fatalf("observed renewals = %d, want >= %d", res.Renewals, targetRenewals)
	}
	t.Logf(
		"heartbeat proof passed: renewals=%d initial_expires_at=%s hold_expires_at=%s hold_db_now=%s",
		res.Renewals,
		res.InitialSnapshot.ExpiresAt.UTC().Format(time.RFC3339Nano),
		res.HoldSnapshot.ExpiresAt.UTC().Format(time.RFC3339Nano),
		res.HoldSnapshot.DBNow.UTC().Format(time.RFC3339Nano),
	)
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

	if _, err := db.ExecContext(ctx, intentsstore.SharedIntentSchemaSQL()); err != nil {
		t.Fatalf("create proof schema tables: %v", err)
	}

	store := sharedintent.PartitionLeaseManager(intentsstore.NewSharedIntentStore(SQLDB{DB: db}))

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
	if _, err := db.ExecContext(ctx, intentsstore.SharedIntentSchemaSQL()); err != nil {
		t.Fatalf("create proof schema tables: %v", err)
	}

	store := intentsstore.NewSharedIntentStore(SQLDB{DB: db})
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
	writeEntered chan struct{}
	enterOnce    sync.Once
	writeBlock   <-chan struct{}
}

func (s *postgresProofSlowEdgeWriter) RetractEdges(context.Context, string, []sharedintent.Row, string) error {
	return nil
}

func (s *postgresProofSlowEdgeWriter) WriteEdges(ctx context.Context, _ string, _ []sharedintent.Row, _ string) (sharedintent.WriteReport, error) {
	if s.writeEntered != nil {
		s.enterOnce.Do(func() {
			close(s.writeEntered)
		})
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
