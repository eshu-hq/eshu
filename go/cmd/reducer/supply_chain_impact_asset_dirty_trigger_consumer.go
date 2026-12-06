// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The coalesced asset dirty-trigger consumer runner (#11943 Stage 2A).
// Multiple workers claim rows concurrently using FOR UPDATE SKIP LOCKED leases
// (never a single-leader advisory lock, never inline impact evaluation) and
// hand each claimed asset scope off to fact_work_items before CAS-deleting
// its dirty_version.

const (
	assetDirtyTriggerConsumerEnabledEnv       = "ESHU_SUPPLY_CHAIN_IMPACT_ASSET_DIRTY_TRIGGER_CONSUMER_ENABLED"
	assetDirtyTriggerConsumerWorkersEnv       = "ESHU_SUPPLY_CHAIN_IMPACT_ASSET_DIRTY_TRIGGER_CONSUMER_WORKERS"
	assetDirtyTriggerConsumerBatchSizeEnv     = "ESHU_SUPPLY_CHAIN_IMPACT_ASSET_DIRTY_TRIGGER_CONSUMER_BATCH_SIZE"
	assetDirtyTriggerConsumerLeaseDurationEnv = "ESHU_SUPPLY_CHAIN_IMPACT_ASSET_DIRTY_TRIGGER_CONSUMER_LEASE_DURATION"
	assetDirtyTriggerConsumerPollIntervalEnv  = "ESHU_SUPPLY_CHAIN_IMPACT_ASSET_DIRTY_TRIGGER_CONSUMER_POLL_INTERVAL"
	assetDirtyTriggerConsumerBackoffEnv       = "ESHU_SUPPLY_CHAIN_IMPACT_ASSET_DIRTY_TRIGGER_CONSUMER_BACKOFF"
	assetIndexBackfillEnabledEnv              = "ESHU_SUPPLY_CHAIN_IMPACT_ASSET_INDEX_BACKFILL_ENABLED"
	assetOwnedEvaluationEnabledEnv            = "ESHU_SUPPLY_CHAIN_IMPACT_ASSET_OWNED_EVALUATION_ENABLED"
	vulnIntelCutoverEnabledEnv                = "ESHU_SUPPLY_CHAIN_IMPACT_VULN_INTEL_CUTOVER_ENABLED"
	defaultAssetDirtyTriggerWorkers           = 2
	defaultAssetDirtyTriggerBatchSize         = 32
	defaultAssetDirtyTriggerLeaseDuration     = 60 * time.Second
	defaultAssetDirtyTriggerPollInterval      = 2 * time.Second
	defaultAssetDirtyTriggerBackoff           = 30 * time.Second
	minAssetDirtyTriggerLeaseDuration         = 5 * time.Second
	minAssetDirtyTriggerPollInterval          = 100 * time.Millisecond
	minAssetDirtyTriggerBackoff               = time.Second
)

type assetDirtyTriggerConsumerConfig struct {
	Enabled         bool
	Workers         int
	BatchSize       int
	LeaseDuration   time.Duration
	PollInterval    time.Duration
	BackoffDuration time.Duration
}

func loadAssetDirtyTriggerConsumerConfig(getenv func(string) string, defaultEnabled bool) assetDirtyTriggerConsumerConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	cfg := assetDirtyTriggerConsumerConfig{
		Enabled:         defaultEnabled,
		Workers:         defaultAssetDirtyTriggerWorkers,
		BatchSize:       defaultAssetDirtyTriggerBatchSize,
		LeaseDuration:   defaultAssetDirtyTriggerLeaseDuration,
		PollInterval:    defaultAssetDirtyTriggerPollInterval,
		BackoffDuration: defaultAssetDirtyTriggerBackoff,
	}
	if enabled, err := strconv.ParseBool(strings.TrimSpace(getenv(assetDirtyTriggerConsumerEnabledEnv))); err == nil {
		cfg.Enabled = enabled
	}
	if v, err := strconv.Atoi(strings.TrimSpace(getenv(assetDirtyTriggerConsumerWorkersEnv))); err == nil && v >= 1 {
		cfg.Workers = v
	}
	if v, err := strconv.Atoi(strings.TrimSpace(getenv(assetDirtyTriggerConsumerBatchSizeEnv))); err == nil && v >= 1 {
		cfg.BatchSize = v
	}
	if v, err := time.ParseDuration(strings.TrimSpace(getenv(assetDirtyTriggerConsumerLeaseDurationEnv))); err == nil && v >= minAssetDirtyTriggerLeaseDuration {
		cfg.LeaseDuration = v
	}
	if v, err := time.ParseDuration(strings.TrimSpace(getenv(assetDirtyTriggerConsumerPollIntervalEnv))); err == nil && v >= minAssetDirtyTriggerPollInterval {
		cfg.PollInterval = v
	}
	if v, err := time.ParseDuration(strings.TrimSpace(getenv(assetDirtyTriggerConsumerBackoffEnv))); err == nil && v >= minAssetDirtyTriggerBackoff {
		cfg.BackoffDuration = v
	}
	return cfg
}

