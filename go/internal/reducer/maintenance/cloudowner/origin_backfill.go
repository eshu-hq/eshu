// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudowner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// OriginBackfiller records the #12444 origin-inputs materializer marker.
// It blocks for the life of ctx: the first successful pass records the
// marker, failed attempts retry with the implementation's own backoff,
// and marker-present repair passes repeat on its repair interval. It
// returns ctx.Err() when ctx ends.
type OriginBackfiller interface {
	MaterializeCloudResourceOrigins(ctx context.Context) error
}

// OriginBackfillRunner starts the #12444 origin materializer so readers
// can leave the legacy fact-backed origin path without an operator step.
type OriginBackfillRunner struct {
	Backfiller OriginBackfiller
	Logger     *slog.Logger
	Clock      clock.Clock
}

func (r *OriginBackfillRunner) now() time.Time {
	if r.Clock != nil {
		return r.Clock.Now()
	}
	return clock.System().Now()
}

// Run blocks for the life of ctx, converting the context error to nil
// (clean shutdown). A non-retryable failure stops the reducer.
func (r *OriginBackfillRunner) Run(ctx context.Context) error {
	if r == nil || r.Backfiller == nil {
		return errors.New("cloud resource origin backfill runner: backfiller is required")
	}
	start := r.now()
	if r.Logger != nil {
		r.Logger.InfoContext(ctx, "cloud resource origin materialize runner started",
			"event_name", "cloud_resource_origin.materialize.runner",
			telemetry.PhaseAttr(telemetry.PhaseReduction))
	}
	if err := r.Backfiller.MaterializeCloudResourceOrigins(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("cloud resource origin materialize: %w", err)
	}
	if r.Logger != nil {
		r.Logger.InfoContext(ctx, "cloud resource origin materialize runner finished",
			"event_name", "cloud_resource_origin.materialize.runner",
			"duration_seconds", r.now().Sub(start).Seconds(),
			telemetry.PhaseAttr(telemetry.PhaseReduction))
	}
	return nil
}
