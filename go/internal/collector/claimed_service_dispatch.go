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
// HeartbeatInterval tick. When a renewal fails while the loop context is still
// active (lease lost, fenced away, or store renewal error), it records
// lease-loss telemetry, stores the wrapped ErrClaimLeaseLost cause on the
// error channel, and invokes cancelClaim so the running collector or extension
// subprocess stops promptly instead of running until its execution timeout
// (#12854). The returned wait function blocks until the goroutine exits so
// callers drain the error channel and end spans without racing.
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
	go func() {
		defer close(done)
		ticker := time.NewTicker(s.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				next := mutation
				next.ObservedAt = s.now()
				if err := s.ControlStore.HeartbeatClaim(ctx, next); err != nil {
					if ctx.Err() != nil {
						return
					}
					leaseAge := max(next.ObservedAt.Sub(claimStart).Seconds(), 0)
					fenced := errors.Is(err, workflow.ErrClaimRejected)
					s.recordClaimLeaseLost(ctx, runSpan, item, leaseAge, fenced)
					hbErr := fmt.Errorf("%w: heartbeat claimed %s work item: %w", ErrClaimLeaseLost, s.claimedKindLabel(), err)
					errc <- hbErr
					if cancelClaim != nil {
						cancelClaim(hbErr)
					}
					return
				}
				s.recordClaimLeaseAge(ctx, item, next.ObservedAt.Sub(claimStart).Seconds())
			}
		}
	}()
	return errc, func() { <-done }
}
