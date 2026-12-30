// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
)

// inMemoryHeartbeatLeaseStore implements the exact lease claim/expiry semantics
// of shared_projection_partition_leases in memory so credential-free contract
// tests can exercise runSharedProjectionHeartbeatProof on every PR.
type inMemoryHeartbeatLeaseStore struct {
	mu                     sync.Mutex
	owner                  string
	hasOwner               bool
	expiresAt              time.Time
	hasExpiry              bool
	originalOwner          string
	rivalOwner             string
	initialOriginalDelay   time.Duration
	originalClaimAttempts  int
	rivalClaimAttempts     int
	rivalBeforeOriginal    int
	rejectOriginalClaims   bool
	rivalErr               error
	originalClaimCommitted bool
}

func (s *inMemoryHeartbeatLeaseStore) ClaimPartitionLease(
	ctx context.Context,
	_ string,
	_, _ int,
	leaseOwner string,
	leaseTTL time.Duration,
) (bool, error) {
	s.mu.Lock()
	var delay time.Duration
	if leaseOwner == s.originalOwner {
		s.originalClaimAttempts++
		if s.originalClaimAttempts == 1 && s.initialOriginalDelay > 0 {
			delay = s.initialOriginalDelay
		}
	}
	s.mu.Unlock()

	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if leaseOwner == s.rivalOwner {
		s.rivalClaimAttempts++
		if !s.originalClaimCommitted {
			s.rivalBeforeOriginal++
		}
		if s.rivalErr != nil {
			return false, s.rivalErr
		}
	}
	if leaseOwner == s.originalOwner && s.rejectOriginalClaims {
		return false, nil
	}

	now := time.Now().UTC()
	if !s.hasOwner || !s.hasExpiry || !s.expiresAt.After(now) || s.owner == leaseOwner {
		s.owner = leaseOwner
		s.hasOwner = true
		s.expiresAt = now.Add(leaseTTL)
		s.hasExpiry = true
		if leaseOwner == s.originalOwner {
			s.originalClaimCommitted = true
		}
		return true, nil
	}
	return false, nil
}

func (s *inMemoryHeartbeatLeaseStore) ReleasePartitionLease(
	_ context.Context,
	_ string,
	_, _ int,
	leaseOwner string,
) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasOwner && s.owner == leaseOwner {
		s.owner = ""
		s.hasOwner = false
		s.expiresAt = time.Time{}
		s.hasExpiry = false
	}
	return nil
}

func (s *inMemoryHeartbeatLeaseStore) Snapshot(_ context.Context) (heartbeatProofLeaseSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return heartbeatProofLeaseSnapshot{
		Owner:     s.owner,
		HasOwner:  s.hasOwner,
		ExpiresAt: s.expiresAt,
		HasExpiry: s.hasExpiry,
		DBNow:     time.Now().UTC(),
	}, nil
}

func (s *inMemoryHeartbeatLeaseStore) RivalCallsBeforeOriginal() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rivalBeforeOriginal
}

func (s *inMemoryHeartbeatLeaseStore) RivalCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rivalClaimAttempts
}

