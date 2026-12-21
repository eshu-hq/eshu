// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore

import (
	"context"
	"time"
)

const (
	backfillInitialBackoff = 30 * time.Second
	backfillMaxBackoff     = 10 * time.Minute
	backfillRepairInterval = 5 * time.Minute
)

// MaintenanceGate is the shared reducer maintenance admission gate
// (maintgate.Gate) as consumed by the cloud-owner backfills.
// Nil means ungated. Acquire returns a nil release on every pause or
// error (the gate has already released its slot).
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// acquireGate admits one backfill attempt; paused=true skips the attempt.
func acquireGate(ctx context.Context, gate MaintenanceGate, loopName string) (func(), bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if gate == nil {
		return func() {}, false, nil
	}
	release, reason, err := gate.Acquire(ctx, loopName)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		return nil, true, nil
	}
	if reason != "" {
		return nil, true, nil
	}
	return release, false, nil
}

// waitBackfill waits for d or for ctx to end, returning ctx.Err() if canceled
// before d elapses.
func waitBackfill(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
