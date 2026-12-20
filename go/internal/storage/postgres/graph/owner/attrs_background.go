// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore

import (
	"context"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// AttributesBackfillBackgroundOptions configures RunAttributesBackfillBackground.
// Zero durations default to the shared owner-backfill cadence (30s initial
// backoff, 10m max backoff, and 5m repair interval).
type AttributesBackfillBackgroundOptions struct {
	Logger         *slog.Logger
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	RepairInterval time.Duration
	// Gate optionally pauses heavy attempts (#12922). Nil means ungated.
	Gate MaintenanceGate
}

// RunAttributesBackfillBackground runs the #12976 winning_row->'attributes'
// backfill for the life of ctx: the first
// successful pass records CloudResourceAttributesBackfillKey, subsequent passes
// self-heal any rows still missing allowlisted attributes on RepairInterval,
// and transient errors retry with doubling backoff. Returns ctx.Err() on cancel.
func RunAttributesBackfillBackground(ctx context.Context, database db.ExecQueryer, opts AttributesBackfillBackgroundOptions) error {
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
	backfiller := CloudResourceAttributesBackfiller{DB: database, Logger: opts.Logger}
	backoff := initialBackoff
	for {
		release, paused, gateErr := acquireGate(ctx, opts.Gate, "cloud_resource_attrs_backfill")
		if gateErr != nil {
			return gateErr
		}
		if paused {
			if err := waitBackfill(ctx, backoff); err != nil {
				return err
			}
			continue
		}
		_, runErr := func() (CloudResourceAttributesBackfillResult, error) {
			defer release()
			return backfiller.Run(ctx)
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
			opts.Logger.ErrorContext(ctx, "cloud resource attributes backfill failed; retrying after backoff",
				"event_name", "cloud_resource_owner.attrs_backfill.failed",
				"error", runErr,
				"retry_in_seconds", backoff.Seconds(),
			)
		}
		if err := waitBackfill(ctx, backoff); err != nil {
			return err
		}
		backoff = min(backoff*2, maxBackoff)
	}
}
