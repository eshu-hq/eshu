// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The owner_scope_id fill runner (#11943 Stage 2A). One elected reducer fills
// supply_chain_impact_finding_supports.owner_scope_id on pre-Stage-1 rows in
// chunks of at most 500 under each scope generation's conflict-domain lock,
// paced to a WAL budget and paused on replica replay lag, running index builds,
// or an explicit free-disk floor. Default off (matching sibling stable-key and
// key-presence fills) so operators opt in via
// ESHU_SUPPLY_CHAIN_IMPACT_OWNER_SCOPE_FILL_ENABLED=true; calibrated from live
// PG18.6 WAL measurement across all 21 supports indexes to 16,000 bytes/row
// with MinFreeDiskBytes=0 (externally monitored disk).

const (
	ownerScopeFillEnabledEnv       = "ESHU_SUPPLY_CHAIN_IMPACT_OWNER_SCOPE_FILL_ENABLED"
	ownerScopeFillWALBytesHourEnv  = "ESHU_SUPPLY_CHAIN_IMPACT_OWNER_SCOPE_FILL_WAL_BYTES_PER_HOUR"
	ownerScopeFillWALBytesRowEnv   = "ESHU_SUPPLY_CHAIN_IMPACT_OWNER_SCOPE_FILL_WAL_BYTES_PER_ROW"
	ownerScopeFillMinFreeDiskEnv   = "ESHU_SUPPLY_CHAIN_IMPACT_OWNER_SCOPE_FILL_MIN_FREE_DISK_BYTES"
	ownerScopeFillMaxReplayLagEnv  = "ESHU_SUPPLY_CHAIN_IMPACT_OWNER_SCOPE_FILL_MAX_REPLAY_LAG"
	ownerScopeFillAdvisoryLockID   = 10883
	assetIndexBackfillLockID       = 10884
	ownerScopeFillPassSteps        = 200
	ownerScopeFillPassBudget       = time.Minute
	ownerScopeFillPausedPoll       = time.Minute
	ownerScopeFillCompletePoll     = 5 * time.Minute
	defaultOwnerScopeFillBytesHour = int64(8_000_000_000)
	defaultOwnerScopeFillBytesRow  = int64(16000)
	defaultOwnerScopeFillMinDisk   = int64(0)
	defaultOwnerScopeFillMaxLag    = 60 * time.Second
)

// ownerScopeFillConfig is the owner_scope_id fill's operator configuration.
type ownerScopeFillConfig struct {
	Enabled bool
	Pace    postgres.StableKeyFillPace
	Limits  postgres.StableKeyFillLimits
}

// loadOwnerScopeFillConfig reads the owner_scope_id fill environment. An unset,
// unparsable, or non-positive value keeps the default; for the two pause limits
// "0" explicitly disables the condition. Enabled is false unless
// ESHU_SUPPLY_CHAIN_IMPACT_OWNER_SCOPE_FILL_ENABLED parses true.
func loadOwnerScopeFillConfig(getenv func(string) string) ownerScopeFillConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	cfg := ownerScopeFillConfig{
		Pace:   postgres.StableKeyFillPace{BytesPerHour: defaultOwnerScopeFillBytesHour, BytesPerRow: defaultOwnerScopeFillBytesRow},
		Limits: postgres.StableKeyFillLimits{MaxReplayLag: defaultOwnerScopeFillMaxLag, MinFreeDiskBytes: defaultOwnerScopeFillMinDisk},
	}
	if enabled, err := strconv.ParseBool(strings.TrimSpace(getenv(ownerScopeFillEnabledEnv))); err == nil {
		cfg.Enabled = enabled
	}
	if v, err := strconv.ParseInt(strings.TrimSpace(getenv(ownerScopeFillWALBytesHourEnv)), 10, 64); err == nil && v > 0 {
		cfg.Pace.BytesPerHour = v
	}
	if v, err := strconv.ParseInt(strings.TrimSpace(getenv(ownerScopeFillWALBytesRowEnv)), 10, 64); err == nil && v > 0 {
		cfg.Pace.BytesPerRow = v
	}
	if v, err := strconv.ParseInt(strings.TrimSpace(getenv(ownerScopeFillMinFreeDiskEnv)), 10, 64); err == nil && v >= 0 {
		cfg.Limits.MinFreeDiskBytes = v
	}
	if v, err := time.ParseDuration(strings.TrimSpace(getenv(ownerScopeFillMaxReplayLagEnv))); err == nil && v >= 0 {
		cfg.Limits.MaxReplayLag = v
	}
	return cfg
}

