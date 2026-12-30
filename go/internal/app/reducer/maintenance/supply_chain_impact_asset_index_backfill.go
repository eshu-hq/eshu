// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"log/slog"
	"math"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Stage 2B-1 catalog/asset index backfill (#11943). One elected reducer steps
// supplychainindex.BackfillRunner (which also steps the v2 owner-scope fill)
// while ESHU_SUPPLY_CHAIN_IMPACT_ASSET_INDEX_BACKFILL_ENABLED is on (the
// default since #12921; set it false to disable). Pace and
// pause limits use the calibrated defaults from the retired owner-scope fill
// without restoring its standalone v1 loop, env vars, or telemetry.

const (
	assetIndexBackfillLockID       = 10884
	assetIndexBackfillPassSteps    = 200
	assetIndexBackfillPassBudget   = time.Minute
	assetIndexBackfillPausedPoll   = time.Minute
	assetIndexBackfillCompletePoll = 5 * time.Minute
)

type assetIndexBackfillOutcome int

const (
	assetIndexBackfillRan assetIndexBackfillOutcome = iota
	assetIndexBackfillPaused
	assetIndexBackfillComplete
)

func assetIndexBackfillDelay(rows int64) time.Duration {
	if rows <= 0 {
		return 0
	}
	ns := float64(rows) * 16000 / 8_000_000_000 * float64(time.Hour)
	if ns <= 0 {
		return 0
	}
	if ns >= float64(math.MaxInt64) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(ns)
}

func assetIndexBackfillLimits() supplyevidence.StableKeyFillLimits {
	return supplyevidence.StableKeyFillLimits{MaxReplayLag: 60 * time.Second, MinFreeDiskBytes: 0}
}

func startAssetIndexBackfillIfEnabled(ctx context.Context, consumerAllowed bool, getenv func(string) string, database *sql.DB, instruments *telemetry.Instruments, logger *slog.Logger) func() {
	if !consumerAllowed || database == nil {
		return func() {}
	}
	stage2B := loadSupplyChainImpactStage2BConfig(getenv)
	if !stage2B.AssetIndexBackfillEnabled {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := runSupplyChainImpactAssetIndexBackfill(ctx, database, stage2B.AssetOwnedEvaluationEnabled, instruments, logger); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("supply chain impact asset index backfill stopped", "error", err)
		}
	}()
	return func() { <-done }
}

func newAssetIndexBackfillRunner(database *sql.DB, assetOwnedEvaluationEnabled bool, instruments *telemetry.Instruments, logger *slog.Logger) supplychainindex.BackfillRunner {
	sqldb := postgres.SQLDB{DB: database}
	ownerV2 := supplyevidence.SupplyChainImpactOwnerScopeFill{DB: sqldb, MarkerName: supplyevidence.SupplyChainImpactOwnerScopeFillV2Marker}
	store := supplychainindex.NewStore(sqldb).WithInstruments(instruments).WithManifestReader(supplyfanout.SupplyChainImpactFanOutStore{DB: sqldb, Beginner: sqldb, Instruments: instruments})
	return supplychainindex.BackfillRunner{
		Store: store, AssetOwnedEvaluationEnabled: assetOwnedEvaluationEnabled, Logger: logger,
		ExtractVulnCatalogKeys: supplychaincore.ExtractVulnCatalogKeys,
		ExtractAssetKeys:       supplychaincore.ExtractAssetKeys,
		OwnerScopeV2Fn: func(stepCtx context.Context) (bool, int64, error) {
			rep, err := ownerV2.RunStep(stepCtx)
			return rep.Complete, rep.Filled, err
		},
	}
}

func runSupplyChainImpactAssetIndexBackfill(ctx context.Context, database *sql.DB, assetOwnedEvaluationEnabled bool, instruments *telemetry.Instruments, logger *slog.Logger) error {
	runner := newAssetIndexBackfillRunner(database, assetOwnedEvaluationEnabled, instruments, logger)
	probe := supplyevidence.StableKeyFillProbe{DB: postgres.SQLDB{DB: database}}
	for {
		outcome, err := runAssetIndexBackfillLeaderPass(ctx, database, probe.Read, runner.RunStep, logger)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		wait := assetIndexBackfillPausedPoll
		switch {
		case err != nil:
			if logger != nil {
				logger.Error("supply chain impact asset index backfill pass failed", "error", err)
			}
		case outcome == assetIndexBackfillComplete:
			wait = assetIndexBackfillCompletePoll
		case outcome == assetIndexBackfillRan:
			wait = supportsBackfillFastPoll
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func runAssetIndexBackfillLeaderPass(ctx context.Context, database *sql.DB, probeFn func(context.Context) (supplyevidence.StableKeyFillPauseState, error), stepFn func(context.Context) (supplychainindex.BackfillStepReport, error), logger *slog.Logger) (assetIndexBackfillOutcome, error) {
	outcome := assetIndexBackfillRan
	ran, err := withAdvisoryLeadership(ctx, database, supportsBackfillAdvisoryLockClass, assetIndexBackfillLockID, func(passCtx context.Context) error {
		o, stepErr := runAssetIndexBackfillPass(passCtx, probeFn, stepFn, logger)
		outcome = o
		return stepErr
	})
	if err != nil {
		return assetIndexBackfillRan, err
	}
	if !ran {
		return assetIndexBackfillPaused, nil
	}
	return outcome, nil
}

func runAssetIndexBackfillPass(ctx context.Context, probeFn func(context.Context) (supplyevidence.StableKeyFillPauseState, error), stepFn func(context.Context) (supplychainindex.BackfillStepReport, error), logger *slog.Logger) (assetIndexBackfillOutcome, error) {
	deadline := time.Now().Add(assetIndexBackfillPassBudget)
	limits := assetIndexBackfillLimits()
	for i := 0; i < assetIndexBackfillPassSteps && time.Now().Before(deadline); i++ {
		state, probeErr := probeFn(ctx)
		reason := telemetry.SupplyChainImpactStableKeyFillPauseProbeError
		if probeErr == nil {
			reason = limits.PauseReason(state)
		}
		if reason != "" {
			if logger != nil {
				logger.Warn("supply chain impact asset index backfill paused", "reason", reason, "error", probeErr)
			}
			return assetIndexBackfillPaused, nil
		}
		rep, stepErr := stepFn(ctx)
		if stepErr != nil {
			return assetIndexBackfillRan, stepErr
		}
		if rep.Complete {
			return assetIndexBackfillComplete, nil
		}
		if rep.AwaitingAssetOwnedEval {
			return assetIndexBackfillPaused, nil
		}
		if rep.Marker == supplychainindex.MarkerAssetOwnedEvalV1 && rep.ScopesProcessed == 0 && rep.RowsWritten == 0 {
			return assetIndexBackfillRan, nil
		}
		if delay := assetIndexBackfillDelay(rep.RowsWritten); delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return assetIndexBackfillRan, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return assetIndexBackfillRan, nil
}
