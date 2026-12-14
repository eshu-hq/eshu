// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const defaultFallbackPollInterval = 3 * time.Second

// WorkWakeSource supplies coalesced push-wake signals from PostgreSQL
// LISTEN/NOTIFY (#11941). Nil disables push-wake and keeps legacy backoff.
type WorkWakeSource interface {
	Run(ctx context.Context) error
	Wake() <-chan struct{}
}

// idleWake lets the first claim after the whole process was idle wake the sleeping
// workers out of the idle poll backoff (#11186).
//
// The backoff (poll_backoff.go) keeps an idle projector cheap (#10869): a worker
// that polls an empty queue sleeps 1, 2, 4, then up to 5 seconds. Two rules keep that
// saving without leaving a burst to one awake worker. While any worker claimed within
// the last 5 s (processActivity), every worker polls at the base interval, so work that
// lands behind a busy worker is picked up by its siblings within a poll. And the first
// claim after the process was idle broadcasts once, so workers asleep in the long
// backoff poll at once. The wake is a hint: the queue stays the source of truth, a
// missed wake costs at most the backoff the worker already had, and no claim SQL
// changes.
type idleWake struct {
	mu        sync.Mutex
	ch        chan struct{}
	last      time.Time
	minPeriod time.Duration
	now       func() time.Time
}

// newIdleWake returns a broadcaster that sends at most one wake per minPeriod, so
// a burst of claims costs the siblings one extra poll each, not one per claim.
func newIdleWake(minPeriod time.Duration, now func() time.Time) *idleWake {
	return &idleWake{ch: make(chan struct{}), minPeriod: minPeriod, now: now}
}

// channel returns the channel the next broadcast closes. A worker reads it before
// its claim, so a broadcast that lands between the claim and the sleep still ends
// that sleep at once.
func (w *idleWake) channel() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ch
}

// broadcast wakes every worker holding the current channel and reports whether it
// sent. A call inside minPeriod of the previous send is suppressed; a clock that reads
// earlier than the last send (a step back, or no monotonic reading) counts as elapsed.
func (w *idleWake) broadcast() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now()
	if gap := now.Sub(w.last); !w.last.IsZero() && gap >= 0 && gap < w.minPeriod {
		return false
	}
	w.last = now
	close(w.ch)
	w.ch = make(chan struct{})
	return true
}

// broadcastNow wakes every worker holding the current channel unconditionally
// (used by PostgreSQL LISTEN/NOTIFY push-wakes so bursts never stall behind
// in-process minPeriod throttling).
func (w *idleWake) broadcastNow() {
	w.mu.Lock()
	defer w.mu.Unlock()
	close(w.ch)
	w.ch = make(chan struct{})
}

func (s Service) fallbackPollInterval() time.Duration {
	if s.FallbackPollInterval > 0 {
		return s.FallbackPollInterval
	}
	return defaultFallbackPollInterval
}

func (s Service) startWorkWake(ctx context.Context) func() {
	if s.WorkWake == nil {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.WorkWake.Run(ctx); err != nil && ctx.Err() == nil && s.Logger != nil {
			s.Logger.WarnContext(ctx, "projector work wake listener stopped", slog.String("error", err.Error()))
		}
	}()
	return func() { <-done }
}

func (s Service) bridgeWorkWake(ctx context.Context, wg *sync.WaitGroup, wake *idleWake) {
	if s.WorkWake == nil {
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		wakeCh := s.WorkWake.Wake()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wakeCh:
				wake.broadcastNow()
			}
		}
	}()
}

func (s Service) waitSequentialIdle(ctx context.Context, consecutiveEmpty int) error {
	if s.WorkWake == nil {
		return s.wait(ctx, projectorPollBackoff(s.pollInterval(), consecutiveEmpty))
	}
	interval := s.fallbackPollInterval()
	wakeCh := s.WorkWake.Wake()
	if s.Wait != nil {
		sleepCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		woken := make(chan struct{}, 1)
		go func() {
			select {
			case <-wakeCh:
				select {
				case woken <- struct{}{}:
				default:
				}
				cancel()
			case <-sleepCtx.Done():
			}
		}()
		err := s.Wait(sleepCtx, interval)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-woken:
			return nil
		default:
		}
		if err != nil {
			return err
		}
		s.recordWorkWakeFallbackPoll(ctx)
		return nil
	}

	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-wakeCh:
		return nil
	case <-timer.C:
		s.recordWorkWakeFallbackPoll(ctx)
		return nil
	}
}

