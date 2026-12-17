// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lines

import "context"

// MaintenanceGate is the shared reducer maintenance admission gate
// (maintgate.Gate) as consumed by the secret-lines Repairer. Nil ungated.
// Acquire returns a nil release on every pause or error (the gate has
// already released its slot).
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// acquireGate admits one rebuild poll. A paused gate returns paused=true
// with no release; the caller skips the rebuild for this poll.
func (r *Repairer) acquireGate(ctx context.Context) (release func(), paused bool, err error) {
	if r.options.Gate == nil {
		return func() {}, false, nil
	}
	release, reason, gateErr := r.options.Gate.Acquire(ctx, "secret_lines_repair")
	if gateErr != nil {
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
