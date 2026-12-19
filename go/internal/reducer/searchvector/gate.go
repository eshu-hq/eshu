// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package searchvector

import "context"

// MaintenanceGate is the shared reducer maintenance admission gate
// (maintgate.Gate) as consumed by this runner. Nil means ungated, so
// isolated tests need no gate (#12922).
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// LoopSearchVectorBuild is the maintenance-gate loop label.
const LoopSearchVectorBuild = "search_vector_build"

// runGatedOnce acquires the maintenance gate for one sweep and releases
// the slot when the sweep ends; a paused pass is a clean skip and the
// caller waits the poll interval (#12922).
func (r *SearchVectorBuildRunner) runGatedOnce(ctx context.Context) (SearchVectorBuildRunnerResult, error) {
	if r.Gate == nil {
		return r.RunOnce(ctx)
	}
	release, reason, err := r.Gate.Acquire(ctx, LoopSearchVectorBuild)
	if err != nil {
		if ctx.Err() != nil {
			return SearchVectorBuildRunnerResult{}, ctx.Err()
		}
		return SearchVectorBuildRunnerResult{}, nil
	}
	if reason != "" {
		return SearchVectorBuildRunnerResult{}, nil
	}
	defer release()
	return r.RunOnce(ctx)
}
