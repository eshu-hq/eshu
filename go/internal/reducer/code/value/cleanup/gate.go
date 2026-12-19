// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cleanup

import "context"

// MaintenanceGate is the shared reducer maintenance admission gate
// (maintgate.Gate) as consumed by this runner. Nil means ungated, so
// isolated tests need no gate (#12922).
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// LoopCodeValueFlowStaleCleanup is the maintenance-gate loop label.
const LoopCodeValueFlowStaleCleanup = "code_value_flow_stale_cleanup"

// runGatedOnce acquires the maintenance gate for one cleanup cycle and
// releases the slot when the cycle ends. A paused pass reports
// paused=true so Run waits the poll interval without mistaking the skip
// for lease contention; the gate is acquired before the partition lease
// inside RunOnce, so a paused pass never claims it (#12922).
func (r *Runner) runGatedOnce(ctx context.Context) (Result, bool, error) {
	if r.Gate == nil {
		result, err := r.RunOnce(ctx)
		return result, false, err
	}
	release, reason, err := r.Gate.Acquire(ctx, LoopCodeValueFlowStaleCleanup)
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, false, ctx.Err()
		}
		return Result{}, true, nil
	}
	if reason != "" {
		return Result{}, true, nil
	}
	defer release()
	result, err := r.RunOnce(ctx)
	return result, false, err
}