func TestSharedProjectionHeartbeatProofDelaysRivalUntilWriteEntered(t *testing.T) {
	store := &inMemoryHeartbeatLeaseStore{
		originalOwner:        "worker-original",
		rivalOwner:           "worker-rival",
		initialOriginalDelay: 100 * time.Millisecond,
	}

	res, err := runSharedProjectionHeartbeatProof(context.Background(), heartbeatProofConfig{
		Domain:             "platform_infra",
		PartitionID:        0,
		PartitionCount:     1,
		OriginalOwner:      "worker-original",
		RivalOwner:         "worker-rival",
		LeaseTTL:           160 * time.Millisecond,
		RivalPollInterval:  15 * time.Millisecond,
		TargetRenewals:     2,
		StartupTimeout:     2 * time.Second,
		SafetyTimeout:      5 * time.Second,
		ExpiryBuffer:       15 * time.Millisecond,
		WorkerLeaseManager: store,
		RivalLeaseManager:  store,
		ReadLeaseSnapshot:  store.Snapshot,
	})
	if err != nil {
		t.Fatalf("runSharedProjectionHeartbeatProof() error = %v", err)
	}
	if !res.ProcessResult.LeaseAcquired {
		t.Fatal("ProcessResult.LeaseAcquired = false, want true")
	}
	if res.Renewals < 2 {
		t.Fatalf("Renewals = %d, want >= 2", res.Renewals)
	}
	if got := store.RivalCallsBeforeOriginal(); got != 0 {
		t.Fatalf("rival made %d claim attempts before original claim committed, want 0", got)
	}
	if !res.HoldSnapshot.ExpiresAt.After(res.InitialSnapshot.ExpiresAt) {
		t.Fatalf("hold expires_at %v did not advance past initial %v", res.HoldSnapshot.ExpiresAt, res.InitialSnapshot.ExpiresAt)
	}
	if !res.HoldSnapshot.DBNow.After(res.InitialSnapshot.ExpiresAt) {
		t.Fatalf("hold db_now %v is not past initial expires_at %v", res.HoldSnapshot.DBNow, res.InitialSnapshot.ExpiresAt)
	}
}

func TestSharedProjectionHeartbeatProofNegativeControlZeroRenewalFailsLoudly(t *testing.T) {
	store := &inMemoryHeartbeatLeaseStore{
		originalOwner: "worker-original",
		rivalOwner:    "worker-rival",
	}

	// Simulate an unpatched ProcessPartitionOnce with no heartbeat renewal:
	// claim once, enter WriteEdges (blocked), and release on exit.
	noHeartbeatCycle := func(
		ctx context.Context,
		cfg worker.PartitionProcessorConfig,
		leaseManager sharedintent.PartitionLeaseManager,
		_ worker.IntentReader,
		edges sharedintent.EdgeWriter,
		_ sharedintent.AcceptedGenerationLookup,
	) (worker.PartitionProcessResult, error) {
		claimed, err := leaseManager.ClaimPartitionLease(
			ctx, cfg.Domain, cfg.PartitionID, cfg.PartitionCount, cfg.LeaseOwner, cfg.LeaseTTL,
		)
		if err != nil || !claimed {
			return worker.PartitionProcessResult{LeaseAcquired: claimed}, err
		}
		defer func() {
			_ = leaseManager.ReleasePartitionLease(
				context.Background(), cfg.Domain, cfg.PartitionID, cfg.PartitionCount, cfg.LeaseOwner,
			)
		}()
		if _, err := edges.WriteEdges(ctx, cfg.Domain, nil, "proof-negative-control"); err != nil {
			return worker.PartitionProcessResult{LeaseAcquired: true}, err
		}
		return worker.PartitionProcessResult{LeaseAcquired: true}, nil
	}

	_, err := runSharedProjectionHeartbeatProof(context.Background(), heartbeatProofConfig{
		Domain:             "platform_infra",
		PartitionID:        0,
		PartitionCount:     1,
		OriginalOwner:      "worker-original",
		RivalOwner:         "worker-rival",
		LeaseTTL:           120 * time.Millisecond,
		RivalPollInterval:  15 * time.Millisecond,
		TargetRenewals:     2,
		StartupTimeout:     2 * time.Second,
		SafetyTimeout:      3 * time.Second,
		ExpiryBuffer:       15 * time.Millisecond,
		WorkerLeaseManager: store,
		RivalLeaseManager:  store,
		ReadLeaseSnapshot:  store.Snapshot,
		RunPartition:       noHeartbeatCycle,
	})
	if !errors.Is(err, errHeartbeatProofRivalStoleLease) {
		t.Fatalf("error = %v, want %v", err, errHeartbeatProofRivalStoleLease)
	}
	snap, snapErr := store.Snapshot(context.Background())
	if snapErr != nil {
		t.Fatalf("Snapshot() error = %v", snapErr)
	}
	if !snap.HasOwner || snap.Owner != "worker-rival" {
		t.Fatalf("post-steal lease owner = %q (valid=%t), want %q", snap.Owner, snap.HasOwner, "worker-rival")
	}
}

