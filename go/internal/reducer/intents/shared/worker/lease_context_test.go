// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package worker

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

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

var errAmbiguousWorkerClaim = errors.New("claim committed then connection dropped")

// leaseContextRecorder records, per claim, the claim context's error on
// entry, whether it has a deadline, and its error after claimFn returns.
// claimFn may cancel the caller's parent context mid-claim, so the exit
// error shows whether the claim context survives that cancellation
// (#12560): with a cancellable claim context the exit error is Canceled.
type leaseContextRecorder struct {
	mu             sync.Mutex
	claimCtxErrs   []error
	claimDeadline  []bool
	claimExitErrs  []error
	releaseCtxErrs []error
	releaseDeadln  []bool
	releases       int
	calls          []leaseCall
	claimFn        func(ctx context.Context, call int) (bool, error)
	releaseFn      func()
	releaseErr     error
}

func (r *leaseContextRecorder) ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string, _ time.Duration) (bool, error) {
	r.mu.Lock()
	r.calls = append(r.calls, newLeaseCall(ctx, false, domain, partitionID, partitionCount, owner))
	call := len(r.claimCtxErrs) + 1
	r.claimCtxErrs = append(r.claimCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	r.claimDeadline = append(r.claimDeadline, ok)
	fn := r.claimFn
	r.mu.Unlock()
	granted, err := true, error(nil)
	if fn != nil {
		granted, err = fn(ctx, call)
	}
	r.mu.Lock()
	r.claimExitErrs = append(r.claimExitErrs, ctx.Err())
	r.mu.Unlock()
	return granted, err
}

func (r *leaseContextRecorder) ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string) error {
	r.mu.Lock()
	r.calls = append(r.calls, newLeaseCall(ctx, true, domain, partitionID, partitionCount, owner))
	r.releases++
	r.releaseCtxErrs = append(r.releaseCtxErrs, ctx.Err())
	_, ok := ctx.Deadline()
	r.releaseDeadln = append(r.releaseDeadln, ok)
	fn := r.releaseFn
	err := r.releaseErr
	r.mu.Unlock()
	if fn != nil {
		fn()
	}
	return err
}

// leaseCalls returns every claim, renewal, and release recorded so far.
func (r *leaseContextRecorder) leaseCalls() []leaseCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]leaseCall(nil), r.calls...)
}

func (r *leaseContextRecorder) snapshot() (claimErrs []error, claimDL []bool, claimExit []error, releases int, relErrs []error, relDL []bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.claimCtxErrs, r.claimDeadline, r.claimExitErrs, r.releases, r.releaseCtxErrs, r.releaseDeadln
}

