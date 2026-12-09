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
)

// StampBackfillBackgroundOptions configures RunStampBackfillBackground. Zero
// backoffs use the defaults (30s doubling up to 10m), matching the infra
// inventory backfill's background cadence.
type StampBackfillBackgroundOptions struct {
	Logger         *slog.Logger
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
}

// RunStampBackfillBackground runs the #12438 stamp backfill until one Run
// succeeds or ctx ends. This cadence is boot-only: it runs once per process
// life (retrying failures), never on a timer, so a marker-present Run's
// post-marker stamp repair lands on the next reducer boot. A failed attempt
// (a transient Postgres error, a replica still applying migrations) is
// logged and retried after a doubling backoff, so count_cloud_resources
// does not stay on the legacy fact-join query until the process restarts.
// It returns nil after a successful Run and ctx.Err() if ctx ends first.
func RunStampBackfillBackground(ctx context.Context, database db.ExecQueryer, opts StampBackfillBackgroundOptions) error {
	backoff := opts.InitialBackoff
	if backoff <= 0 {
		backoff = stampBackfillInitialBackoff
	}
	maxBackoff := opts.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = stampBackfillMaxBackoff
	}
	backfiller := CloudResourceStampBackfiller{DB: database, Logger: opts.Logger}
	for {
		if _, err := backfiller.Run(ctx); err == nil {
			return nil
		} else if ctx.Err() != nil {
			return ctx.Err()
		} else if opts.Logger != nil {
			opts.Logger.ErrorContext(ctx, "cloud resource stamp backfill failed; summary reads stay on the legacy fact-join query until it completes",
				"event_name", "cloud_resource_owner.stamp_backfill.failed", "error", err,
				"retry_in_seconds", backoff.Seconds())
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		backoff = min(backoff*2, maxBackoff)
	}
}
