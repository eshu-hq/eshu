// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// grantDispatchLease performs a dispatch-time heartbeat and returns its
// mutation plus the exact lease the store just granted
// (ObservedAt + LeaseDuration). The claimed item can carry a lease granted
// minutes earlier while the claim waited; the extension satellite fails
// closed on a past deadline (eshu-hq/eshu#9205), so the caller must ship the
// returned lease to the satellite instead of the frozen claim-time snapshot.
// A heartbeat error means the grant is lost or fenced away: the caller must
// fail the claim instead of dispatching into certain expiry. Fencing stays
// enforced by the store, which rejects a heartbeat whose claim ID, fencing
// token, or owner no longer holds the item.
func (s ClaimedService) grantDispatchLease(
	ctx context.Context,
	item workflow.WorkItem,
	claim workflow.Claim,
) (workflow.ClaimMutation, time.Time, error) {
	mutation := s.claimMutation(item, claim)
	if err := s.ControlStore.HeartbeatClaim(ctx, mutation); err != nil {
		return mutation, time.Time{}, fmt.Errorf("dispatch heartbeat claimed %s work item: %w", s.claimedKindLabel(), err)
	}
	granted := mutation.ObservedAt.Add(mutation.LeaseDuration)
	if !granted.After(s.now()) {
		// If the dispatch heartbeat round-trip outlived its own lease TTL
		// under burst load, refresh once before launching so a live claim does
		// not fail closed inside the extension host with an expired deadline.
		mutation = s.claimMutation(item, claim)
		if err := s.ControlStore.HeartbeatClaim(ctx, mutation); err != nil {
			return mutation, time.Time{}, fmt.Errorf("dispatch heartbeat claimed %s work item: %w", s.claimedKindLabel(), err)
		}
		granted = mutation.ObservedAt.Add(mutation.LeaseDuration)
	}
	return mutation, granted, nil
}

// startClaimHeartbeat starts the background heartbeat loop and derives a
// claim context canceled with ErrClaimLeaseLost if renewal fails (#12854).
// The returned stop function stops the loop, waits for its goroutine to exit,
// and releases the derived claim context.
func (s ClaimedService) startClaimHeartbeat(
	ctx context.Context,
	mutation workflow.ClaimMutation,
	item workflow.WorkItem,
	runSpan trace.Span,
) (context.Context, <-chan error, func()) {
	heartbeatCtx, stopHeartbeatCtx := context.WithCancel(ctx)
	claimCtx, cancelClaim := context.WithCancelCause(ctx)
	heartbeatErr, waitHeartbeat := s.startHeartbeatLoop(heartbeatCtx, mutation, item, runSpan, cancelClaim)
	stop := func() {
		stopHeartbeatCtx()
		waitHeartbeat()
		cancelClaim(nil)
	}
	return claimCtx, heartbeatErr, stop
}

func attachLeaseLostError(err error, heartbeatErr <-chan error) error {
	if hbErr := drainHeartbeatError(heartbeatErr); hbErr != nil && !errors.Is(err, ErrClaimLeaseLost) {
		return fmt.Errorf("%w: %w", hbErr, err)
	}
	return err
}

// startHeartbeatLoop renews the claimed lease in the background on every
// HeartbeatInterval tick while enforcing a local lease-expiry watchdog
// (#12854). Each HeartbeatClaim RPC is bounded to min(remaining,
// HeartbeatInterval) so a hung store connection cannot outlive the local lease
// deadline. Fenced rejections (workflow.ErrClaimRejected) cancel claimCtx
// immediately with ErrClaimLeaseLost (outcome="fenced"). Transient non-fenced
// errors while the local lease deadline is still in the future log a bounded
// WARN and retry on subsequent ticks; once the local lease deadline elapses
// without a successful renewal, claimCtx is canceled with ErrClaimLeaseLost
// (outcome="heartbeat_error"). Clean cancellation of ctx (claim finished or
// service shutdown) exits without reporting lease loss. The returned wait
// function blocks until the goroutine exits so callers drain the error channel
// and end spans without racing.
func (s ClaimedService) startHeartbeatLoop(
	ctx context.Context,
	mutation workflow.ClaimMutation,
	item workflow.WorkItem,
	runSpan trace.Span,
	cancelClaim context.CancelCauseFunc,
) (<-chan error, func()) {
	errc := make(chan error, 1)
	done := make(chan struct{})
	claimStart := s.now()
	leaseDeadline := item.LeaseExpiresAt
	if leaseDeadline.IsZero() {
		leaseDeadline = claimStart.Add(s.ClaimLeaseTTL)
	}

	failLeaseLost := func(now time.Time, fenced bool, cause error) {
		leaseAge := max(now.Sub(claimStart).Seconds(), 0)
		s.recordClaimLeaseLost(ctx, runSpan, item, leaseAge, fenced)
		hbErr := fmt.Errorf("%w: heartbeat claimed %s work item: %w", ErrClaimLeaseLost, s.claimedKindLabel(), cause)
		errc <- hbErr
		if cancelClaim != nil {
			cancelClaim(hbErr)
		}
	}

	go func() {
		defer close(done)
		ticker := time.NewTicker(s.HeartbeatInterval)
		defer ticker.Stop()

		leaseTimer := time.NewTimer(max(leaseDeadline.Sub(claimStart), 0))
		defer leaseTimer.Stop()

		var lastErr error
		for {
			select {
			case <-ctx.Done():
				return
			case <-leaseTimer.C:
				if ctx.Err() != nil {
					return
				}
				failLeaseLost(s.now(), false, leaseExpiryCause(lastErr))
				return
			case <-ticker.C:
				select {
				case <-ctx.Done():
					return
				case <-leaseTimer.C:
					if ctx.Err() != nil {
						return
					}
					failLeaseLost(s.now(), false, leaseExpiryCause(lastErr))
					return
				default:
				}

				now := s.now()
				remaining := leaseDeadline.Sub(now)
				if remaining <= 0 {
					failLeaseLost(now, false, leaseExpiryCause(lastErr))
					return
				}
				callCtx, callCancel := context.WithTimeout(ctx, min(remaining, s.HeartbeatInterval))
				next := mutation
				next.ObservedAt = now
				err := s.ControlStore.HeartbeatClaim(callCtx, next)
				callCancel()

				if err != nil {
					if ctx.Err() != nil {
						return
					}
					if errors.Is(err, workflow.ErrClaimRejected) {
						failLeaseLost(s.now(), true, err)
						return
					}
					afterErr := s.now()
					if !afterErr.Before(leaseDeadline) {
						failLeaseLost(afterErr, false, err)
						return
					}
					select {
					case <-leaseTimer.C:
						if ctx.Err() != nil {
							return
						}
						failLeaseLost(afterErr, false, err)
						return
					default:
					}
					lastErr = err
					s.recordClaimHeartbeatTransientFailure(
						ctx,
						item,
						leaseDeadline.Sub(afterErr).Seconds(),
						errors.Is(err, context.DeadlineExceeded),
					)
					continue
				}

				lastErr = nil
				leaseTTL := next.LeaseDuration
				if leaseTTL <= 0 {
					leaseTTL = s.ClaimLeaseTTL
				}
				leaseDeadline = next.ObservedAt.Add(leaseTTL)
				leaseTimer.Reset(max(leaseDeadline.Sub(s.now()), 0))
				s.recordClaimLeaseAge(ctx, item, next.ObservedAt.Sub(claimStart).Seconds())
			}
		}
	}()
	return errc, func() { <-done }
}

func leaseExpiryCause(lastErr error) error {
	if lastErr != nil {
		return lastErr
	}
	return context.DeadlineExceeded
}