type stubObserverLeaseManager struct {
	claimFn   func(owner string) (bool, error)
	released  int
	lastOwner string
}

func (s *stubObserverLeaseManager) ClaimPartitionLease(
	_ context.Context,
	_ string,
	_, _ int,
	leaseOwner string,
	_ time.Duration,
) (bool, error) {
	return s.claimFn(leaseOwner)
}

func (s *stubObserverLeaseManager) ReleasePartitionLease(
	_ context.Context,
	_ string,
	_, _ int,
	leaseOwner string,
) error {
	s.released++
	s.lastOwner = leaseOwner
	return nil
}

func TestSharedProjectionHeartbeatProofObserverCountsOnlyOriginalRenewals(t *testing.T) {
	errDB := errors.New("db unavailable")
	var nextClaimed bool
	var nextErr error
	inner := &stubObserverLeaseManager{
		claimFn: func(string) (bool, error) {
			return nextClaimed, nextErr
		},
	}

	obs := newHeartbeatProofLeaseObserver(inner, "worker-original", 2)
	ctx := context.Background()

	assertNotReached := func(step string) {
		t.Helper()
		select {
		case <-obs.renewalsReached:
			t.Fatalf("%s: renewalsReached closed prematurely (renewals=%d)", step, obs.Renewals())
		default:
		}
	}

	// Rival success is ignored.
	nextClaimed, nextErr = true, nil
	if claimed, err := obs.ClaimPartitionLease(ctx, "d", 0, 1, "worker-rival", time.Second); err != nil || !claimed {
		t.Fatalf("rival claim = (%t, %v), want (true, nil)", claimed, err)
	}
	if obs.Renewals() != 0 {
		t.Fatalf("renewals after rival claim = %d, want 0", obs.Renewals())
	}
	assertNotReached("after rival claim")

	// Rejected original claim is ignored.
	nextClaimed, nextErr = false, nil
	if claimed, err := obs.ClaimPartitionLease(ctx, "d", 0, 1, "worker-original", time.Second); err != nil || claimed {
		t.Fatalf("rejected original claim = (%t, %v), want (false, nil)", claimed, err)
	}
	if obs.Renewals() != 0 {
		t.Fatalf("renewals after rejected claim = %d, want 0", obs.Renewals())
	}
	assertNotReached("after rejected original claim")

	// Errored original claim is ignored.
	nextClaimed, nextErr = true, errDB
	if _, err := obs.ClaimPartitionLease(ctx, "d", 0, 1, "worker-original", time.Second); !errors.Is(err, errDB) {
		t.Fatalf("errored original claim err = %v, want %v", err, errDB)
	}
	if obs.Renewals() != 0 {
		t.Fatalf("renewals after errored claim = %d, want 0", obs.Renewals())
	}
	assertNotReached("after errored original claim")

	// Initial successful original claim sets originalClaims=1, renewals=0.
	nextClaimed, nextErr = true, nil
	if claimed, err := obs.ClaimPartitionLease(ctx, "d", 0, 1, "worker-original", time.Second); err != nil || !claimed {
		t.Fatalf("initial original claim = (%t, %v), want (true, nil)", claimed, err)
	}
	if obs.Renewals() != 0 {
		t.Fatalf("renewals after initial original claim = %d, want 0", obs.Renewals())
	}
	assertNotReached("after initial original claim")

	// First renewal -> renewals=1.
	if claimed, err := obs.ClaimPartitionLease(ctx, "d", 0, 1, "worker-original", time.Second); err != nil || !claimed {
		t.Fatalf("first renewal = (%t, %v), want (true, nil)", claimed, err)
	}
	if obs.Renewals() != 1 {
		t.Fatalf("renewals after first renewal = %d, want 1", obs.Renewals())
	}
	assertNotReached("after first renewal")

	// Failed/rival claims between renewals do not advance count.
	nextClaimed, nextErr = false, nil
	_, _ = obs.ClaimPartitionLease(ctx, "d", 0, 1, "worker-original", time.Second)
	nextClaimed, nextErr = true, nil
	_, _ = obs.ClaimPartitionLease(ctx, "d", 0, 1, "worker-rival", time.Second)
	if obs.Renewals() != 1 {
		t.Fatalf("renewals after failed+rival claims = %d, want 1", obs.Renewals())
	}
	assertNotReached("after failed+rival claims")

	// Second renewal -> renewals=2, closes renewalsReached.
	nextClaimed, nextErr = true, nil
	if claimed, err := obs.ClaimPartitionLease(ctx, "d", 0, 1, "worker-original", time.Second); err != nil || !claimed {
		t.Fatalf("second renewal = (%t, %v), want (true, nil)", claimed, err)
	}
	if obs.Renewals() != 2 {
		t.Fatalf("renewals after second renewal = %d, want 2", obs.Renewals())
	}
	select {
	case <-obs.renewalsReached:
	default:
		t.Fatal("renewalsReached was not closed after reaching targetRenewals=2")
	}

	// Third renewal increments safely without panicking on double-close.
	if claimed, err := obs.ClaimPartitionLease(ctx, "d", 0, 1, "worker-original", time.Second); err != nil || !claimed {
		t.Fatalf("third renewal = (%t, %v), want (true, nil)", claimed, err)
	}
	if obs.Renewals() != 3 {
		t.Fatalf("renewals after third renewal = %d, want 3", obs.Renewals())
	}

	if err := obs.ReleasePartitionLease(ctx, "d", 0, 1, "worker-original"); err != nil {
		t.Fatalf("ReleasePartitionLease() error = %v", err)
	}
	if inner.released != 1 || inner.lastOwner != "worker-original" {
		t.Fatalf("inner release = (%d, %q), want (1, %q)", inner.released, inner.lastOwner, "worker-original")
	}
}

