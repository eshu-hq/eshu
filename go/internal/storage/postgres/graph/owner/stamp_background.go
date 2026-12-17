// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore

import (
	"context"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	stampBackfillInitialBackoff = 30 * time.Second
	stampBackfillMaxBackoff     = 10 * time.Minute
	stampBackfillRepairInterval = 5 * time.Minute
)

// StampBackfillBackgroundOptions configures RunStampBackfillBackground. Zero
// backoffs use the defaults (30s doubling up to 10m), matching the infra
// inventory backfill's background cadence. A zero RepairInterval uses the
// 5-minute default.
type StampBackfillBackgroundOptions struct {
	Logger         *slog.Logger
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	// RepairInterval is the wait between successful passes. Every pass
	// after the first is a post-marker repair: it stamps only rows still
	// missing stamps, so the steady-state cost is one bounded keyset walk.
	RepairInterval time.Duration
	// Gate optionally pauses heavy attempts (#12922). Nil means ungated.
	Gate MaintenanceGate
}

// RunStampBackfillBackground runs the #12438 stamp backfill for the life of
// ctx. The first successful pass records the completion marker; after that
// the loop repeats on the repair interval, so a winning row written without
// stamps (an old reducer replica during rollout, the graph seed, or a row
// inserted behind the first pass's cursor) leaves the stamped summary only
// until a later repair pass reaches it (the remainder of any in-flight pass
// plus one interval) instead of until the next reducer boot. A failed
// attempt (a transient Postgres error, a replica still applying migrations)
// is logged and retried after a doubling backoff, so
// count_cloud_resources does not stay on the legacy fact-join query until
// the process restarts. It returns ctx.Err() when ctx ends; it never
// returns nil, because repair is part of steady state now.
func RunStampBackfillBackground(ctx context.Context, database db.ExecQueryer, opts StampBackfillBackgroundOptions) error {
	initialBackoff := opts.InitialBackoff
	if initialBackoff <= 0 {
		initialBackoff = stampBackfillInitialBackoff
	}
	maxBackoff := opts.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = stampBackfillMaxBackoff
	}
	repairInterval := opts.RepairInterval
	if repairInterval <= 0 {
		repairInterval = stampBackfillRepairInterval
	}
	backfiller := CloudResourceStampBackfiller{DB: database, Logger: opts.Logger}
	backoff := initialBackoff
	for {
		release, paused, gateErr := acquireGate(ctx, opts.Gate, "cloud_resource_stamp_backfill")
		if gateErr != nil {
			return gateErr
		}
		if paused {
			if !waitStampBackfill(ctx, backoff) {
				return ctx.Err()
			}
			continue
		}
		_, runErr := func() (CloudResourceStampBackfillResult, error) {
			defer release()
			return backfiller.Run(ctx)
		}()
		if runErr == nil {
			backoff = initialBackoff
			if !waitStampBackfill(ctx, repairInterval) {
				return ctx.Err()
			}
			continue
		} else if ctx.Err() != nil {
			return ctx.Err()
		} else if opts.Logger != nil {
			opts.Logger.ErrorContext(ctx, "cloud resource stamp backfill failed; summary reads stay on the legacy fact-join query until it completes",
				"event_name", "cloud_resource_owner.stamp_backfill.failed", "error", runErr,
				"retry_in_seconds", backoff.Seconds())
		}
		if !waitStampBackfill(ctx, backoff) {
			return ctx.Err()
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// waitStampBackfill waits for d or for ctx to end, reporting whether the
// full wait elapsed.
func waitStampBackfill(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