// fallbackProberGate elects at most one idle worker at a time as the active
// fallback prober holding the FallbackPollInterval safety-net timer (#11941
// Defect A: N idle workers on independent 3s timers issued N redundant empty
// claims and N fallback-poll counter increments per interval).
//
// The gate is a capacity-1 semaphore pre-filled with one token. The worker
// that takes the token becomes the prober and records
// WorkWakeFallbackPolls on timer expiry; every other idle worker parks on the
// push-wake channel and the token. Releasing the token on every wait return
// hands probing to a parked sibling, so when the prober claims work and stays
// busy projecting, a sibling takes over within one fallback interval and no
// dropped NOTIFY strands work. Workers-wide parallel projection is untouched:
// the gate only deduplicates idle fallback-poll probing.
type fallbackProberGate struct {
	sem chan struct{}
}

// newFallbackProberGate returns a gate holding one free prober token.
func newFallbackProberGate() *fallbackProberGate {
	g := &fallbackProberGate{sem: make(chan struct{}, 1)}
	g.sem <- struct{}{}
	return g
}

// tryAcquire takes the prober token without blocking and reports whether the
// caller became the active prober.
func (g *fallbackProberGate) tryAcquire() bool {
	select {
	case <-g.sem:
		return true
	default:
		return false
	}
}

// release hands the prober token back so exactly one parked sibling can take
// over probing. It must run once per successful acquisition.
func (g *fallbackProberGate) release() {
	g.sem <- struct{}{}
}

// waitConcurrentIdleGated waits for projector work while idle under push-wake.
// It returns fallbackExpired=true only when this worker held the single
// fallback timer to expiry, so the claim path can broadcastNow unconditionally
// and wake burst siblings even while the pool is active.
func (s Service) waitConcurrentIdleGated(ctx context.Context, consecutiveEmpty int, woken <-chan struct{}, gate *fallbackProberGate) (fallbackExpired bool, err error) {
	if s.WorkWake == nil {
		return false, s.waitIdle(ctx, projectorPollBackoff(s.pollInterval(), consecutiveEmpty), woken)
	}
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-woken:
		return false, nil
	default:
	}
	if gate == nil {
		gate = newFallbackProberGate()
	}
	if !gate.tryAcquire() {
		// Not the prober: park until the token is handed off, a push-wake
		// arrives, or the context ends. Parking issues no Claim and records
		// no fallback poll, which is what keeps idle probing O(1).
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-woken:
			return false, nil
		case <-gate.sem:
			// Handoff won: this worker is now the prober.
		}
		defer gate.release()
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-woken:
			return false, nil
		default:
		}
	} else {
		defer gate.release()
	}
	interval := s.fallbackPollInterval()
	if s.Wait == nil {
		timer := time.NewTimer(interval)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-woken:
			return false, nil
		case <-timer.C:
			select {
			case <-woken:
				return false, nil
			default:
			}
			s.recordWorkWakeFallbackPoll(ctx)
			return true, nil
		}
	}
	sleepCtx, cancel := context.WithCancel(ctx)
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-woken:
			cancel()
		case <-sleepCtx.Done():
		}
	}()
	err = s.wait(sleepCtx, interval)
	cancel()
	<-watchDone
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	select {
	case <-woken:
		return false, nil
	default:
	}
	if err != nil && sleepCtx.Err() != nil {
		return false, nil
	}
	if err == nil {
		s.recordWorkWakeFallbackPoll(ctx)
		return true, nil
	}
	return false, err
}

