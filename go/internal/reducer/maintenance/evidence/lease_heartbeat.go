// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// errLeaseLost reports that a renewal found the lease held by another owner,
// so the resweep was cancelled to keep two replicas from running at once.
var errLeaseLost = errors.New("collector evidence summary lease lost to another owner")

// errLeaseRenewalDeadline reports that renewals kept failing until the next
// one could no longer land before the lease expires, so the resweep was
// cancelled before another replica could take the expired lease.
var errLeaseRenewalDeadline = errors.New("collector evidence summary lease renewal deadline passed")

// heartbeatInterval is the renewal cadence: a third of the lease TTL, so two
// consecutive renewals can fail before the lease is at risk.
func (m Maintainer) heartbeatInterval() time.Duration {
	return m.leaseTTL() / 3
}

// heartbeatTicker returns the renewal tick channel and its stop function.
// Tests inject newHeartbeatTicker to drive ticks by hand.
func (m Maintainer) heartbeatTicker(d time.Duration) (<-chan time.Time, func()) {
	if m.newHeartbeatTicker != nil {
		return m.newHeartbeatTicker(d)
	}
	ticker := time.NewTicker(d)
	return ticker.C, ticker.Stop
}

// renewalDeadline is the latest time the lease is known to be held after a
// claim or renewal sent at sentAt. The server stamps the expiry at commit
// (clock_timestamp() + TTL), which is no earlier than sentAt, so sentAt + TTL
// is a lower bound; subtracting the claim timeout leaves room for one more
// bounded renewal call to finish before that bound.
func (m Maintainer) renewalDeadline(sentAt time.Time) time.Time {
	return sentAt.Add(m.leaseTTL() - collectorEvidenceLeaseClaimTimeout)
}

// runUnderLease runs work on a context that a background heartbeat renews the
// lease for every heartbeatInterval. leaseSentAt is when the claim that
// granted the lease was sent.
//
// The heartbeat cancels the work context with errLeaseLost when a renewal
// returns claimed=false, and with errLeaseRenewalDeadline when renewals keep
// failing and the next one could not land before the lease expires. A renewal
// error never releases the lease: releasing mid-statement would hand it to
// another replica while this one still runs.
//
// runUnderLease returns only after the heartbeat goroutine has exited, so the
// caller's release can never race a renewal that re-takes the lease. Context
// cancellation reaches PostgreSQL as an asynchronous cancel request, so a
// cancelled statement may overlap another owner's for the time the cancel
// takes; the resweep is idempotent and the next run reconciles either way.
func (m Maintainer) runUnderLease(ctx context.Context, leaseSentAt time.Time, work func(context.Context) error) error {
	workCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	ticks, stopTicks := m.heartbeatTicker(m.heartbeatInterval())
	stop := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		defer stopTicks()
		m.heartbeat(workCtx, stop, ticks, leaseSentAt, cancel)
	}()

	workErr := work(workCtx)
	close(stop)
	<-exited

	if workErr == nil {
		return nil
	}
	if cause := context.Cause(workCtx); errors.Is(cause, errLeaseLost) || errors.Is(cause, errLeaseRenewalDeadline) {
		return fmt.Errorf("%w: %w", cause, workErr)
	}
	return workErr
}

// heartbeat renews the lease on every tick until stop closes or ctx ends.
func (m Maintainer) heartbeat(
	ctx context.Context,
	stop <-chan struct{},
	ticks <-chan time.Time,
	leaseSentAt time.Time,
	cancel context.CancelCauseFunc,
) {
	deadline := m.renewalDeadline(leaseSentAt)
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-ticks:
		}
		// The work may have finished or ctx may have cancelled while the tick
		// was ready; never renew after stop or cancellation, so the caller's
		// release is the last lease call.
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		default:
		}

		sentAt := m.now()
		claimed, err := m.claimLease(ctx)
		switch {
		case err != nil:
			next := m.now().Add(m.heartbeatInterval())
			if !next.Before(deadline) {
				m.logHeartbeat("collector evidence summary lease renewal failed past its deadline; cancelling resweep", err, deadline)
				cancel(errLeaseRenewalDeadline)
				return
			}
			m.logHeartbeat("collector evidence summary lease renewal failed; retrying next tick", err, deadline)
		case !claimed:
			m.logHeartbeat("collector evidence summary lease held by another owner; cancelling resweep", nil, deadline)
			cancel(errLeaseLost)
			return
		default:
			deadline = m.renewalDeadline(sentAt)
		}
	}
}

func (m Maintainer) logHeartbeat(msg string, err error, deadline time.Time) {
	if m.Logger == nil {
		return
	}
	attrs := []any{
		"domain", Domain,
		"lease_owner", m.leaseOwner(),
		"lease_ttl_ms", m.leaseTTL().Milliseconds(),
		"renewal_deadline", deadline,
	}
	if err != nil {
		attrs = append(attrs, "error", err)
	}
	m.Logger.Warn(msg, attrs...)
}
