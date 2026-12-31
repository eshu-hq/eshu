// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package liveness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// IdentityEpochUnstableFailureClass is the durable failure_class of
// identityLoadUnstableError. It labels the reducer retry and failure metrics and
// the queue's failure_class column. It is deliberately NOT one of the
// non-counting retry classes: each retry consumes a claim attempt, so a
// persistently moving epoch ends in the normal dead-letter policy instead of an
// unbounded loop (#7805).
const IdentityEpochUnstableFailureClass = "identity_epoch_unstable"

// identityLoadUnstableError reports that the identity fact set kept changing
// (or could not be re-validated) while it was being loaded, so no consistent set
// exists to decide on. It is retryable and carries a failure class: the reducer
// queue re-runs the item, which re-enters the cache with a fresh epoch probe.
type identityLoadUnstableError struct {
	reason string
}

func newIdentityLoadUnstableError(reason string) error {
	return identityLoadUnstableError{reason: reason}
}

// Error implements error.
func (e identityLoadUnstableError) Error() string {
	return "identity fact set did not stabilize (" + e.reason + "); the item will be retried"
}

// Retryable marks the failure as one the durable queue should retry.
func (identityLoadUnstableError) Retryable() bool { return true }

// FailureClass names the failure for queue status and operator triage.
func (identityLoadUnstableError) FailureClass() string { return IdentityEpochUnstableFailureClass }

// estimateEnvelopesByteSize returns a conservative byte estimate for a set of
// fact envelopes, used for the cache cap check. It returns an error if any
// envelope's Payload cannot be sized via json.Marshal (e.g. a NaN/Inf float or
// another value json.Marshal rejects). Callers MUST treat a non-nil error as
// "unsizable, do not cache" rather than substituting a 0 or estimated size:
// silently under-counting an unsizable payload could let it slip under the
// cache's maxBytes cap.
func estimateEnvelopesByteSize(loaded []facts.Envelope) (int64, error) {
	var total int64
	for _, env := range loaded {
		total += int64(len(env.FactID))
		total += int64(len(env.ScopeID))
		total += int64(len(env.GenerationID))
		total += int64(len(env.FactKind))
		total += int64(len(env.StableFactKey))
		total += int64(len(env.SchemaVersion))
		total += int64(len(env.CollectorKind))
		total += int64(len(env.SourceConfidence))
		total += int64(len(env.SourceRef.SourceSystem))
		total += int64(len(env.SourceRef.FactKey))
		total += int64(len(env.SourceRef.SourceURI))
		total += int64(len(env.SourceRef.SourceRecordID))
		// Estimate payload as its JSON serialization size.
		if env.Payload != nil {
			b, err := json.Marshal(env.Payload)
			if err != nil {
				return 0, fmt.Errorf("estimate envelope %s payload size: %w", env.FactID, err)
			}
			total += int64(len(b))
		}
		// Fixed overhead: each time.Time, int64, bool ~ 40 bytes.
		total += 40
	}
	return total, nil
}

// defensiveCopyEnvelopes returns a fresh slice with a one-level copy of each
// envelope's Payload map, so callers cannot mutate the shared cache through
// top-level payload keys. Nested payload values (e.g. entity_metadata maps)
// are shared by reference; identity-load callers are read-only by audit, and
// new callers must not mutate nested payload values.
// DefensiveCopyEnvelopes returns a fresh slice with a one-level copy of each
// envelope's Payload map.
func DefensiveCopyEnvelopes(src []facts.Envelope) []facts.Envelope {
	return defensiveCopyEnvelopes(src)
}

func defensiveCopyEnvelopes(src []facts.Envelope) []facts.Envelope {
	dst := make([]facts.Envelope, len(src))
	for i, env := range src {
		dst[i] = env
		if env.Payload != nil {
			dst[i].Payload = make(map[string]any, len(env.Payload))
			for k, v := range env.Payload {
				dst[i].Payload[k] = v
			}
		}
	}
	return dst
}

// maxIdentityWaiterFlights is how many flights one caller may wait out without
// being served before it gives up. Without the bound a caller whose probe never
// matches a stable flight re-probes and re-joins forever while only the leaders
// of those flights consume claim attempts. Each such caller holds one worker of
// the reducer pool for as long as the churn lasts, so under sustained churn the
// pool stalls (#7805). The leader is bounded by its two load attempts instead.
const maxIdentityWaiterFlights = 3