type ownerScopeFillDeps struct {
	step        func(context.Context) (postgres.SupplyChainImpactOwnerScopeFillReport, error)
	probe       func(context.Context) (postgres.StableKeyFillPauseState, error)
	cfg         ownerScopeFillConfig
	instruments *telemetry.Instruments
	logger      *slog.Logger
	sleep       func(context.Context, time.Duration) error
	now         func() time.Time
}

func (d ownerScopeFillDeps) wait(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	if d.sleep != nil {
		return d.sleep(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (d ownerScopeFillDeps) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

type ownerScopeFillOutcome int

const (
	ownerScopeFillRan ownerScopeFillOutcome = iota
	ownerScopeFillComplete
	ownerScopeFillPaused
)

func runOwnerScopeFillPass(ctx context.Context, d ownerScopeFillDeps) (ownerScopeFillOutcome, error) {
	deadline := d.clock().Add(ownerScopeFillPassBudget)
	for i := 0; i < ownerScopeFillPassSteps && d.clock().Before(deadline); i++ {
		state, probeErr := d.probe(ctx)
		reason := telemetry.SupplyChainImpactOwnerScopeFillPauseProbeError
		if probeErr == nil {
			reason = d.cfg.Limits.PauseReason(state)
		}
		if reason != "" {
			d.instruments.RecordSupplyChainImpactOwnerScopeFillPause(ctx, reason)
			if d.logger != nil {
				d.logger.Warn("supply chain impact owner scope fill paused", "reason", reason, "error", probeErr)
			}
			return ownerScopeFillPaused, nil
		}
		report, err := d.step(ctx)
		if err != nil {
			d.instruments.RecordSupplyChainImpactOwnerScopeFillStep(ctx, telemetry.SupplyChainImpactOwnerScopeFillStepFailed)
			return ownerScopeFillRan, err
		}
		d.instruments.RecordSupplyChainImpactOwnerScopeFillStep(ctx, ownerScopeFillStepOutcome(report))
		d.instruments.RecordSupplyChainImpactOwnerScopeFillRows(ctx, telemetry.SupplyChainImpactOwnerScopeFillRowsFilled, report.Filled)
		d.instruments.RecordSupplyChainImpactOwnerScopeFillRows(ctx, telemetry.SupplyChainImpactOwnerScopeFillRowsSkipped, report.Skipped)
		if report.Complete {
			d.instruments.RecordSupplyChainImpactOwnerScopeFillComplete(ctx, true)
			if d.logger != nil {
				d.logger.Info("supply chain impact owner scope fill complete")
			}
			return ownerScopeFillComplete, nil
		}
		d.instruments.RecordSupplyChainImpactOwnerScopeFillComplete(ctx, false)
		if err := d.wait(ctx, d.cfg.Pace.Delay(report.Filled)); err != nil {
			return ownerScopeFillRan, err
		}
	}
	return ownerScopeFillRan, nil
}

func ownerScopeFillStepOutcome(r postgres.SupplyChainImpactOwnerScopeFillReport) string {
	switch {
	case r.Complete:
		return telemetry.SupplyChainImpactOwnerScopeFillStepComplete
	case r.Verified && r.Missing > 0:
		return telemetry.SupplyChainImpactOwnerScopeFillStepGap
	case r.Verified:
		return telemetry.SupplyChainImpactOwnerScopeFillStepVerify
	default:
		return telemetry.SupplyChainImpactOwnerScopeFillStepChunk
	}
}

func startSupplyChainImpactOwnerScopeFill(ctx context.Context, cfg ownerScopeFillConfig, run func(context.Context) error, logger *slog.Logger) func() {
	if !cfg.Enabled {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := run(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("supply chain impact owner scope fill stopped", "error", err)
		}
	}()
	return func() { <-done }
}

func startOwnerScopeFillIfEnabled(
	ctx context.Context,
	getenv func(string) string,
	database *sql.DB,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) func() {
	cfg := loadOwnerScopeFillConfig(getenv)
	return startSupplyChainImpactOwnerScopeFill(ctx, cfg, func(runCtx context.Context) error {
		return runSupplyChainImpactOwnerScopeFill(runCtx, database, cfg, instruments, logger)
	}, logger)
}

func runSupplyChainImpactOwnerScopeFill(
	ctx context.Context, database *sql.DB, cfg ownerScopeFillConfig, instruments *telemetry.Instruments, logger *slog.Logger,
) error {
	fill := postgres.SupplyChainImpactOwnerScopeFill{DB: postgres.SQLDB{DB: database}}
	probe := postgres.StableKeyFillProbe{DB: postgres.SQLDB{DB: database}}
	deps := ownerScopeFillDeps{
		step: fill.RunStep, probe: probe.Read, cfg: cfg, instruments: instruments, logger: logger,
	}
	for {
		outcome := ownerScopeFillRan
		ran, err := withAdvisoryLeadership(ctx, database, supportsBackfillAdvisoryLockClass, ownerScopeFillAdvisoryLockID,
			func(passCtx context.Context) error {
				var passErr error
				outcome, passErr = runOwnerScopeFillPass(passCtx, deps)
				return passErr
			})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		wait := ownerScopeFillPausedPoll
		switch {
		case err != nil:
			if logger != nil {
				logger.Error("supply chain impact owner scope fill pass failed", "error", err)
			}
		case ran && outcome == ownerScopeFillComplete:
			wait = ownerScopeFillCompletePoll
		case ran && outcome == ownerScopeFillRan:
			wait = supportsBackfillFastPoll
		}
		if err := deps.wait(ctx, wait); err != nil {
			return err
		}
	}
}

func startAssetIndexBackfillIfEnabled(
	ctx context.Context,
	getenv func(string) string,
	database *sql.DB,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) func() {
	stage2B := loadSupplyChainImpactStage2BConfig(getenv)
	if !stage2B.AssetIndexBackfillEnabled {
		return func() {}
	}
	paceCfg := loadOwnerScopeFillConfig(getenv)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := runSupplyChainImpactAssetIndexBackfill(ctx, database, paceCfg, stage2B.AssetOwnedEvaluationEnabled, instruments, logger); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("supply chain impact asset index backfill stopped", "error", err)
		}
	}()
	return func() { <-done }
}

func newAssetIndexBackfillRunner(
	database *sql.DB,
	assetOwnedEvaluationEnabled bool,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) supplychainindex.BackfillRunner {
	sqldb := postgres.SQLDB{DB: database}
	ownerV2 := postgres.SupplyChainImpactOwnerScopeFill{
		DB:         sqldb,
		MarkerName: postgres.SupplyChainImpactOwnerScopeFillV2Marker,
	}
	store := supplychainindex.NewStore(sqldb).
		WithInstruments(instruments).
		WithManifestReader(postgres.SupplyChainImpactFanOutStore{DB: sqldb, Beginner: sqldb, Instruments: instruments})
	return supplychainindex.BackfillRunner{
		Store:                       store,
		AssetOwnedEvaluationEnabled: assetOwnedEvaluationEnabled,
		Logger:                      logger,
		OwnerScopeV2Fn: func(stepCtx context.Context) (bool, int64, error) {
			rep, err := ownerV2.RunStep(stepCtx)
			return rep.Complete, rep.Filled, err
		},
	}
}

func runSupplyChainImpactAssetIndexBackfill(
	ctx context.Context,
	database *sql.DB,
	paceCfg ownerScopeFillConfig,
	assetOwnedEvaluationEnabled bool,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) error {
	sqldb := postgres.SQLDB{DB: database}
	runner := newAssetIndexBackfillRunner(database, assetOwnedEvaluationEnabled, instruments, logger)
	probe := postgres.StableKeyFillProbe{DB: sqldb}
	for {
		outcome, err := runAssetIndexBackfillLeaderPass(ctx, database, paceCfg, probe.Read, runner.RunStep, instruments, logger)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		wait := ownerScopeFillPausedPoll
		switch {
		case err != nil:
			if logger != nil {
				logger.Error("supply chain impact asset index backfill pass failed", "error", err)
			}
		case outcome == ownerScopeFillComplete:
			wait = ownerScopeFillCompletePoll
		case outcome == ownerScopeFillRan:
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

func runAssetIndexBackfillLeaderPass(
	ctx context.Context,
	database *sql.DB,
	paceCfg ownerScopeFillConfig,
	probeFn func(context.Context) (postgres.StableKeyFillPauseState, error),
	stepFn func(context.Context) (supplychainindex.BackfillStepReport, error),
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (ownerScopeFillOutcome, error) {
	outcome := ownerScopeFillRan
	ran, err := withAdvisoryLeadership(ctx, database, supportsBackfillAdvisoryLockClass, assetIndexBackfillLockID,
		func(passCtx context.Context) error {
			o, stepErr := runAssetIndexBackfillPass(passCtx, paceCfg, probeFn, stepFn, instruments, logger)
			outcome = o
			return stepErr
		})
	if err != nil {
		return ownerScopeFillRan, err
	}
	if !ran {
		return ownerScopeFillPaused, nil
	}
	return outcome, nil
}

func runAssetIndexBackfillPass(
	ctx context.Context,
	paceCfg ownerScopeFillConfig,
	probeFn func(context.Context) (postgres.StableKeyFillPauseState, error),
	stepFn func(context.Context) (supplychainindex.BackfillStepReport, error),
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (ownerScopeFillOutcome, error) {
	deadline := time.Now().Add(ownerScopeFillPassBudget)
	for i := 0; i < ownerScopeFillPassSteps && time.Now().Before(deadline); i++ {
		state, probeErr := probeFn(ctx)
		reason := telemetry.SupplyChainImpactOwnerScopeFillPauseProbeError
		if probeErr == nil {
			reason = paceCfg.Limits.PauseReason(state)
		}
		if reason != "" {
			instruments.RecordSupplyChainImpactOwnerScopeFillPause(ctx, reason)
			if logger != nil {
				logger.Warn("supply chain impact asset index backfill paused", "reason", reason, "error", probeErr)
			}
			return ownerScopeFillPaused, nil
		}
		rep, stepErr := stepFn(ctx)
		if stepErr != nil {
			return ownerScopeFillRan, stepErr
		}
		if rep.Complete {
			return ownerScopeFillComplete, nil
		}
		if rep.AwaitingAssetOwnedEval {
			return ownerScopeFillPaused, nil
		}
		if rep.Marker == supplychainindex.MarkerAssetOwnedEvalV1 && rep.ScopesProcessed == 0 && rep.RowsWritten == 0 {
			return ownerScopeFillRan, nil
		}
		if delay := paceCfg.Pace.Delay(rep.RowsWritten); delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ownerScopeFillRan, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return ownerScopeFillRan, nil
}

func startSupplyChainImpactStage2Loops(
	ctx context.Context,
	consumerAllowed bool,
	getenv func(string) string,
	db *sql.DB,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) func() {
	waitOwnerScopeFill := startOwnerScopeFillIfEnabled(ctx, getenv, db, instruments, logger)
	waitAssetIndexBackfill := startAssetIndexBackfillIfEnabled(ctx, getenv, db, instruments, logger)
	waitAssetDirtyTriggerConsumer := startAssetDirtyTriggerConsumerIfEnabled(ctx, consumerAllowed, getenv, db, instruments, logger)
	// The legacy retraction sweep runs only on the maintenance consumer:
	// non-maintenance reducers must never elect or delete legacy rows.
	waitLegacyVulnIntelRetract := startLegacyVulnIntelRetractIfCutoverEnabled(ctx, consumerAllowed, getenv, db, instruments, logger)
	return func() {
		waitAssetDirtyTriggerConsumer()
		waitLegacyVulnIntelRetract()
		waitAssetIndexBackfill()
		waitOwnerScopeFill()
	}
}
