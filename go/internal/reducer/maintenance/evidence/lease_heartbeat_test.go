// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// heartbeatClock is a manually advanced clock shared by the maintainer and the
// test, so renewal deadlines are computed from test-controlled time.
type heartbeatClock struct {
	mu       sync.Mutex
	now      time.Time
	nowCalls int
	nowCh    chan struct{}
}

func newHeartbeatClock(start time.Time) *heartbeatClock {
	return &heartbeatClock{
		now:   start,
		nowCh: make(chan struct{}, 1),
	}
}

func (c *heartbeatClock) Now() time.Time {
	c.mu.Lock()
	c.nowCalls++
	t := c.now
	c.mu.Unlock()
	select {
	case c.nowCh <- struct{}{}:
	default:
	}
	return t
}

func (c *heartbeatClock) At() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *heartbeatClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *heartbeatClock) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nowCalls
}

func (c *heartbeatClock) WaitCalls(t *testing.T, want int) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for {
		if c.Calls() >= want {
			return
		}
		select {
		case <-c.nowCh:
		case <-deadline.C:
			t.Fatalf("heartbeatClock.Now calls = %d, want at least %d", c.Calls(), want)
		}
	}
}

// heartbeatLease grants the first claim, then hands every later claim (a
// renewal) to renewFn and reports it on renewed.
type heartbeatLease struct {
	mu       sync.Mutex
	calls    []leaseCall
	order    []string
	claims   int
	renewFn  func(ctx context.Context, n int) (bool, error)
	renewed  chan int
	released chan struct{}
}

func newHeartbeatLease(renewFn func(ctx context.Context, n int) (bool, error)) *heartbeatLease {
	return &heartbeatLease{renewFn: renewFn, renewed: make(chan int, 16), released: make(chan struct{}, 1)}
}

func (l *heartbeatLease) ClaimPartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string, _ time.Duration) (bool, error) {
	l.mu.Lock()
	l.calls = append(l.calls, newLeaseCall(ctx, false, domain, partitionID, partitionCount, owner))
	l.claims++
	n := l.claims
	fn := l.renewFn
	l.mu.Unlock()
	if n == 1 {
		l.record("claim")
		return true, nil
	}
	granted, err := true, error(nil)
	if fn != nil {
		granted, err = fn(ctx, n-1)
	}
	l.record("renew")
	l.renewed <- n - 1
	return granted, err
}

func (l *heartbeatLease) ReleasePartitionLease(ctx context.Context, domain string, partitionID, partitionCount int, owner string) error {
	l.mu.Lock()
	l.calls = append(l.calls, newLeaseCall(ctx, true, domain, partitionID, partitionCount, owner))
	l.order = append(l.order, "release")
	l.mu.Unlock()
	l.released <- struct{}{}
	return nil
}

func (l *heartbeatLease) record(op string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.order = append(l.order, op)
}

func (l *heartbeatLease) snapshot() ([]string, []leaseCall) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.order...), append([]leaseCall(nil), l.calls...)
}

// blockingRebuilder blocks the resweep until release is closed or its context
// ends, and records the context error it saw on return.
type blockingRebuilder struct {
	started chan struct{}
	release chan struct{}
	mu      sync.Mutex
	exitErr error
}

func newBlockingRebuilder() *blockingRebuilder {
	return &blockingRebuilder{started: make(chan struct{}), release: make(chan struct{})}
}

func (b *blockingRebuilder) RebuildAllCollectorEvidence(ctx context.Context, _ any) error {
	close(b.started)
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.exitErr = ctx.Err()
	return ctx.Err()
}

func (b *blockingRebuilder) ctxErr() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.exitErr
}

// heartbeatMaintainer wires a maintainer whose heartbeat ticks only when the
// test sends on ticks.
func heartbeatMaintainer(rb Rebuilder, lease LeaseManager, clock *heartbeatClock, ticks chan time.Time) Maintainer {
	return Maintainer{
		Rebuilder:    rb,
		LeaseManager: lease,
		Now:          clock.Now,
		LeaseTTL:     120 * time.Second,
		newHeartbeatTicker: func(time.Duration) (<-chan time.Time, func()) {
			return ticks, func() {}
		},
	}
}

