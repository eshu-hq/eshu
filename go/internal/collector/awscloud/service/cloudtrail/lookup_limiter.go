// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"fmt"
	"sync"
	"time"
)

const (
	// DefaultLookupRatePerSecond paces CloudTrail LookupEvents strictly below
	// AWS's documented non-adjustable 2 transactions per second per account
	// per Region quota (Arbiter Ruling 4, eshu-hq/eshu#12858).
	DefaultLookupRatePerSecond = 1.0

	// DefaultLookupBurst caps the token bucket burst to 1 so idle periods never
	// accumulate a burst that could exceed AWS's 2 TPS LookupEvents quota.
	DefaultLookupBurst = 1

	// defaultLookupMinInterval is the spacing between consecutive LookupEvents
	// calls at DefaultLookupRatePerSecond with burst 1.
	defaultLookupMinInterval = time.Second
)

// PacedLookupLimiter enforces a strict client-side rate limit of at most
// 1.0 req/s with burst 1 (spacing consecutive calls by minInterval) and
// supports injectable clock and sleep functions for deterministic unit tests.
type PacedLookupLimiter struct {
	mu          sync.Mutex
	minInterval time.Duration
	now         func() time.Time
	sleep       func(context.Context, time.Duration) error
	hasLast     bool
	nextAllowed time.Time
}

// NewPacedLookupLimiter constructs a burst-1 rate limiter paced at
// DefaultLookupRatePerSecond (1.0 req/s), strictly below AWS's 2 TPS
// LookupEvents quota. Optional now and sleep functions default to time.Now and
// a context-aware time.Timer wait.
func NewPacedLookupLimiter(
	minInterval time.Duration,
	now func() time.Time,
	sleep func(context.Context, time.Duration) error,
) *PacedLookupLimiter {
	if minInterval <= 0 {
		minInterval = defaultLookupMinInterval
	}
	if now == nil {
		now = time.Now
	}
	if sleep == nil {
		sleep = sleepWithContext
	}
	return &PacedLookupLimiter{
		minInterval: minInterval,
		now:         now,
		sleep:       sleep,
	}
}

// Wait blocks until the next LookupEvents slot is permitted or ctx is canceled.
func (l *PacedLookupLimiter) Wait(ctx context.Context) error {
	if l == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("cloudtrail lookup limiter wait: %w", err)
	}

	l.mu.Lock()
	current := l.now()
	var waitDur time.Duration
	if !l.hasLast || !current.Before(l.nextAllowed) {
		l.hasLast = true
		l.nextAllowed = current.Add(l.minInterval)
	} else {
		waitDur = l.nextAllowed.Sub(current)
		l.nextAllowed = l.nextAllowed.Add(l.minInterval)
	}
	l.mu.Unlock()

	if waitDur <= 0 {
		return nil
	}
	return l.sleep(ctx, waitDur)
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("cloudtrail lookup limiter sleep: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}