func claimsSupplyChainImpactDomain(getenv func(string) string) bool {
	domains, err := loadReducerClaimDomains(getenv)
	if err != nil {
		return false
	}
	return slices.Contains(domains, reducercontract.DomainSupplyChainImpact)
}

func startSupplyChainImpactAssetDirtyTriggerConsumer(
	ctx context.Context,
	cfg assetDirtyTriggerConsumerConfig,
	run func(context.Context) error,
	logger *slog.Logger,
) func() {
	if !cfg.Enabled {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := run(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("supply chain impact asset dirty trigger consumer stopped", "error", err)
		}
	}()
	return func() { <-done }
}

type supplyChainImpactStage2BConfig struct {
	AssetIndexBackfillEnabled   bool
	AssetOwnedEvaluationEnabled bool
	VulnIntelCutoverEnabled     bool
}

func loadSupplyChainImpactStage2BConfig(getenv func(string) string) supplyChainImpactStage2BConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	var cfg supplyChainImpactStage2BConfig
	if v, err := strconv.ParseBool(strings.TrimSpace(getenv(assetIndexBackfillEnabledEnv))); err == nil {
		cfg.AssetIndexBackfillEnabled = v
	}
	if v, err := strconv.ParseBool(strings.TrimSpace(getenv(assetOwnedEvaluationEnabledEnv))); err == nil {
		cfg.AssetOwnedEvaluationEnabled = v
	}
	if v, err := strconv.ParseBool(strings.TrimSpace(getenv(vulnIntelCutoverEnabledEnv))); err == nil {
		cfg.VulnIntelCutoverEnabled = v
	}
	return cfg
}

func withSupplyChainImpactStage2BFlags(handlers reducer.SupplyChainSecurityHandlers, getenv func(string) string) reducer.SupplyChainSecurityHandlers {
	cfg := loadSupplyChainImpactStage2BConfig(getenv)
	handlers.SupplyChainImpactAssetIndexBackfillEnabled = cfg.AssetIndexBackfillEnabled
	handlers.SupplyChainImpactAssetOwnedEvaluationEnabled = cfg.AssetOwnedEvaluationEnabled
	handlers.SupplyChainImpactVulnIntelCutoverEnabled = cfg.VulnIntelCutoverEnabled
	return handlers
}

func startAssetDirtyTriggerConsumerIfEnabled(
	ctx context.Context,
	laneDefault bool,
	getenv func(string) string,
	database *sql.DB,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) func() {
	defaultEnabled := laneDefault || claimsSupplyChainImpactDomain(getenv)
	cfg := loadAssetDirtyTriggerConsumerConfig(getenv, defaultEnabled)
	stage2B := loadSupplyChainImpactStage2BConfig(getenv)
	claimOwnerPrefix := loadProcessUniqueProjectionLeaseOwner(getenv, "", "asset-dirty-trigger-consumer")
	return startSupplyChainImpactAssetDirtyTriggerConsumer(ctx, cfg, func(runCtx context.Context) error {
		sqldb := postgres.SQLDB{DB: database}
		consumer := postgres.SupplyChainImpactAssetDirtyTriggerConsumer{
			Queue:                       postgres.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb).WithInstruments(instruments),
			Reopener:                    postgres.SupplyChainImpactFanOutStore{DB: sqldb, Instruments: instruments},
			Instruments:                 instruments,
			ClaimOwnerPrefix:            claimOwnerPrefix,
			Workers:                     cfg.Workers,
			BatchSize:                   cfg.BatchSize,
			LeaseDuration:               cfg.LeaseDuration,
			PollInterval:                cfg.PollInterval,
			BackoffDuration:             cfg.BackoffDuration,
			Logger:                      logger,
			AssetOwnedEvaluationEnabled: stage2B.AssetOwnedEvaluationEnabled,
		}
		return consumer.Run(runCtx)
	}, logger)
}
