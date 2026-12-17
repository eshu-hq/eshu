// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintgate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/partitionbackfill"
)

const (
	factRecordsPartitionShadowBackfillEnabledEnv  = "ESHU_FACT_RECORDS_PARTITION_SHADOW_BACKFILL_ENABLED"
	factRecordsPartitionShadowBackfillFastPollEnv = "ESHU_FACT_RECORDS_PARTITION_SHADOW_BACKFILL_FAST_POLL_INTERVAL"
	factRecordsPartitionShadowBackfillIdlePollEnv = "ESHU_FACT_RECORDS_PARTITION_SHADOW_BACKFILL_IDLE_POLL_INTERVAL"
	// #nosec G101 -- env var name for per-pass work-unit limit, not a credential.
	factRecordsPartitionShadowBackfillMaxBatchesEnv = "ESHU_FACT_RECORDS_PARTITION_SHADOW_BACKFILL_MAX_BATCHES"
	factRecordsPartitionShadowBackfillBatchSizeEnv  = "ESHU_FACT_RECORDS_PARTITION_SHADOW_BACKFILL_BATCH_SIZE"
	// #nosec G101 -- env var name for per-transaction delta limit, not a credential.
	factRecordsPartitionShadowBackfillDeltaBatchSizeEnv = "ESHU_FACT_RECORDS_PARTITION_SHADOW_BACKFILL_DELTA_BATCH_SIZE"

	factRecordsPartitionShadowBackfillAdvisoryLockClass = 5318
	factRecordsPartitionShadowBackfillAdvisoryLockID    = 11945

	defaultFactRecordsPartitionShadowBackfillFastPoll = 2 * time.Second
	defaultFactRecordsPartitionShadowBackfillIdlePoll = 5 * time.Minute
	minFactRecordsPartitionShadowBackfillFastPoll     = 100 * time.Millisecond
	minFactRecordsPartitionShadowBackfillIdlePoll     = time.Second
)

// factRecordsPartitionShadowBackfillConfig configures the reducer-owned
// resumable online fact_records shadow-partition backfill loop (#11944
// Stage 2B PR4a part 2).
type factRecordsPartitionShadowBackfillConfig struct {
	Enabled          bool
	FastPollInterval time.Duration
	IdlePollInterval time.Duration
	MaxBatches       int
	BatchSize        int
	DeltaBatchSize   int
}

// loadFactRecordsPartitionShadowBackfillConfig reads the shadow-partition
// backfill environment variables. Defaults are enabled=false (the operator
// enables the loop only after migration 516 has landed everywhere),
// fastPoll=2s, idlePoll=5m, maxBatches=25, batchSize=1000,
// deltaBatchSize=1000. Any unparsable or out-of-range explicit value fails
// startup with an error naming the variable.
func loadFactRecordsPartitionShadowBackfillConfig(getenv func(string) string) (factRecordsPartitionShadowBackfillConfig, error) {
	cfg := factRecordsPartitionShadowBackfillConfig{
		Enabled:          false,
		FastPollInterval: defaultFactRecordsPartitionShadowBackfillFastPoll,
		IdlePollInterval: defaultFactRecordsPartitionShadowBackfillIdlePoll,
		MaxBatches:       partitionbackfill.DefaultMaxBatches,
		BatchSize:        partitionbackfill.DefaultBatchSize,
		DeltaBatchSize:   partitionbackfill.DefaultDeltaBatchSize,
	}
	if raw := strings.TrimSpace(getenv(factRecordsPartitionShadowBackfillEnabledEnv)); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return factRecordsPartitionShadowBackfillConfig{}, fmt.Errorf("%s=%q: want true or false", factRecordsPartitionShadowBackfillEnabledEnv, raw)
		}
		cfg.Enabled = enabled
	}
	if raw := strings.TrimSpace(getenv(factRecordsPartitionShadowBackfillFastPollEnv)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < minFactRecordsPartitionShadowBackfillFastPoll {
			return factRecordsPartitionShadowBackfillConfig{}, fmt.Errorf("%s=%q: want a duration of at least %s", factRecordsPartitionShadowBackfillFastPollEnv, raw, minFactRecordsPartitionShadowBackfillFastPoll)
		}
		cfg.FastPollInterval = d
	}
	if raw := strings.TrimSpace(getenv(factRecordsPartitionShadowBackfillIdlePollEnv)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < minFactRecordsPartitionShadowBackfillIdlePoll {
			return factRecordsPartitionShadowBackfillConfig{}, fmt.Errorf("%s=%q: want a duration of at least %s", factRecordsPartitionShadowBackfillIdlePollEnv, raw, minFactRecordsPartitionShadowBackfillIdlePoll)
		}
		cfg.IdlePollInterval = d
	}
	if raw := strings.TrimSpace(getenv(factRecordsPartitionShadowBackfillMaxBatchesEnv)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return factRecordsPartitionShadowBackfillConfig{}, fmt.Errorf("%s=%q: want a positive integer", factRecordsPartitionShadowBackfillMaxBatchesEnv, raw)
		}
		cfg.MaxBatches = n
	}
	if raw := strings.TrimSpace(getenv(factRecordsPartitionShadowBackfillBatchSizeEnv)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return factRecordsPartitionShadowBackfillConfig{}, fmt.Errorf("%s=%q: want a positive integer", factRecordsPartitionShadowBackfillBatchSizeEnv, raw)
		}
		cfg.BatchSize = n
	}
	if raw := strings.TrimSpace(getenv(factRecordsPartitionShadowBackfillDeltaBatchSizeEnv)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return factRecordsPartitionShadowBackfillConfig{}, fmt.Errorf("%s=%q: want a positive integer", factRecordsPartitionShadowBackfillDeltaBatchSizeEnv, raw)
		}
		cfg.DeltaBatchSize = n
	}
	return cfg, nil
}