// Reasons carried in the error text of a caller that gave up, and the closed
// waiter outcomes the metric records for it: gave_up_flights dominant means
// sustained churn, gave_up_wall dominant means a slow but stable flight.
const (
	identityGaveUpFlights   = "waited out the maximum number of flights"
	identityGaveUpWallClock = "waited longer than one heartbeat interval"

	identityWaiterGaveUpFlights = "gave_up_flights"
	identityWaiterGaveUpWall    = "gave_up_wall"
)

// errIdentityWaitExpired is the internal signal that a caller's wall-clock wait
// budget ran out while it was parked on a flight. get turns it into a final
// probe and, failing that, the retryable identity_epoch_unstable error.
var errIdentityWaitExpired = errors.New("identity cache wait budget expired")

// IdentityEpochCacheOption tunes an IdentityEpochCache at construction.
type IdentityEpochCacheOption func(*IdentityEpochCache)

// WithHeartbeatInterval bounds the total time one caller may spend waiting on
// other callers' flights to one reducer heartbeat interval. Pass the interval
// the reducer service already derives from its claim lease (LeaseDuration / 2),
// so the cache adds no knob of its own. A non-positive value disables the
// wall-clock half of the bound; the flight-count half always applies.
func WithHeartbeatInterval(interval time.Duration) IdentityEpochCacheOption {
	return func(c *IdentityEpochCache) {
		c.heartbeatInterval = interval
	}
}

// waitBudgetUsedUp reports whether a caller has spent its whole wall-clock wait
// budget (one heartbeat interval in total). The flight-count half of the budget
// is checked by the caller's loop.
func (c *IdentityEpochCache) waitBudgetUsedUp(waitedFor time.Duration) bool {
	return c.heartbeatInterval > 0 && waitedFor >= c.heartbeatInterval
}

// waitForFlight blocks until flight finishes, the caller's context ends, or the
// caller has spent a full heartbeat interval waiting on flights in total
// (waitedFor accumulates across calls). It returns nil when the flight finished,
// the context error when the caller's own context ended, and
// errIdentityWaitExpired when the wall-clock bound tripped.
func (c *IdentityEpochCache) waitForFlight(
	ctx context.Context,
	flight *identityFlight,
	waitedFor *time.Duration,
) error {
	// Read the start before arming the timer (#7999): the elapsed wait must
	// cover the whole park, and a start read after the arm drops any clock
	// advance between the two from waitedFor, handing the caller budget it
	// already spent.
	started := c.clockNow()
	var expired <-chan time.Time
	stop := func() bool { return true }
	if c.heartbeatInterval > 0 {
		remaining := c.heartbeatInterval - *waitedFor
		if remaining <= 0 {
			return errIdentityWaitExpired
		}
		if c.newTimer != nil {
			expired, stop = c.newTimer(remaining)
		} else {
			timer := time.NewTimer(remaining)
			expired, stop = timer.C, timer.Stop
		}
	}
	defer func() {
		stop()
		*waitedFor += c.clockNow().Sub(started)
	}()
	select {
	case <-flight.done:
		return nil
	case <-expired:
		return errIdentityWaitExpired
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *IdentityEpochCache) clockNow() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// giveUp ends a caller that used up its wait budget. It makes ONE final probe
// and never starts a load: when the cache now holds a set whose epoch matches
// the probe (a consistent flight filled it while this caller waited), the caller
// is served that set as a plain hit; otherwise its item fails with the
// retryable identity_epoch_unstable error and the given closed outcome.
func (c *IdentityEpochCache) giveUp(
	ctx context.Context,
	store IdentityFactSource,
	outcome string,
	reason string,
) ([]facts.Envelope, error) {
	// The final probe runs on the caller's own context, so the caller's
	// deadline still bounds it. A caller whose context has ended gets its own
	// context error, not a give-up.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	probe, err := store.ProbeIdentityEpoch(ctx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			// The caller's context ended during the probe: that is the
			// caller's own cancellation, not a give-up.
			return nil, ctxErr
		}
	} else {
		c.mu.Lock()
		if c.facts != nil && c.epoch == probe {
			result := defensiveCopyEnvelopes(c.facts)
			c.inst.IdentityCacheHitTotal.Add(ctx, 1)
			c.mu.Unlock()
			return result, nil
		}
		c.mu.Unlock()
	}
	return nil, c.gaveUp(ctx, outcome, reason)
}