// cancelParentOnCall cancels the caller's parent context during claim
// number call, then reports the claim context's own state: a claim
// context that inherits cancellation fails, one that survives it is
// granted.
func cancelParentOnCall(cancel context.CancelFunc, call int) func(context.Context, int) (bool, error) {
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

func leaseContextConfig(ttl time.Duration) PartitionProcessorConfig {
	return PartitionProcessorConfig{
		Domain: string(reducercontract.DomainHandlesRoute), PartitionID: 1, PartitionCount: 2,
		LeaseOwner: "w-1", LeaseTTL: ttl, BatchLimit: 10,
	}
}

func processLeaseContextPartition(ctx context.Context, leases *leaseContextRecorder, reader IntentReader, cfg PartitionProcessorConfig) (PartitionProcessResult, error) {
	return ProcessPartitionOnce(ctx, time.Now().UTC(), cfg, leases, reader, &fakeEdgeWriter{}, acceptedGenerationFixed("gen-1", true), nil, nil, nil, nil, nil, nil, nil)
}

func TestProcessPartitionOnceReleasesOnGrantedClaimError(t *testing.T) {
	t.Parallel()
	leases := &leaseContextRecorder{claimFn: func(context.Context, int) (bool, error) { return true, errAmbiguousWorkerClaim }}
	_, err := processLeaseContextPartition(context.Background(), leases, &fakeSharedIntentReader{}, leaseContextConfig(time.Minute))
	if !errors.Is(err, errAmbiguousWorkerClaim) {
		t.Fatalf("ProcessPartitionOnce() error = %v, want claim error", err)
	}
	_, _, _, releases, relErrs, _ := leases.snapshot()
	if releases != 1 {
		t.Fatalf("releases = %d, want 1: a claim can return granted=true with an error, so every claim error needs a release (#12560)", releases)
	}
	if relErrs[0] != nil {
		t.Fatalf("release ctx err = %v, want live context", relErrs[0])
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestProcessPartitionOnceClaimSurvivesShutdownCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leases := &leaseContextRecorder{claimFn: cancelParentOnCall(cancel, 1)}
	result, _ := processLeaseContextPartition(ctx, leases, &fakeSharedIntentReader{}, leaseContextConfig(time.Minute))
	claimErrs, claimDL, claimExit, releases, relErrs, relDL := leases.snapshot()
	if len(claimErrs) == 0 || claimErrs[0] != nil || claimExit[0] != nil {
		t.Fatalf("claim ctx entry errs=%v exit errs=%v, want the first claim to outlive the shutdown cancel it saw (#12560)", claimErrs, claimExit)
	}
	if !result.LeaseAcquired {
		t.Fatal("LeaseAcquired = false, want the claim granted despite the shutdown cancel")
	}
	if !claimDL[0] {
		t.Fatal("claim ctx has no deadline, want the 10s claim bound")
	}
	if releases != 1 || relErrs[0] != nil || !relDL[0] {
		t.Fatalf("releases=%d relErrs=%v relDL=%v, want one bounded release on a live context", releases, relErrs, relDL)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestProcessPartitionOnceStartsNoClaimAfterShutdown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	leases := &leaseContextRecorder{}
	_, err := processLeaseContextPartition(ctx, leases, &fakeSharedIntentReader{}, leaseContextConfig(time.Minute))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ProcessPartitionOnce() error = %v, want context.Canceled", err)
	}
	claimErrs, _, _, releases, _, _ := leases.snapshot()
	if len(claimErrs) != 0 || releases != 0 {
		t.Fatalf("claims=%d releases=%d after shutdown, want 0 and 0: the claim ignores cancellation, so none may start (#12560)", len(claimErrs), releases)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

func TestSharedProjectionHeartbeatRenewalSurvivesStopCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	renewed := make(chan struct{})
	var once sync.Once
	cancelOnRenewal := cancelParentOnCall(cancel, 1)
	leases := &leaseContextRecorder{claimFn: func(claimCtx context.Context, call int) (bool, error) {
		defer once.Do(func() { close(renewed) })
		return cancelOnRenewal(claimCtx, call)
	}}
	cfg := leaseContextConfig(40 * time.Millisecond)
	_, stop := startSharedProjectionLeaseHeartbeat(ctx, cfg, leases, nil, nil)
	select {
	case <-renewed:
	case <-time.After(5 * time.Second):
		t.Fatal("heartbeat renewal never ran")
	}
	if err := stop(); err != nil {
		t.Fatalf("stop() = %v, want nil: the renewal in flight at shutdown must complete, not fail", err)
	}
	claimErrs, claimDL, claimExit, _, _, _ := leases.snapshot()
	if len(claimErrs) == 0 {
		t.Fatal("no renewal recorded")
	}
	for i := range claimErrs {
		if claimExit[i] != nil {
			t.Fatalf("renewal %d ctx err after shutdown cancel = %v, want live bounded context (#12560)", i, claimExit[i])
		}
		if !claimDL[i] {
			t.Fatalf("renewal %d has no deadline, want bounded claim context", i)
		}
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// heartbeatObservers returns telemetry instruments on a manual reader and a
// logger writing to a buffer, so a test can assert what the heartbeat
// reported as missed.
func heartbeatObservers(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader, *slog.Logger, *bytes.Buffer) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	var logs bytes.Buffer
	return inst, reader, slog.New(slog.NewTextHandler(&logs, nil)), &logs
}

func heartbeatMissedTotal(t *testing.T, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok && m.Name == "eshu_dp_shared_projection_partition_heartbeat_missed_total" {
				for _, dp := range sum.DataPoints {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal(what)
	}
}

// TestSharedProjectionHeartbeatDropsRenewalErrorAfterStop holds a renewal in
// flight, stops the heartbeat, then fails the renewal. The cycle has
// finished and its owner-scoped release follows, so the late failure must
// not surface as a missed heartbeat, an ERROR log, or a stop() error.
func TestSharedProjectionHeartbeatDropsRenewalErrorAfterStop(t *testing.T) {
	t.Parallel()
	inst, reader, logger, logs := heartbeatObservers(t)
	started, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	leases := &leaseContextRecorder{claimFn: func(context.Context, int) (bool, error) {
		once.Do(func() { close(started) })
		<-gate
		return false, context.DeadlineExceeded
	}}
	hbCtx, stop := startSharedProjectionLeaseHeartbeat(context.Background(), leaseContextConfig(2*time.Millisecond), leases, inst, logger)
	waitClosed(t, started, "heartbeat renewal never started")
	stopErr := make(chan error, 1)
	go func() { stopErr <- stop() }()
	waitClosed(t, hbCtx.Done(), "stop() did not cancel the heartbeat context")
	close(gate)
	select {
	case err := <-stopErr:
		if err != nil {
			t.Fatalf("stop() = %v, want nil: a renewal that fails after stop belongs to a finished cycle", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stop() did not return")
	}
	if got := heartbeatMissedTotal(t, reader); got != 0 {
		t.Fatalf("heartbeat missed = %d, want 0 for a renewal that failed after stop", got)
	}
	if strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("logs = %q, want no ERROR for a renewal that failed after stop", logs.String())
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestSharedProjectionHeartbeatReportsRenewalErrorBeforeStop is the positive
// pair: a renewal that fails while the cycle is still running is reported.
func TestSharedProjectionHeartbeatReportsRenewalErrorBeforeStop(t *testing.T) {
	t.Parallel()
	inst, reader, logger, logs := heartbeatObservers(t)
	leases := &leaseContextRecorder{claimFn: func(context.Context, int) (bool, error) {
		return false, context.DeadlineExceeded
	}}
	hbCtx, stop := startSharedProjectionLeaseHeartbeat(context.Background(), leaseContextConfig(2*time.Millisecond), leases, inst, logger)
	waitClosed(t, hbCtx.Done(), "a failed renewal did not cancel the heartbeat context")
	if err := stop(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stop() = %v, want the renewal's DeadlineExceeded", err)
	}
	if got := heartbeatMissedTotal(t, reader); got != 1 {
		t.Fatalf("heartbeat missed = %d, want 1", got)
	}
	if !strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("logs = %q, want an ERROR for the failed renewal", logs.String())
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestSharedProjectionHeartbeatReportsRefusalAfterStop holds a renewal in
// flight, stops the heartbeat, then refuses the renewal. A refusal means
// another owner holds the lease: stop waits for the renewal before the
// release runs, so this owner's own release cannot cause it. The cycle's
// writes already ran without the lease, so the refusal must reach stop(),
// the missed-heartbeat counter, and the ERROR log, even after stop
// (#12560).
func TestSharedProjectionHeartbeatReportsRefusalAfterStop(t *testing.T) {
	t.Parallel()
	inst, reader, logger, logs := heartbeatObservers(t)
	started, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	leases := &leaseContextRecorder{claimFn: func(context.Context, int) (bool, error) {
		once.Do(func() { close(started) })
		<-gate
		return false, nil
	}}
	hbCtx, stop := startSharedProjectionLeaseHeartbeat(context.Background(), leaseContextConfig(2*time.Millisecond), leases, inst, logger)
	waitClosed(t, started, "heartbeat renewal never started")
	stopErr := make(chan error, 1)
	go func() { stopErr <- stop() }()
	waitClosed(t, hbCtx.Done(), "stop() did not cancel the heartbeat context")
	close(gate)
	select {
	case err := <-stopErr:
		if !errors.Is(err, errSharedProjectionLeaseHeartbeatRejected) {
			t.Fatalf("stop() = %v, want the heartbeat rejection: a refused renewal proves the lease was lost", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stop() did not return")
	}
	if got := heartbeatMissedTotal(t, reader); got != 1 {
		t.Fatalf("heartbeat missed = %d, want 1 for a renewal refused after stop", got)
	}
	if !strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("logs = %q, want an ERROR for a renewal refused after stop", logs.String())
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestSharedProjectionHeartbeatStopRepeatable pins that calling stop()
// more than once returns the same heartbeat error rather than nil on the
// second call (#12560).
func TestSharedProjectionHeartbeatStopRepeatable(t *testing.T) {
	t.Parallel()
	renewErr := errors.New("postgres renewal failed")
	leases := &leaseContextRecorder{claimFn: func(context.Context, int) (bool, error) {
		return false, renewErr
	}}
	hbCtx, stop := startSharedProjectionLeaseHeartbeat(context.Background(), leaseContextConfig(2*time.Millisecond), leases, nil, nil)
	waitClosed(t, hbCtx.Done(), "a failed renewal did not cancel the heartbeat context")
	first := stop()
	second := stop()
	if !errors.Is(first, renewErr) {
		t.Fatalf("first stop() = %v, want %v", first, renewErr)
	}
	if !errors.Is(second, renewErr) || second != first {
		t.Fatalf("second stop() = %v, want same error as first (%v)", second, first)
	}
	assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
}

// TestWorkerReleaseWarnPinKeys pins the release-failure WARN schema on both
// claim_error and cycle_exit releases (#12560).
func TestWorkerReleaseWarnPinKeys(t *testing.T) {
	t.Parallel()
	releaseErr := errors.New("postgres release failed")
	const wantMsg = "shared projection partition lease release failed; the lease may stay held until its TTL"

	for _, tc := range []struct {
		name        string
		claimFn     func(context.Context, int) (bool, error)
		wantTrigger string
		wantClaim   string
	}{
		{
			name:        "claim_error",
			claimFn:     func(context.Context, int) (bool, error) { return true, errAmbiguousWorkerClaim },
			wantTrigger: "claim_error",
			wantClaim:   errAmbiguousWorkerClaim.Error(),
		},
		{
			name:        "cycle_exit",
			wantTrigger: "cycle_exit",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			leases := &leaseContextRecorder{claimFn: tc.claimFn, releaseErr: releaseErr}
			var logs bytes.Buffer
			cfg := leaseContextConfig(time.Minute)
			cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
			_, err := processLeaseContextPartition(context.Background(), leases, &fakeSharedIntentReader{}, cfg)
			if tc.wantClaim != "" {
				if !errors.Is(err, errAmbiguousWorkerClaim) {
					t.Fatalf("ProcessPartitionOnce() error = %v, want claim error", err)
				}
			} else if err != nil {
				t.Fatalf("ProcessPartitionOnce() error = %v, want nil", err)
			}
			var entry map[string]any
			for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
				if line == "" {
					continue
				}
				var rec map[string]any
				if decErr := json.Unmarshal([]byte(line), &rec); decErr != nil {
					t.Fatalf("decode log line %q: %v", line, decErr)
				}
				if rec["msg"] == wantMsg {
					entry = rec
					break
				}
			}
			if entry == nil {
				t.Fatalf("missing release WARN %q in logs:\n%s", wantMsg, logs.String())
			}
			if got := entry["level"]; got != "WARN" {
				t.Fatalf("level = %v, want WARN", got)
			}
			if got := entry["domain"]; got != cfg.Domain {
				t.Fatalf("domain = %v, want %q", got, cfg.Domain)
			}
			if got := entry["partition_id"]; got != float64(cfg.PartitionID) {
				t.Fatalf("partition_id = %v, want %d", got, cfg.PartitionID)
			}
			if got := entry["partition_count"]; got != float64(cfg.PartitionCount) {
				t.Fatalf("partition_count = %v, want %d", got, cfg.PartitionCount)
			}
			if got := entry["lease_owner"]; got != cfg.LeaseOwner {
				t.Fatalf("lease_owner = %v, want %q", got, cfg.LeaseOwner)
			}
			if got, _ := entry["error"].(string); !strings.Contains(got, releaseErr.Error()) {
				t.Fatalf("error = %q, want %q", got, releaseErr.Error())
			}
			if got := entry["release_trigger"]; got != tc.wantTrigger {
				t.Fatalf("release_trigger = %v, want %q", got, tc.wantTrigger)
			}
			if tc.wantClaim != "" {
				if got, _ := entry["claim_error"].(string); !strings.Contains(got, tc.wantClaim) {
					t.Fatalf("claim_error = %q, want %q", got, tc.wantClaim)
				}
			} else if _, has := entry["claim_error"]; has {
				t.Fatalf("cycle_exit release WARN unexpectedly carries claim_error: %v", entry)
			}
		})
	}
}