func TestSharedProjectionHeartbeatProofPropagatesRivalError(t *testing.T) {
	errInjectedDB := errors.New("connection reset by peer")
	store := &inMemoryHeartbeatLeaseStore{
		originalOwner: "worker-original",
		rivalOwner:    "worker-rival",
		rivalErr:      errInjectedDB,
	}

	start := time.Now()
	_, err := runSharedProjectionHeartbeatProof(context.Background(), heartbeatProofConfig{
		Domain:             "platform_infra",
		PartitionID:        0,
		PartitionCount:     1,
		OriginalOwner:      "worker-original",
		RivalOwner:         "worker-rival",
		LeaseTTL:           200 * time.Millisecond,
		RivalPollInterval:  15 * time.Millisecond,
		TargetRenewals:     2,
		StartupTimeout:     2 * time.Second,
		SafetyTimeout:      5 * time.Second,
		ExpiryBuffer:       15 * time.Millisecond,
		WorkerLeaseManager: store,
		RivalLeaseManager:  store,
		ReadLeaseSnapshot:  store.Snapshot,
	})
	if !errors.Is(err, errHeartbeatProofRivalError) {
		t.Fatalf("error = %v, want %v", err, errHeartbeatProofRivalError)
	}
	if !errors.Is(err, errInjectedDB) {
		t.Fatalf("error = %v, want wrapped %v", err, errInjectedDB)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("rival error took %s to surface, want prompt failure", elapsed)
	}
}

type erroringIntentReader struct {
	err error
}

func (r *erroringIntentReader) ListPendingDomainIntents(context.Context, string, int) ([]sharedintent.Row, error) {
	return nil, r.err
}

func (r *erroringIntentReader) MarkIntentsCompleted(context.Context, []string, time.Time) (int64, error) {
	return 0, nil
}

