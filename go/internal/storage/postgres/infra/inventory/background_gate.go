// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import "context"

// MaintenanceGate is the shared reducer maintenance admission gate
// (maintgate.Gate) as consumed by the infra inventory backfill.
// Nil means ungated. Acquire returns a nil release on every pause or
// error (the gate has already released its slot).
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// acquireGate admits one backfill attempt; paused=true skips the attempt.
func acquireGate(ctx context.Context, gate MaintenanceGate, loopName string) (func(), bool, error) {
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