func waitRenewal(t *testing.T, lease *heartbeatLease, want int) {
	t.Helper()
	select {
	case got := <-lease.renewed:
		if got != want {
			t.Fatalf("renewal = %d, want %d", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("renewal %d did not happen", want)
	}
}

type runOnceResult struct {
	rebuilt bool
	err     error
}

func startRunOnce(m Maintainer) <-chan runOnceResult {
	out := make(chan runOnceResult, 1)
	go func() {
		rebuilt, err := m.RunOnce(context.Background())
		out <- runOnceResult{rebuilt: rebuilt, err: err}
	}()
	return out
}

func awaitRunOnce(t *testing.T, done <-chan runOnceResult) runOnceResult {
	t.Helper()
	select {
	case res := <-done:
		return res
	case <-time.After(5 * time.Second):
		t.Fatal("RunOnce did not return")
		return runOnceResult{}
	}
}

func awaitStarted(t *testing.T, rb *blockingRebuilder, done <-chan runOnceResult) {
	t.Helper()
	select {
	case <-rb.started:
	case res := <-done:
		t.Fatalf("RunOnce returned (%v, %v) before resweep started", res.rebuilt, res.err)
	case <-time.After(2 * time.Second):
		t.Fatal("resweep did not start")
	}
}

func sendTick(t *testing.T, ticks chan<- time.Time, at time.Time, done <-chan runOnceResult) {
	t.Helper()
	select {
	case ticks <- at:
	case res := <-done:
		t.Fatalf("RunOnce returned (%v, %v) before heartbeat tick was consumed", res.rebuilt, res.err)
	case <-time.After(2 * time.Second):
		t.Fatal("heartbeat tick was not consumed")
	}
}

// TestHeartbeatRenewsLeaseThroughSlowResweep (#12925 a): a resweep that runs
// longer than LeaseTTL renews the lease every tick and completes without its
// context being cancelled, so a second replica cannot claim the lease
// mid-statement.
func TestHeartbeatRenewsLeaseThroughSlowResweep(t *testing.T) {
	t.Parallel()

	clock := newHeartbeatClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	ticks := make(chan time.Time)
	lease := newHeartbeatLease(nil)
	rb := newBlockingRebuilder()
	m := heartbeatMaintainer(rb, lease, clock, ticks)
	if got := m.heartbeatInterval(); got != 40*time.Second {
		t.Fatalf("heartbeat interval = %s, want LeaseTTL/3 = 40s", got)
	}

	done := startRunOnce(m)
	awaitStarted(t, rb, done)
	// Four renewals carry the resweep to 160s, past the 120s TTL.
	for i := 1; i <= 4; i++ {
		clock.Advance(40 * time.Second)
		sendTick(t, ticks, clock.At(), done)
		waitRenewal(t, lease, i)
	}
	close(rb.release)
	res := awaitRunOnce(t, done)
	if res.err != nil || !res.rebuilt {
		t.Fatalf("RunOnce = (%v, %v), want (true, nil)", res.rebuilt, res.err)
	}
	if err := rb.ctxErr(); err != nil {
		t.Fatalf("resweep context error = %v, want nil while renewals succeed", err)
	}
	order, calls := lease.snapshot()
	want := []string{"claim", "renew", "renew", "renew", "renew", "release"}
	if len(order) != len(want) {
		t.Fatalf("lease call order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("lease call order = %v, want %v", order, want)
		}
	}
	assertLeaseCallsBoundedAndScoped(t, calls)
}

// TestHeartbeatLeaseLossCancelsResweep (#12925 b): a renewal answered
// claimed=false means another owner holds the lease, so the resweep context is
// cancelled at once and RunOnce returns an error naming the lost lease.
func TestHeartbeatLeaseLossCancelsResweep(t *testing.T) {
	t.Parallel()

	clock := newHeartbeatClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	ticks := make(chan time.Time)
	lease := newHeartbeatLease(func(context.Context, int) (bool, error) { return false, nil })
	rb := newBlockingRebuilder()
	m := heartbeatMaintainer(rb, lease, clock, ticks)

	done := startRunOnce(m)
	awaitStarted(t, rb, done)
	clock.Advance(40 * time.Second)
	sendTick(t, ticks, clock.At(), done)
	waitRenewal(t, lease, 1)
	res := awaitRunOnce(t, done)
	if res.err == nil || res.rebuilt {
		t.Fatalf("RunOnce = (%v, %v), want (false, lease lost error)", res.rebuilt, res.err)
	}
	if !errors.Is(res.err, errLeaseLost) {
		t.Fatalf("RunOnce error = %v, want errors.Is errLeaseLost", res.err)
	}
	if !errors.Is(rb.ctxErr(), context.Canceled) {
		t.Fatalf("resweep context error = %v, want context.Canceled", rb.ctxErr())
	}
	order, _ := lease.snapshot()
	if order[len(order)-1] != "release" {
		t.Fatalf("lease call order = %v, want the owner-scoped release last", order)
	}
}

// TestHeartbeatStopsBeforeLeaseRelease (#12925 c): when the resweep finishes
// while a renewal is in flight, RunOnce waits for the heartbeat goroutine to
// exit before it releases the lease, so no renewal can re-take the lease after
// the release.
func TestHeartbeatStopsBeforeLeaseRelease(t *testing.T) {
	t.Parallel()

	clock := newHeartbeatClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	ticks := make(chan time.Time)
	renewEntered := make(chan struct{})
	unblockRenew := make(chan struct{})
	lease := newHeartbeatLease(func(context.Context, int) (bool, error) {
		close(renewEntered)
		<-unblockRenew
		return true, nil
	})
	rb := newBlockingRebuilder()
	m := heartbeatMaintainer(rb, lease, clock, ticks)

	done := startRunOnce(m)
	awaitStarted(t, rb, done)
	clock.Advance(40 * time.Second)
	sendTick(t, ticks, clock.At(), done)
	select {
	case <-renewEntered:
	case res := <-done:
		t.Fatalf("RunOnce returned (%v, %v) before renewal entered", res.rebuilt, res.err)
	case <-time.After(2 * time.Second):
		t.Fatal("renewal did not enter")
	}
	close(rb.release) // the resweep commits while the renewal is in flight
	select {
	case <-lease.released:
		t.Fatal("lease released while a renewal was still in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(unblockRenew)
	waitRenewal(t, lease, 1)
	res := awaitRunOnce(t, done)
	if res.err != nil || !res.rebuilt {
		t.Fatalf("RunOnce = (%v, %v), want (true, nil)", res.rebuilt, res.err)
	}
	order, calls := lease.snapshot()
	if got := order[len(order)-1]; got != "release" {
		t.Fatalf("lease call order = %v, want release last (heartbeat stopped first)", order)
	}
	assertLeaseCallsBoundedAndScoped(t, calls)
}

// TestHeartbeatTransientRenewalErrorsCancelBeforeExpiry: a renewal that fails
// with a database error is retried on the next tick while the lease is still
// safely held, but once the next renewal could not land before the lease
// expires the resweep is cancelled so it never runs past its lease.
func TestHeartbeatTransientRenewalErrorsCancelBeforeExpiry(t *testing.T) {
	t.Parallel()

	clock := newHeartbeatClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	ticks := make(chan time.Time)
	lease := newHeartbeatLease(func(context.Context, int) (bool, error) {
		return false, errors.New("connection reset")
	})
	rb := newBlockingRebuilder()
	m := heartbeatMaintainer(rb, lease, clock, ticks)

	done := startRunOnce(m)
	awaitStarted(t, rb, done)
	clock.Advance(40 * time.Second)
	before := clock.Calls()
	sendTick(t, ticks, clock.At(), done)
	waitRenewal(t, lease, 1)
	clock.WaitCalls(t, before+2)
	select {
	case res := <-done:
		t.Fatalf("RunOnce returned %v after one transient renewal error at 40s, want a retry", res.err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := rb.ctxErr(); err != nil {
		t.Fatalf("resweep context error = %v after one transient renewal error, want nil", err)
	}
	clock.Advance(40 * time.Second)
	sendTick(t, ticks, clock.At(), done)
	waitRenewal(t, lease, 2)
	res := awaitRunOnce(t, done)
	if !errors.Is(res.err, errLeaseRenewalDeadline) {
		t.Fatalf("RunOnce error = %v, want errors.Is errLeaseRenewalDeadline", res.err)
	}
	if !errors.Is(rb.ctxErr(), context.Canceled) {
		t.Fatalf("resweep context error = %v, want context.Canceled", rb.ctxErr())
	}
}

// TestHeartbeatRecoversAfterTransientRenewalError: one failed renewal followed
// by successful ones moves the lease deadline forward and the resweep runs on.
func TestHeartbeatRecoversAfterTransientRenewalError(t *testing.T) {
	t.Parallel()

	clock := newHeartbeatClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	ticks := make(chan time.Time)
	lease := newHeartbeatLease(func(_ context.Context, n int) (bool, error) {
		if n == 1 {
			return false, errors.New("connection reset")
		}
		return true, nil
	})
	rb := newBlockingRebuilder()
	m := heartbeatMaintainer(rb, lease, clock, ticks)

	done := startRunOnce(m)
	awaitStarted(t, rb, done)
	for i := 1; i <= 4; i++ {
		clock.Advance(40 * time.Second)
		before := clock.Calls()
		sendTick(t, ticks, clock.At(), done)
		waitRenewal(t, lease, i)
		if i == 1 {
			clock.WaitCalls(t, before+2)
		}
	}
	close(rb.release)
	res := awaitRunOnce(t, done)
	if res.err != nil || !res.rebuilt {
		t.Fatalf("RunOnce = (%v, %v), want (true, nil) after recovery", res.rebuilt, res.err)
	}
}

func TestLogHeartbeatIncludesErrorOnlyWhenPresent(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	m := Maintainer{
		LeaseTTL: 120 * time.Second,
		Logger:   slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	deadline := time.Date(2026, 12, 16, 12, 1, 50, 0, time.UTC)

	m.logHeartbeat("held by another owner", nil, deadline)
	noErrLine := buf.String()
	if strings.Contains(noErrLine, "error=") {
		t.Fatalf("nil-error heartbeat log unexpectedly included error attr: %s", noErrLine)
	}

	buf.Reset()
	m.logHeartbeat("renewal failed", errors.New("connection reset"), deadline)
	withErrLine := buf.String()
	if !strings.Contains(withErrLine, `error="connection reset"`) {
		t.Fatalf("error heartbeat log missing error attr: %s", withErrLine)
	}
}