// startFactRecordsPartitionShadowBackfill starts the reducer-owned
// shadow-partition backfill loop when enabled and returns a wait function
// for shutdown before the database closes.
func startFactRecordsPartitionShadowBackfill(
	ctx context.Context,
	cfg factRecordsPartitionShadowBackfillConfig,
	run func(context.Context) error,
	logger *slog.Logger,
) func() {
	if !cfg.Enabled {
		if logger != nil {
			logger.Info("fact_records shadow-partition backfill disabled")
		}
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := run(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("fact_records shadow-partition backfill stopped", "error", err)
		}
	}()
	return func() { <-done }
}

// runFactRecordsPartitionShadowBackfill runs bounded shadow-partition
// backfill passes under session advisory lock (5318, 11945) on a dedicated
// single connection until fact_records_partition_shadow_ready_v1 is
// stamped, then idles on the marker check at IdlePollInterval. Every pass
// outcome is a structured log record: phase flips and completion carry
// rows, indexes, deltas, and verify counts for the 3 AM operator.
func runFactRecordsPartitionShadowBackfill(
	ctx context.Context,
	database *sql.DB,
	cfg factRecordsPartitionShadowBackfillConfig,
	logger *slog.Logger,
	gate *maintgate.Gate,
) error {
	for {
		release, paused, gateErr := acquireMaintenanceGate(
			ctx, gate, "fact_records_partition_shadow_backfill", cfg.FastPollInterval, cfg.IdlePollInterval,
		)
		if gateErr != nil {
			return gateErr
		}
		if paused {
			continue
		}
		var report partitionbackfill.Report
		started := time.Now()
		var ran bool
		var err error
		func() {
			defer release()
			ran, err = withFactRecordsPartitionShadowBackfillLeadership(ctx, database, func(passCtx context.Context, conn *sql.Conn) error {
				bound := packageManifestBackfillConn{conn: conn}
				var passErr error
				report, passErr = partitionbackfill.RunPass(
					passCtx,
					bound,
					partitionbackfill.Config{
						BatchSize:      cfg.BatchSize,
						MaxBatches:     cfg.MaxBatches,
						DeltaBatchSize: cfg.DeltaBatchSize,
						Logger:         logger,
					},
				)
				return passErr
			})
		}()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		duration := time.Since(started)
		if logger != nil {
			switch {
			case err != nil:
				logger.Error("fact_records shadow-partition backfill pass failed",
					"error", err,
					"phase", report.Phase,
					"rows_copied", report.RowsCopied,
					"indexes_built", report.IndexesBuilt,
					"deltas_replayed", report.DeltasReplayed,
					"verify_mismatches", report.VerifyMismatches,
					"duration_seconds", duration.Seconds())
			case !ran:
				logger.Info("fact_records shadow-partition backfill contended",
					"duration_seconds", duration.Seconds())
			case report.MarkedReady:
				logger.Info("fact_records shadow-partition backfill ready marker stamped",
					"rows_copied", report.RowsCopied,
					"indexes_built", report.IndexesBuilt,
					"deltas_replayed", report.DeltasReplayed,
					"verify_chunks", report.VerifyChunks,
					"duration_seconds", duration.Seconds())
			case !report.AlreadyReady:
				logger.Info("fact_records shadow-partition backfill pass",
					"ready", report.Ready,
					"phase", report.Phase,
					"rows_copied", report.RowsCopied,
					"indexes_built", report.IndexesBuilt,
					"deltas_replayed", report.DeltasReplayed,
					"verify_chunks", report.VerifyChunks,
					"verify_mismatches", report.VerifyMismatches,
					"cursor_fact_id", report.CursorFactID,
					"duration_seconds", duration.Seconds())
			}
		}
		timer := time.NewTimer(factRecordsPartitionShadowBackfillPollInterval(cfg, ran, report, err))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// factRecordsPartitionShadowBackfillPollInterval keeps unfinished passes
// polling at FastPollInterval, while sleeping at IdlePollInterval once
// Ready, on contention, or after an error.
func factRecordsPartitionShadowBackfillPollInterval(
	cfg factRecordsPartitionShadowBackfillConfig,
	ran bool,
	report partitionbackfill.Report,
	err error,
) time.Duration {
	if ran && !report.Ready && err == nil {
		return cfg.FastPollInterval
	}
	return cfg.IdlePollInterval
}

// withFactRecordsPartitionShadowBackfillLeadership holds session advisory
// lock (5318, 11945) on a dedicated connection and runs the backfill's
// queries and batch transactions on that same session so even
// MaxOpenConns=1 cannot starve (#11944 Stage 2B PR4a part 2).
func withFactRecordsPartitionShadowBackfillLeadership(
	ctx context.Context,
	database *sql.DB,
	backfill func(context.Context, *sql.Conn) error,
) (bool, error) {
	return withSessionAdvisoryLeadership(
		ctx,
		database,
		factRecordsPartitionShadowBackfillAdvisoryLockClass,
		factRecordsPartitionShadowBackfillAdvisoryLockID,
		"fact_records shadow-partition backfill",
		backfill,
	)
}
