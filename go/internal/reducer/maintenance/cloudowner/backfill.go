// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudowner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// StampBackfiller records the #12438 owner-stamp backfill marker. It blocks
// for the life of ctx: the first successful pass records the marker,
// failed attempts retry with the implementation's own backoff, and
// marker-present repair passes repeat on its repair interval, stamping
// post-marker rows. It returns ctx.Err() when ctx ends.
type StampBackfiller interface {
	BackfillCloudResourceStamps(ctx context.Context) error
}

// StampBackfillRunner starts the #12438 stamp backfill so a fresh install, a
// wiped database, or a marker bump reaches the stamped summary query without
// an operator step. The backfill's retry, backoff, and logs live behind the
// StampBackfiller port; the runner owns only the process lifetime.
type StampBackfillRunner struct {
	Backfiller StampBackfiller
	Logger     *slog.Logger
	Clock      clock.Clock
}

func (r *StampBackfillRunner) now() time.Time {
	if r.Clock != nil {
		return r.Clock.Now()
	}
	return clock.System().Now()
}

// Run blocks for the life of ctx: the production StampBackfiller records
// the marker on its first successful pass and then repeats marker-present
// repair passes on its repair interval, returning only the context error.
// Run converts that context error to nil, because a cancelled context is a
// clean shutdown. A failure the StampBackfiller does not retry itself is
// returned wrapped, which stops the reducer. The finished log below fires
// only when a StampBackfiller implementation returns nil (the production
// one does not), so steady state is observed through the per-pass backfill
// and post-marker repair logs, not a runner finish line.
func (r *StampBackfillRunner) Run(ctx context.Context) error {
	if r == nil || r.Backfiller == nil {
		return errors.New("cloud resource stamp backfill runner: backfiller is required")
	}
	start := r.now()
	if r.Logger != nil {
		r.Logger.InfoContext(ctx, "cloud resource stamp backfill runner started",
			"event_name", "cloud_resource_owner.stamp_backfill.runner",
			telemetry.PhaseAttr(telemetry.PhaseReduction))
	}
	if err := r.Backfiller.BackfillCloudResourceStamps(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("cloud resource stamp backfill: %w", err)
	}
	if r.Logger != nil {
		r.Logger.InfoContext(ctx, "cloud resource stamp backfill runner finished",
			"event_name", "cloud_resource_owner.stamp_backfill.runner",
			"duration_seconds", r.now().Sub(start).Seconds(),
			telemetry.PhaseAttr(telemetry.PhaseReduction))
	}
	return nil
}
