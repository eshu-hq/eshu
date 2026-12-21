// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore

import (
	"context"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// OriginBackfillBackgroundOptions configures RunOriginBackfillBackground.
// Zero values use the shared owner-backfill cadence defaults (30s doubling to
// 10m on failure, 5m between repair passes).
type OriginBackfillBackgroundOptions struct {
	Logger         *slog.Logger
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	RepairInterval time.Duration
	// Gate optionally pauses heavy attempts (#12922). Nil means ungated.
	Gate MaintenanceGate
}

// RunOriginBackfillBackground runs the #12444 origin materializer for the
// life of ctx. The first successful pass records the marker; after that
// the loop repeats on the repair interval, re-running the active pass and
// pruning rows whose generation is no longer active, so a new generation's
// origin inputs are adopted within one interval plus pass duration instead
// of at the next reducer boot. A failed attempt is logged and retried
// after a doubling backoff. It returns ctx.Err() when ctx ends.
func RunOriginBackfillBackground(ctx context.Context, database db.ExecQueryer, opts OriginBackfillBackgroundOptions) error {
	initialBackoff := opts.InitialBackoff
	if initialBackoff <= 0 {
		initialBackoff = backfillInitialBackoff
	}
	maxBackoff := opts.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = backfillMaxBackoff
	}
	repairInterval := opts.RepairInterval
	if repairInterval <= 0 {
		repairInterval = backfillRepairInterval
	}
	materializer := CloudResourceOriginMaterializer{DB: database, Logger: opts.Logger}
	backoff := initialBackoff
	for {
		release, paused, gateErr := acquireGate(ctx, opts.Gate, "cloud_resource_origin_backfill")
		if gateErr != nil {
			return gateErr
		}
		if paused {
			if err := waitBackfill(ctx, backoff); err != nil {
				return err
			}
			continue
		}
		_, runErr := func() (CloudResourceOriginMaterializeResult, error) {
			defer release()
			return materializer.Run(ctx)
		}()
		if runErr == nil {
			backoff = initialBackoff
			if err := waitBackfill(ctx, repairInterval); err != nil {
				return err
			}
			continue
		} else if ctx.Err() != nil {
			return ctx.Err()
		} else if opts.Logger != nil {
			opts.Logger.ErrorContext(ctx, "cloud resource origin materialize failed; origin reads stay on the legacy fact path until it completes",
				"event_name", "cloud_resource_origin.materialize.failed", "error", runErr,
				"retry_in_seconds", backoff.Seconds())
		}
		if err := waitBackfill(ctx, backoff); err != nil {
			return err
		}
		backoff = min(backoff*2, maxBackoff)
	}
}