func (s Service) recordWorkWakeFallbackPoll(ctx context.Context) {
	if s.Instruments != nil && s.Instruments.WorkWakeFallbackPolls != nil {
		s.Instruments.WorkWakeFallbackPolls.Add(ctx, 1, metric.WithAttributes(
			attribute.String("stage", "projector"),
		))
	}
}

func (s Service) pollInterval() time.Duration {
	if s.PollInterval <= 0 {
		return defaultPollInterval
	}

	return s.PollInterval
}

func (s Service) wait(ctx context.Context, interval time.Duration) error {
	if s.Wait != nil {
		return s.Wait(ctx, interval)
	}

	timer := time.NewTimer(interval)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// waitIdle sleeps one idle backoff interval and returns early, with a nil error,
// when woken is closed: the process was idle and a worker claimed (#11186). Shutdown
// still returns the context error. The sleep runs on a child context the wake
// cancels, so an injected Wait that blocks on its context ends too.
func (s Service) waitIdle(ctx context.Context, interval time.Duration, woken <-chan struct{}) error {
	sleepCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-woken:
			cancel()
		case <-sleepCtx.Done():
		}
	}()
	err := s.wait(sleepCtx, interval)
	if err != nil && ctx.Err() == nil && sleepCtx.Err() != nil {
		return nil
	}
	return err
}

// recordIdleWake counts one wake broadcast and logs it at debug level.
func (s Service) recordIdleWake(ctx context.Context, workerID int) {
	if s.Instruments != nil && s.Instruments.ProjectorIdleWakes != nil {
		s.Instruments.ProjectorIdleWakes.Add(ctx, 1)
	}
	if s.Logger != nil {
		s.Logger.DebugContext(ctx, "projector worker claimed after the process was idle and woke its siblings",
			slog.Int("worker_id", workerID))
	}
}

// processActivity records the last claim any worker of this process made, so an
// empty-poll wait can tell a busy process from an idle one (#11186).
//
// The idle backoff exists to make an idle projector cheap (#10869). It must not
// apply to a worker whose siblings are claiming: while any worker has claimed within
// the last maxProjectorPollInterval the pool is active, every worker keeps polling at
// the base interval, and only a process with no claim for that long runs the 1, 2, 4,
// 5 s sequence. The timestamp is one atomic word shared by all workers.
//
// The word holds the time since base, so a wall-clock step does not reach it: base
// keeps the monotonic reading time.Now carries, and Sub uses it. A clock that still
// reads earlier than the last claim (an injected clock, or a platform without a
// monotonic reading) is treated as idle, never as active: base-interval polling is
// the costly side, and an idle reading only restores #10869's own sequence.
type processActivity struct {
	lastClaim atomic.Int64 // 1 + nanoseconds since base of the last claim; 0 = none yet
	base      time.Time
	now       func() time.Time
}

func newProcessActivity(now func() time.Time) *processActivity {
	return &processActivity{base: now(), now: now}
}

// since returns the stored form of the current time: 1 + nanoseconds since base.
func (a *processActivity) since() int64 {
	return int64(a.now().Sub(a.base)) + 1
}

// recent reports whether a claim stamped at last is within the cap of now. A last of
// zero (no claim yet) and a clock reading earlier than last are not recent.
func recent(last, now int64) bool {
	age := time.Duration(now - last)
	return last != 0 && age >= 0 && age < maxProjectorPollInterval
}

// noteClaim records a claim and reports whether the process had been idle: no claim
// before it, or none within the last maxProjectorPollInterval.
//
// It is a compare-and-swap loop, not a swap: a worker that read its time and was then
// overtaken by a sibling that stored a later stamp retries with a fresh read, so it sees
// the sibling's claim (busy) and never stores an older time over a newer one.
func (a *processActivity) noteClaim() (wasIdle bool) {
	for {
		prev := a.lastClaim.Load()
		now := a.since()
		if a.lastClaim.CompareAndSwap(prev, now) {
			return !recent(prev, now)
		}
	}
}

// active reports whether any worker claimed within the last maxProjectorPollInterval.
func (a *processActivity) active() bool {
	return recent(a.lastClaim.Load(), a.since())
}

// now returns the service clock.
func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}
