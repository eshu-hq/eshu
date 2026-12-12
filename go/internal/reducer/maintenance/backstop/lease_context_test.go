// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

var errAmbiguousBackstopClaim = errors.New("claim committed then connection dropped")

// leaseContextStore records, per claim, the claim context's error on
// entry, whether it has a deadline, and its error after claimFn returns.
// claimFn may cancel the caller's parent context mid-claim, so the exit
// error shows whether the claim context survives that cancellation
// (#12560).
type leaseContextStore struct {
	mu             sync.Mutex
	claimCtxErrs   []error
	claimDeadline  []bool
	claimExitErrs  []error
	releaseCtxErrs []error
	releases       int
	calls          []leaseCall
	claimFn        func(ctx context.Context, call int) (bool, error)
	releaseFn      func()
	releaseErr     error
}

func (s *leaseContextStore) ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string, _ time.Duration) (bool, error) {
	s.mu.Lock()
	s.calls = append(s.calls, newLeaseCall(ctx, false, domain, partitionID, partitionCount, owner))
	call := len(s.claimCtxErrs) + 1
	s.claimCtxErrs = append(s.claimCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	s.claimDeadline = append(s.claimDeadline, ok)
	fn := s.claimFn
	s.mu.Unlock()
	granted, err := true, error(nil)
	if fn != nil {
		granted, err = fn(ctx, call)
	}
	s.mu.Lock()
	s.claimExitErrs = append(s.claimExitErrs, ctx.Err())
	s.mu.Unlock()
	return granted, err
}

func (s *leaseContextStore) ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string) error {
	s.mu.Lock()
	s.calls = append(s.calls, newLeaseCall(ctx, true, domain, partitionID, partitionCount, owner))
	s.releases++
	s.releaseCtxErrs = append(s.releaseCtxErrs, ctx.Err())
	fn := s.releaseFn
	err := s.releaseErr
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
	return err
}

// leaseCalls returns every claim, renewal, and release recorded so far.
func (s *leaseContextStore) leaseCalls() []leaseCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]leaseCall(nil), s.calls...)
}

func (s *leaseContextStore) snapshot() (claimErrs []error, claimDL []bool, claimExit []error, releases int, relErrs []error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claimCtxErrs, s.claimDeadline, s.claimExitErrs, s.releases, s.releaseCtxErrs
}