// gaveUp records that a caller hit its patience bound and returns the
// retryable error that fails its item.
func (c *IdentityEpochCache) gaveUp(ctx context.Context, outcome, reason string) error {
	c.inst.IdentityCacheFlightWaiterTotal.Add(context.WithoutCancel(ctx), 1,
		metric.WithAttributes(telemetry.AttrOutcome(outcome)))
	return NewIdentityLoadUnstableError(reason)
}

// identityProbeFlight is one in-flight coalesced identity-epoch probe (#12031).
// Callers with minSeq <= seq share one DB probe on a detached context cancelled
// only when every active waiter's context ends. probe and err are written
// before closing done; activeWaiters and cancel are guarded by IdentityEpochCache.mu.
type identityProbeFlight struct {
	seq           uint64
	done          chan struct{}
	probe         Epoch
	err           error
	activeWaiters int
	cancel        context.CancelFunc
}

// probeEpoch coalesces concurrent in-process epoch probes (#12031) with two
// hard invariants: (1) caller cancellation is decoupled so one cancelled waiter
// never aborts the probe for peers, while cancelling all waiters cancels the DB
// probe context; (2) callers with minSeq (or arriving after c.probeBarrier
// advanced) never join an older in-flight probe started before the barrier.
func (c *IdentityEpochCache) probeEpoch(
	ctx context.Context,
	store IdentityFactSource,
	minSeq uint64,
) (Epoch, uint64, error) {
	if err := ctx.Err(); err != nil {
		return Epoch{}, 0, err
	}
	c.mu.Lock()
	if minSeq < c.probeBarrier {
		minSeq = c.probeBarrier
	}
	pf := c.probeFlight
	if pf != nil && pf.seq >= minSeq {
		pf.activeWaiters++
		c.mu.Unlock()
	} else {
		c.probeSeq++
		if c.probeSeq < minSeq {
			c.probeSeq = minSeq
		}
		probeCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		pf = &identityProbeFlight{
			seq:           c.probeSeq,
			done:          make(chan struct{}),
			activeWaiters: 1,
			cancel:        cancel,
		}
		c.probeFlight = pf
		c.mu.Unlock()
		go c.runProbeFlight(probeCtx, store, pf)
	}
	select {
	case <-pf.done:
		return pf.probe, pf.seq, pf.err
	case <-ctx.Done():
		c.mu.Lock()
		pf.activeWaiters--
		var cancelFn context.CancelFunc
		if pf.activeWaiters == 0 {
			if c.probeFlight == pf {
				c.probeFlight = nil
			}
			cancelFn = pf.cancel
			pf.cancel = nil
		}
		c.mu.Unlock()
		if cancelFn != nil {
			cancelFn()
		}
		return Epoch{}, 0, ctx.Err()
	}
}

func (c *IdentityEpochCache) runProbeFlight(ctx context.Context, store IdentityFactSource, pf *identityProbeFlight) {
	finished := false
	defer func() {
		if r := recover(); r != nil {
			pf.err = fmt.Errorf("identity epoch probe panic: %v", r)
			c.finishProbe(pf)
		} else if !finished {
			pf.err = errors.New("identity epoch probe aborted before it finished")
			c.finishProbe(pf)
		}
	}()
	probe, err := store.ProbeIdentityEpoch(ctx)
	pf.probe, pf.err = probe, err
	finished = true
	c.finishProbe(pf)
}

func (c *IdentityEpochCache) finishProbe(pf *identityProbeFlight) {
	c.mu.Lock()
	if c.probeFlight == pf {
		c.probeFlight = nil
	}
	cancelFn := pf.cancel
	pf.cancel = nil
	c.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
	close(pf.done)
}

func (c *IdentityEpochCache) inFlightProbeWaiters() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.probeFlight == nil {
		return 0
	}
	return c.probeFlight.activeWaiters
}

// NewIdentityLoadUnstableError constructs the retryable torn-set error.
func NewIdentityLoadUnstableError(reason string) error {
	return newIdentityLoadUnstableError(reason)
}