func TestSharedProjectionHeartbeatProofFailsPromptlyOnEarlyWorkerExit(t *testing.T) {
	t.Run("claim_rejected", func(t *testing.T) {
		store := &inMemoryHeartbeatLeaseStore{
			originalOwner:        "worker-original",
			rivalOwner:           "worker-rival",
			rejectOriginalClaims: true,
		}

		start := time.Now()
		_, err := runSharedProjectionHeartbeatProof(context.Background(), heartbeatProofConfig{
			Domain:             "platform_infra",
			PartitionID:        0,
			PartitionCount:     1,
			OriginalOwner:      "worker-original",
			RivalOwner:         "worker-rival",
			LeaseTTL:           200 * time.Millisecond,
			RivalPollInterval:  15 * time.Millisecond,
			TargetRenewals:     2,
			StartupTimeout:     5 * time.Second,
			SafetyTimeout:      5 * time.Second,
			ExpiryBuffer:       15 * time.Millisecond,
			WorkerLeaseManager: store,
			RivalLeaseManager:  store,
			ReadLeaseSnapshot:  store.Snapshot,
		})
		if !errors.Is(err, errHeartbeatProofEarlyExit) {
			t.Fatalf("error = %v, want %v", err, errHeartbeatProofEarlyExit)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("early exit took %s, want prompt failure without waiting for StartupTimeout", elapsed)
		}
		if got := store.RivalCalls(); got != 0 {
			t.Fatalf("rival made %d calls on early worker exit, want 0", got)
		}
	})

	t.Run("select_error", func(t *testing.T) {
		errSelect := errors.New("select pending intents failed")
		store := &inMemoryHeartbeatLeaseStore{
			originalOwner: "worker-original",
			rivalOwner:    "worker-rival",
		}

		start := time.Now()
		_, err := runSharedProjectionHeartbeatProof(context.Background(), heartbeatProofConfig{
			Domain:             "platform_infra",
			PartitionID:        0,
			PartitionCount:     1,
			OriginalOwner:      "worker-original",
			RivalOwner:         "worker-rival",
			LeaseTTL:           200 * time.Millisecond,
			RivalPollInterval:  15 * time.Millisecond,
			TargetRenewals:     2,
			StartupTimeout:     5 * time.Second,
			SafetyTimeout:      5 * time.Second,
			ExpiryBuffer:       15 * time.Millisecond,
			WorkerLeaseManager: store,
			RivalLeaseManager:  store,
			Reader:             &erroringIntentReader{err: errSelect},
			ReadLeaseSnapshot:  store.Snapshot,
		})
		if !errors.Is(err, errHeartbeatProofEarlyExit) {
			t.Fatalf("error = %v, want %v", err, errHeartbeatProofEarlyExit)
		}
		if !errors.Is(err, errSelect) {
			t.Fatalf("error = %v, want wrapped %v", err, errSelect)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("early exit took %s, want prompt failure without waiting for StartupTimeout", elapsed)
		}
		if got := store.RivalCalls(); got != 0 {
			t.Fatalf("rival made %d calls on early worker exit, want 0", got)
		}
	})
}

func TestSharedProjectionHeartbeatProofFailsClosedOnSafetyTimeout(t *testing.T) {
	store := &inMemoryHeartbeatLeaseStore{
		originalOwner: "worker-original",
		rivalOwner:    "worker-rival",
	}

	start := time.Now()
	_, err := runSharedProjectionHeartbeatProof(context.Background(), heartbeatProofConfig{
		Domain:             "platform_infra",
		PartitionID:        0,
		PartitionCount:     1,
		OriginalOwner:      "worker-original",
		RivalOwner:         "worker-rival",
		LeaseTTL:           600 * time.Millisecond,
		RivalPollInterval:  20 * time.Millisecond,
		TargetRenewals:     10,
		StartupTimeout:     2 * time.Second,
		SafetyTimeout:      120 * time.Millisecond,
		ExpiryBuffer:       15 * time.Millisecond,
		WorkerLeaseManager: store,
		RivalLeaseManager:  store,
		ReadLeaseSnapshot:  store.Snapshot,
	})
	if !errors.Is(err, errHeartbeatProofSafetyTimeout) {
		t.Fatalf("error = %v, want %v", err, errHeartbeatProofSafetyTimeout)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("safety timeout took %s, want prompt fail-closed exit", elapsed)
	}
}
