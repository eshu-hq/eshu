// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/coordinator/reachability"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/gomodules"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// goStaleEvidenceCatchUpInterval bounds how often the projector sweeps one
// bounded rotation page of git repositories for commit-skew stale Go evidence
// (#13294). Quiet repositories that moved off their measured commit once and
// never receive another commit converge through this loop even without another
// repository Ack. projectorGoStaleEvidencePhaseOffset shifts the wall-clock
// bucket relative to ingester (offset 0) so the two binaries do not sweep the
// same page in lockstep.
const (
	goStaleEvidenceCatchUpInterval      = 15 * time.Minute
	projectorGoStaleEvidencePhaseOffset = 997
)

type goStaleEvidencePageSweeper interface {
	SweepRotationPage(ctx context.Context, rotationBucket int64, observedAt time.Time) (gomodules.StaleEvidenceLifecycleResult, error)
}

func newProjectorGoStaleEvidenceFencer(
	store gomodules.Store,
	instruments *telemetry.Instruments,
) gomodules.StaleEvidenceLifecycleFencer {
	return gomodules.NewStaleEvidenceLifecycleFencer(store).
		WithObserver(func(ctx context.Context, fenced int) {
			if instruments == nil || instruments.ActivationDerivedScopesFenced == nil || fenced <= 0 {
				return
			}
			instruments.ActivationDerivedScopesFenced.Add(ctx, int64(fenced), metric.WithAttributes(
				attribute.String(telemetry.MetricDimensionCollectorKind, string(scope.CollectorScannerWorker)),
				attribute.String(telemetry.MetricDimensionEcosystem, scannercomponent.EcosystemGo),
				attribute.String(telemetry.MetricDimensionReason, reachability.FenceReasonStaleEvidence),
			))
		})
}

func runGoStaleEvidenceCatchUpLoop(
	ctx context.Context,
	sweeper goStaleEvidencePageSweeper,
	logger *slog.Logger,
) {
	ticker := time.NewTicker(goStaleEvidenceCatchUpInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			observedAt := now.UTC()
			bucket := gomodules.StaleEvidenceCatchUpBucket(
				observedAt,
				goStaleEvidenceCatchUpInterval,
				projectorGoStaleEvidencePhaseOffset,
			)
			runGoStaleEvidenceCatchUpTick(ctx, sweeper, bucket, observedAt, logger)
		}
	}
}

func runGoStaleEvidenceCatchUpTick(
	ctx context.Context,
	sweeper goStaleEvidencePageSweeper,
	bucket int64,
	observedAt time.Time,
	logger *slog.Logger,
) {
	result, err := sweeper.SweepRotationPage(ctx, bucket, observedAt)
	if err != nil {
		if logger != nil {
			logger.ErrorContext(
				ctx, "go stale evidence catch-up sweep failed",
				telemetry.EventAttr("go_evidence.stale_catchup_failed"),
				"rotation_bucket", bucket,
				"fenced", result.Fenced,
				"holders_reopened", result.HoldersReopened,
				"error", err,
			)
		}
		return
	}
	if logger != nil && result.Fenced > 0 {
		logger.InfoContext(
			ctx, "go stale evidence catch-up sweep fenced stale generations",
			telemetry.EventAttr("go_evidence.stale_catchup_fenced"),
			"rotation_bucket", bucket,
			"evaluated", result.Evaluated,
			"fenced", result.Fenced,
			"holders_reopened", result.HoldersReopened,
			"history_pruned", result.HistoryPruned,
		)
	}
}
