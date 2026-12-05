// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"context"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Container-image support retention phases on the retention phase histogram
// (#12152). Both run after the prune transaction, outside it.
const (
	phaseCensusContainerImageSupports = "census_container_image_supports"
	phaseSweepContainerImageSupports  = "sweep_container_image_supports"
)

// containerImageSupportAcceleratedDivisor shortens the wait before the next
// sweep to a sixth of the poll interval after a capped pass.
const containerImageSupportAcceleratedDivisor = 6

// ContainerImageSupportSkipLockTimeout is the Skipped key for batches ended by
// lock_timeout (55P03). A capped pass that also hit lock_timeout keeps the full
// poll interval. The reducer wiring test pins this equal to the storage leaf's
// SkipLockTimeout constant.
const ContainerImageSupportSkipLockTimeout = "lock_timeout"

// ContainerImageSupportSweeper takes the unreferenced container-image support
// set census and, when Deletes is true, removes child supports in bounded
// batches (<= 10k rows/tx) before deleting empty parent support sets (#12152).
type ContainerImageSupportSweeper interface {
	SweepContainerImageSupports(
		ctx context.Context,
		request ContainerImageSupportSweepRequest,
	) (ContainerImageSupportSweepResult, error)
}

// ContainerImageSupportSweepRequest configures one pass.
type ContainerImageSupportSweepRequest struct {
	Deadline    time.Duration
	RowCap      int64
	GraceWindow time.Duration
	Deletes     bool
}

// ContainerImageSupportSweepResult summarizes one pass.
type ContainerImageSupportSweepResult struct {
	UnreferencedSets int64
	CensusSucceeded  bool
	CensusSaturated  bool
	RowsSwept        map[string]int64
	SetsSwept        int
	Skipped          map[string]int
	Batches          int
	Capped           string
	CensusDuration   time.Duration
	SweepDuration    time.Duration
}

// sweepContainerImageSupportsIfDue runs the container-image support census
// whenever due and deletes unreferenced support sets only when
// Policy.ContainerImageSupportRetentionDeletesEnabled is true.
func (r *Runner) sweepContainerImageSupportsIfDue(ctx context.Context, policy Policy) {
	if r.ContainerImageSupportSweeper == nil || ctx.Err() != nil {
		return
	}
	now := r.now()
	if !r.lastContainerImageSupportSweep.IsZero() &&
		now.Sub(r.lastContainerImageSupportSweep) < r.containerImageSupportInterval() {
		return
	}
	r.lastContainerImageSupportSweep = now
	r.containerImageSupportCapped = false
	result, err := r.ContainerImageSupportSweeper.SweepContainerImageSupports(ctx, ContainerImageSupportSweepRequest{
		Deadline:    r.Config.pollInterval() / generationRetentionPredeleteDeadlineDivisor,
		RowCap:      policy.ContainerImageSupportRetentionRowCap,
		GraceWindow: policy.ContainerImageSupportRetentionGraceWindow,
		Deletes:     policy.ContainerImageSupportRetentionDeletesEnabled,
	})
	if err != nil {
		r.recordContainerImageSupportSweepMetrics(ctx, result, result.CensusSucceeded)
		r.recordContainerImageSupportSweepFailure(ctx, err)
		return
	}
	r.containerImageSupportCapped = result.Capped != "" &&
		result.Skipped[ContainerImageSupportSkipLockTimeout] == 0
	r.recordContainerImageSupportSweep(ctx, result, policy.ContainerImageSupportRetentionDeletesEnabled)
}

func (r *Runner) containerImageSupportInterval() time.Duration {
	if r.containerImageSupportCapped {
		return r.Config.pollInterval() / containerImageSupportAcceleratedDivisor
	}
	return r.Config.pollInterval()
}

func (r *Runner) shortenForContainerImageSupportBacklog(wait time.Duration) time.Duration {
	if !r.containerImageSupportCapped {
		return wait
	}
	return min(wait, r.Config.pollInterval()/containerImageSupportAcceleratedDivisor)
}

func (r *Runner) recordContainerImageSupportSweep(
	ctx context.Context,
	result ContainerImageSupportSweepResult,
	deletes bool,
) {
	r.recordContainerImageSupportSweepMetrics(ctx, result, true)
	if r.Logger == nil {
		return
	}
	r.Logger.InfoContext(
		ctx,
		"generation retention container image support sweep completed",
		slog.Bool("deletes_enabled", deletes),
		slog.Int64("unreferenced_sets", result.UnreferencedSets),
		slog.Bool("census_saturated", result.CensusSaturated),
		slog.Any("rows_swept", result.RowsSwept),
		slog.Int("sets_swept", result.SetsSwept),
		slog.Any("skipped", result.Skipped),
		slog.Int("batches", result.Batches),
		slog.String("capped", result.Capped),
		slog.Float64("census_seconds", result.CensusDuration.Seconds()),
		slog.Float64("sweep_seconds", result.SweepDuration.Seconds()),
		telemetry.PhaseAttr(telemetry.PhaseReduction),
	)
}

func (r *Runner) recordContainerImageSupportSweepMetrics(
	ctx context.Context,
	result ContainerImageSupportSweepResult,
	censusSucceeded bool,
) {
	if r.Instruments == nil {
		return
	}
	if censusSucceeded || result.CensusDuration > 0 || result.UnreferencedSets > 0 || result.Batches > 0 {
		r.Instruments.RetentionContainerImageSupportUnreferencedSets.Record(ctx, result.UnreferencedSets)
	}
	for table, rows := range result.RowsSwept {
		if rows > 0 {
			r.Instruments.RetentionContainerImageSupportRowsSwept.Add(ctx, rows, metric.WithAttributes(
				attribute.String("table", table),
			))
		}
	}
	for reason, sets := range result.Skipped {
		if sets > 0 {
			r.Instruments.RetentionContainerImageSupportSetsSkipped.Add(ctx, int64(sets), metric.WithAttributes(
				attribute.String("reason", reason),
			))
		}
	}
	if result.Capped != "" {
		r.Instruments.RetentionContainerImageSupportCapped.Add(ctx, 1, metric.WithAttributes(
			attribute.String("cap", result.Capped),
		))
	}
	if result.CensusDuration > 0 {
		r.Instruments.GenerationRetentionPhaseDuration.Record(ctx, result.CensusDuration.Seconds(), metric.WithAttributes(
			attribute.String("phase", phaseCensusContainerImageSupports),
		))
	}
	if result.SweepDuration > 0 {
		r.Instruments.GenerationRetentionPhaseDuration.Record(ctx, result.SweepDuration.Seconds(), metric.WithAttributes(
			attribute.String("phase", phaseSweepContainerImageSupports),
		))
	}
}

func (r *Runner) recordContainerImageSupportSweepFailure(ctx context.Context, err error) {
	if r.Instruments != nil {
		r.Instruments.GenerationRetentionFailures.Add(ctx, 1, metric.WithAttributes(
			attribute.String("reason", "container_image_support_sweep"),
		))
	}
	if r.Logger != nil {
		r.Logger.ErrorContext(
			ctx,
			"generation retention container image support sweep failed",
			log.Err(err),
			telemetry.FailureClassAttr("generation_retention_container_image_support_sweep_error"),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}
