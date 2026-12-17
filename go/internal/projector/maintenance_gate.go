// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import "context"

// MaintenanceGate is the shared reducer maintenance admission gate
// (maintgate.Gate) as consumed by projector sweepers. Nil means ungated.
// Acquire returns a nil release on every pause or error (the gate has
// already released its slot), so callers must only call release after a
// clean admission.
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// runGatedPass acquires gate for one pass and runs fn only when admitted.
// A paused pass is a clean skip (nil error); a canceled context surfaces
// ctx.Err(). On admission the slot is released after fn.
func runGatedPass(ctx context.Context, gate MaintenanceGate, loopName string, fn func() error) error {
	if gate == nil {
		return fn()
	}
	release, reason, gateErr := gate.Acquire(ctx, loopName)
	if gateErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	if reason != "" {
		return nil
	}
	defer release()
	return fn()
}
