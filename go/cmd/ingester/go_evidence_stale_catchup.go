// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/coordinator/reachability"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/gomodules"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	ingesterGoStaleEvidenceCatchUpInterval = 15 * time.Minute
	ingesterGoStaleEvidencePhaseOffset     = 0
)

type ingesterGoStaleEvidencePageSweeper interface {
	SweepRotationPage(ctx context.Context, rotationBucket int64, observedAt time.Time) (gomodules.StaleEvidenceLifecycleResult, error)
}

func newIngesterGoStaleEvidenceFencer(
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

func startIngesterGoStaleEvidenceCatchUp(
	ctx context.Context,
	sweeper ingesterGoStaleEvidencePageSweeper,
	logger *slog.Logger,
) func() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		runIngesterGoStaleEvidenceCatchUpLoop(ctx, sweeper, logger)
	}()
	return wg.Wait
}

func runIngesterGoStaleEvidenceCatchUpLoop(
	ctx context.Context,
	sweeper ingesterGoStaleEvidencePageSweeper,
	logger *slog.Logger,
) {
	ticker := time.NewTicker(ingesterGoStaleEvidenceCatchUpInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			observedAt := now.UTC()
			bucket := gomodules.StaleEvidenceCatchUpBucket(
				observedAt,
				ingesterGoStaleEvidenceCatchUpInterval,
				ingesterGoStaleEvidencePhaseOffset,
			)
			runIngesterGoStaleEvidenceCatchUpTick(ctx, sweeper, bucket, observedAt, logger)
		}
	}
}

func runIngesterGoStaleEvidenceCatchUpTick(
	ctx context.Context,
	sweeper ingesterGoStaleEvidencePageSweeper,
	bucket int64,
	observedAt time.Time,
	logger *slog.Logger,
) {
	result, err := sweeper.SweepRotationPage(ctx, bucket, observedAt)
	if err != nil {
		if logger != nil {
			logger.ErrorContext(
				ctx, "ingester go stale evidence catch-up sweep failed",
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
			ctx, "ingester go stale evidence catch-up sweep fenced stale generations",
			telemetry.EventAttr("go_evidence.stale_catchup_fenced"),
			"rotation_bucket", bucket,
			"evaluated", result.Evaluated,
			"fenced", result.Fenced,
			"holders_reopened", result.HoldersReopened,
			"history_pruned", result.HistoryPruned,
		)
	}
}