// cancelParentOnCall cancels the caller's parent context during claim
// number call, then reports the claim context's own state.
func cancelParentOnCall(cancel func(), call int) func(context.Context, int) (bool, error) {
	return func(ctx context.Context, n int) (bool, error) {
		if n == call {
			cancel()
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return true, nil
	}
}

func leaseContextRunner(store *fakeBackstopStore, leases *leaseContextStore, ttl time.Duration) *Runner {
	if store == nil {
		store = &fakeBackstopStore{}
	}
	return &Runner{Store: store, LeaseStore: leases, Config: Config{Owner: "o-1", ShardCount: 2, Workers: 1, LeaseTTL: ttl}}
}

func TestBackstopReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextStore{claimFn: func(context.Context, int) (bool, error) { return true, errAmbiguousBackstopClaim }}
	runner := leaseContextRunner(nil, leases, time.Minute)
	err := runner.runShard(context.Background(), runner.Config.withDefaults(), CorpusState{}, 1)
	if !errors.Is(err, errAmbiguousBackstopClaim) {
		t.Fatalf("runShard() error = %v, want claim error", err)
	}
	if _, _, _, releases, _ := leases.snapshot(); releases != 1 {
		t.Fatalf("releases = %d, want 1 after granted-with-error claim (#12560)", releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestBackstopClaimSurvivesShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextStore{claimFn: cancelParentOnCall(cancel, 1)}
	runner := leaseContextRunner(nil, leases, time.Minute)
	_ = runner.runShard(ctx, runner.Config.withDefaults(), CorpusState{}, 1)
	claimErrs, claimDL, claimExit, releases, relErrs := leases.snapshot()
	if len(claimErrs) == 0 || claimErrs[0] != nil || claimExit[0] != nil || !claimDL[0] {
		t.Fatalf("claim ctx entry errs=%v exit errs=%v deadlines=%v, want the first claim bounded and outliving the shutdown cancel (#12560)", claimErrs, claimExit, claimDL)
	}
	if releases != 1 || relErrs[0] != nil {
		t.Fatalf("releases=%d relErrs=%v, want one live release", releases, relErrs)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestBackstopStartsNoClaimAfterShutdown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	leases := &leaseContextStore{}
	runner := leaseContextRunner(nil, leases, time.Minute)
	err := runner.runShard(ctx, runner.Config.withDefaults(), CorpusState{}, 1)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "claim shard lease") {
		t.Fatalf("runShard() error = %v, want context.Canceled wrapped as a claim shard lease error", err)
	}
	if claimErrs, _, _, releases, _ := leases.snapshot(); len(claimErrs) != 0 || releases != 0 {
		t.Fatalf("claims=%d releases=%d after shutdown, want 0 and 0 (#12560)", len(claimErrs), releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestBackstopHeartbeatRenewalSurvivesStopCancel(t *testing.T) {
	t.Parallel()
	workCtx, cancelWork := context.WithCancelCause(context.Background())
	defer cancelWork(nil)
	renewed := make(chan struct{})
	var once sync.Once
	cancelOnRenewal := cancelParentOnCall(func() { cancelWork(nil) }, 1)
	leases := &leaseContextStore{claimFn: func(ctx context.Context, call int) (bool, error) {
		defer once.Do(func() { close(renewed) })
		return cancelOnRenewal(ctx, call)
	}}
	runner := leaseContextRunner(nil, leases, 20*time.Millisecond)
	stop := runner.startShardHeartbeat(workCtx, cancelWork, runner.Config.withDefaults(), 1)
	select {
	case <-renewed:
	case <-time.After(5 * time.Second):
		t.Fatal("heartbeat renewal never ran")
	}
	if err := stop(); err != nil {
		t.Fatalf("stop() error = %v, want nil", err)
	}
	claimErrs, claimDL, claimExit, _, _ := leases.snapshot()
	if len(claimErrs) == 0 {
		t.Fatal("no renewal recorded")
	}
	for i := range claimErrs {
		if claimExit[i] != nil || !claimDL[i] {
			t.Fatalf("renewal %d ctx exit err=%v deadline=%v, want a bounded context that outlives the shutdown cancel (#12560)", i, claimExit[i], claimDL[i])
		}
	}
	if cause := context.Cause(workCtx); errors.Is(cause, ErrLeaseLost) {
		t.Fatalf("work cause = %v, want no lease loss from a renewal that outlived the shutdown cancel", cause)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestBackstopHeartbeatStartsNoRenewalAfterStop pins the tick-plus-stop
// recheck: each trial starts the heartbeat with its stop already requested
// and a tick already pending, so both select cases are ready. select picks
// among ready cases at random, so without the recheck each trial renews
// after stop with probability 1/2; the correct code never does.
func TestBackstopHeartbeatStartsNoRenewalAfterStop(t *testing.T) {
	t.Parallel()
	const trials = 64
	for trial := range trials {
		workCtx, cancelWork := context.WithCancelCause(context.Background())
		cancelWork(nil)
		ticks := make(chan time.Time, 1)
		ticks <- time.Time{}
		leases := &leaseContextStore{}
		runner := leaseContextRunner(nil, leases, time.Minute)
		runner.heartbeatTicks = ticks
		if err := runner.startShardHeartbeat(workCtx, cancelWork, runner.Config.withDefaults(), 1)(); err != nil {
			t.Fatalf("trial %d: stop() error = %v, want nil", trial, err)
		}
		if claimErrs, _, _, _, _ := leases.snapshot(); len(claimErrs) != 0 {
			t.Fatalf("trial %d: %d renewal(s) started after stop, want 0 (#12560)", trial, len(claimErrs))
		}
		assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
	}
}

// TestBackstopStopsHeartbeatBeforeRelease pins the heartbeat/release order
// (#12560). Every normal return stops the heartbeat itself, so the
// deferred stop-then-release order matters when the shard work panics:
// the store waits for a renewal to be in flight and then panics. The
// renewal is held until the release runs or 300ms pass, so a release that
// does not wait for the heartbeat to stop lands within that window.
func TestBackstopStopsHeartbeatBeforeRelease(t *testing.T) {
	t.Parallel()
	for _, panics := range []bool{false, true} {
		assertBackstopHeartbeatStopsBeforeRelease(t, panics)
	}
}

func assertBackstopHeartbeatStopsBeforeRelease(t *testing.T, panics bool) {
	t.Helper()
	renewalStarted := make(chan struct{})
	gate := make(chan struct{})
	var startOnce, gateOnce sync.Once
	var mu sync.Mutex
	inFlight, releasedDuringRenewal := false, false
	leases := &leaseContextStore{
		claimFn: func(_ context.Context, call int) (bool, error) {
			if call == 1 {
				return true, nil
			}
			mu.Lock()
			inFlight = true
			mu.Unlock()
			startOnce.Do(func() { close(renewalStarted) })
			select {
			case <-gate:
			case <-time.After(300 * time.Millisecond):
			}
			mu.Lock()
			inFlight = false
			mu.Unlock()
			return true, nil
		},
		releaseFn: func() {
			mu.Lock()
			releasedDuringRenewal = releasedDuringRenewal || inFlight
			mu.Unlock()
			gateOnce.Do(func() { close(gate) })
		},
	}
	store := &fakeBackstopStore{onLoadStart: func(context.Context) {
		<-renewalStarted
		if panics {
			panic("shard store panicked")
		}
	}}
	runner := leaseContextRunner(store, leases, 2*time.Millisecond)
	func() {
		defer func() {
			if r := recover(); r != nil && !panics {
				t.Fatalf("unexpected panic: %v", r)
			}
		}()
		_ = runner.runShard(context.Background(), runner.Config.withDefaults(), CorpusState{}, 1)
	}()
	mu.Lock()
	defer mu.Unlock()
	if releasedDuringRenewal {
		t.Fatalf("panics=%v: release ran while a heartbeat renewal was in flight; the heartbeat must stop before the release (#12560)", panics)
	}
	if _, _, _, releases, _ := leases.snapshot(); releases != 1 {
		t.Fatalf("panics=%v: releases = %d, want 1", panics, releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestBackstopReleaseWarnUsesDomainKey pins both the release-failure WARN
// schema and the lease-lost WARN schema: both use domain and lease_owner
// (not lease_domain or owner), and release failures carry shard/partition
// fields, error, release_trigger, and claim_error on claim-error releases
// (#12560).
func TestBackstopReleaseWarnUsesDomainKey(t *testing.T) {
	t.Parallel()
	releaseErr := errors.New("postgres release failed")

	t.Run("release_claim_error", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextStore{
			claimFn:    func(context.Context, int) (bool, error) { return true, errAmbiguousBackstopClaim },
			releaseErr: releaseErr,
		}
		var logs bytes.Buffer
		runner := leaseContextRunner(nil, leases, time.Minute)
		runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
		err := runner.runShard(context.Background(), runner.Config.withDefaults(), CorpusState{}, 1)
		if !errors.Is(err, errAmbiguousBackstopClaim) {
			t.Fatalf("runShard() error = %v, want claim error", err)
		}
		var entry map[string]any
		if decErr := json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &entry); decErr != nil {
			t.Fatalf("decode release WARN JSON %q: %v", logs.String(), decErr)
		}
		if got := entry["domain"]; got != LeaseDomain {
			t.Fatalf("domain = %v, want %q", got, LeaseDomain)
		}
		if _, hasOldKey := entry["lease_domain"]; hasOldKey {
			t.Fatalf("release WARN still carries lease_domain: %v", entry)
		}
		if got := entry["shard_id"]; got != float64(1) {
			t.Fatalf("shard_id = %v, want 1", got)
		}
		if got := entry["partition_id"]; got != float64(1) {
			t.Fatalf("partition_id = %v, want 1", got)
		}
		if got := entry["partition_count"]; got != float64(2) {
			t.Fatalf("partition_count = %v, want 2", got)
		}
		if got := entry["lease_owner"]; got != "o-1" {
			t.Fatalf("lease_owner = %v, want o-1", got)
		}
		if got, _ := entry["error"].(string); !strings.Contains(got, releaseErr.Error()) {
			t.Fatalf("error = %q, want %q", got, releaseErr.Error())
		}
		if got := entry["release_trigger"]; got != "claim_error" {
			t.Fatalf("release_trigger = %v, want claim_error", got)
		}
		claimErrStr, _ := entry["claim_error"].(string)
		if !strings.Contains(claimErrStr, errAmbiguousBackstopClaim.Error()) {
			t.Fatalf("claim_error = %q, want %q", claimErrStr, errAmbiguousBackstopClaim.Error())
		}
	})

	t.Run("release_cycle_exit", func(t *testing.T) {
		t.Parallel()
		leases := &leaseContextStore{releaseErr: releaseErr}
		var logs bytes.Buffer
		runner := leaseContextRunner(nil, leases, time.Minute)
		runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
		if err := runner.runShard(context.Background(), runner.Config.withDefaults(), CorpusState{}, 1); err != nil {
			t.Fatalf("runShard() error = %v, want nil", err)
		}
		var entry map[string]any
		if decErr := json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &entry); decErr != nil {
			t.Fatalf("decode release WARN JSON %q: %v", logs.String(), decErr)
		}
		if got := entry["domain"]; got != LeaseDomain {
			t.Fatalf("domain = %v, want %q", got, LeaseDomain)
		}
		if got := entry["lease_owner"]; got != "o-1" {
			t.Fatalf("lease_owner = %v, want o-1", got)
		}
		if got := entry["release_trigger"]; got != "cycle_exit" {
			t.Fatalf("release_trigger = %v, want cycle_exit", got)
		}
		if _, hasClaimErr := entry["claim_error"]; hasClaimErr {
			t.Fatalf("cycle_exit release WARN unexpectedly carries claim_error: %v", entry)
		}
	})

	t.Run("lease_lost_warn", func(t *testing.T) {
		t.Parallel()
		workCtx, cancelWork := context.WithCancelCause(context.Background())
		defer cancelWork(nil)
		ticks := make(chan time.Time, 1)
		ticks <- time.Now()
		leases := &leaseContextStore{
			claimFn: func(context.Context, int) (bool, error) { return false, nil },
		}
		var logs bytes.Buffer
		runner := leaseContextRunner(nil, leases, time.Minute)
		runner.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
		runner.heartbeatTicks = ticks
		stop := runner.startShardHeartbeat(workCtx, cancelWork, runner.Config.withDefaults(), 1)
		<-workCtx.Done()
		if err := stop(); !errors.Is(err, ErrLeaseLost) {
			t.Fatalf("stop() error = %v, want ErrLeaseLost", err)
		}
		var entry map[string]any
		if decErr := json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &entry); decErr != nil {
			t.Fatalf("decode lease-lost WARN JSON %q: %v", logs.String(), decErr)
		}
		if got := entry["event_name"]; got != "relationship_backstop.lease_lost" {
			t.Fatalf("event_name = %v, want relationship_backstop.lease_lost", got)
		}
		if got := entry["domain"]; got != LeaseDomain {
			t.Fatalf("domain = %v, want %q", got, LeaseDomain)
		}
		if _, hasOldKey := entry["lease_domain"]; hasOldKey {
			t.Fatalf("lease-lost WARN still carries lease_domain: %v", entry)
		}
		if got := entry["lease_owner"]; got != "o-1" {
			t.Fatalf("lease_owner = %v, want o-1", got)
		}
		if _, hasOldKey := entry["owner"]; hasOldKey {
			t.Fatalf("lease-lost WARN still carries owner: %v", entry)
		}
		if got := entry["shard_id"]; got != float64(1) {
			t.Fatalf("shard_id = %v, want 1", got)
		}
	})
}
