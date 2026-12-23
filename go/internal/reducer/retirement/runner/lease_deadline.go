// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"errors"
	"sync"
	"time"
)

// leaseDeadlineContext bounds a stage attempt by the live lease expiry.
// Unlike a static context.WithDeadline, Extend advances the deadline and
// resets the expiry timer whenever Heartbeat renews claim_until, so long
// stages keep running under a valid lease while still aborting with
// context.DeadlineExceeded if heartbeats fail and the lease lapses.
type leaseDeadlineContext struct {
	context.Context
	cancel context.CancelCauseFunc

	mu       sync.Mutex
	deadline time.Time
	timer    *time.Timer
}

func newLeaseDeadlineContext(parent context.Context, initial time.Time) (*leaseDeadlineContext, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	lc := &leaseDeadlineContext{
		Context:  ctx,
		cancel:   cancel,
		deadline: initial.UTC(),
	}
	lc.armTimerLocked(lc.deadline)
	return lc, lc.close
}

func (c *leaseDeadlineContext) Deadline() (time.Time, bool) {
	c.mu.Lock()
	d := c.deadline
	c.mu.Unlock()
	if parentDeadline, ok := c.Context.Deadline(); ok && parentDeadline.Before(d) {
		return parentDeadline, true
	}
	return d, true
}

func (c *leaseDeadlineContext) Err() error {
	err := c.Context.Err()
	if err == nil {
		return nil
	}
	if errors.Is(context.Cause(c.Context), context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return err
}

// Extend advances the lease deadline when renewedUntil is later than the
// current deadline. Zero or earlier timestamps are ignored so clock skew
// or an unconfigured test stub never shortens an active lease.
func (c *leaseDeadlineContext) Extend(renewedUntil time.Time) {
	if renewedUntil.IsZero() {
		return
	}
	next := renewedUntil.UTC()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Context.Err() != nil || !next.After(c.deadline) {
		return
	}
	c.deadline = next
	c.armTimerLocked(next)
}

func (c *leaseDeadlineContext) armTimerLocked(until time.Time) {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	rem := time.Until(until)
	if rem <= 0 {
		c.cancel(context.DeadlineExceeded)
		return
	}
	c.timer = time.AfterFunc(rem, func() {
		c.cancel(context.DeadlineExceeded)
	})
}

func (c *leaseDeadlineContext) close() {
	c.cancel(context.Canceled)
	c.mu.Lock()
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.mu.Unlock()
}
