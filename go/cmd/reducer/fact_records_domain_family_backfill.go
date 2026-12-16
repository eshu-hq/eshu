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

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/domain/family"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	factRecordsDomainFamilyBackfillEnabledEnv  = "ESHU_FACT_RECORDS_DOMAIN_FAMILY_BACKFILL_ENABLED"
	factRecordsDomainFamilyBackfillFastPollEnv = "ESHU_FACT_RECORDS_DOMAIN_FAMILY_BACKFILL_FAST_POLL_INTERVAL"
	factRecordsDomainFamilyBackfillIdlePollEnv = "ESHU_FACT_RECORDS_DOMAIN_FAMILY_BACKFILL_IDLE_POLL_INTERVAL"
	// #nosec G101 -- env var name for per-pass batch limit, not a credential.
	factRecordsDomainFamilyBackfillBatchesPerPassEnv = "ESHU_FACT_RECORDS_DOMAIN_FAMILY_BACKFILL_BATCHES_PER_PASS"
	factRecordsDomainFamilyBackfillPageSizeEnv       = "ESHU_FACT_RECORDS_DOMAIN_FAMILY_BACKFILL_PAGE_SIZE"

	factRecordsDomainFamilyBackfillAdvisoryLockClass = 5318
	factRecordsDomainFamilyBackfillAdvisoryLockID    = 11944
	factRecordsDomainFamilyBackfillPassBudget        = time.Minute

	defaultFactRecordsDomainFamilyBackfillFastPoll       = 2 * time.Second
	defaultFactRecordsDomainFamilyBackfillIdlePoll       = 5 * time.Minute
	defaultFactRecordsDomainFamilyBackfillBatchesPerPass = postgres.DefaultFactRecordsDomainFamilyBackfillBatchesPerPass
	defaultFactRecordsDomainFamilyBackfillPageSize       = postgres.DefaultFactRecordsDomainFamilyBackfillPageSize
	minFactRecordsDomainFamilyBackfillFastPoll           = 100 * time.Millisecond
	minFactRecordsDomainFamilyBackfillIdlePoll           = time.Second
)

// factRecordsDomainFamilyBackfillConfig configures the reducer-owned resumable
// DB-cursor online fact_records.domain_family backfill loop (#11944 Stage 2B PR2b).
type factRecordsDomainFamilyBackfillConfig struct {
	Enabled          bool
	FastPollInterval time.Duration
	IdlePollInterval time.Duration
	BatchesPerPass   int
	PageSize         int
}

// loadFactRecordsDomainFamilyBackfillConfig reads the fact_records.domain_family
// backfill environment variables. Defaults are enabled=true, fastPoll=2s,
// idlePoll=5m, batchesPerPass=25, pageSize=1000. Any unparsable or out-of-range
// explicit value fails startup with an error naming the variable.
func loadFactRecordsDomainFamilyBackfillConfig(getenv func(string) string) (factRecordsDomainFamilyBackfillConfig, error) {
	cfg := factRecordsDomainFamilyBackfillConfig{
		Enabled:          true,
		FastPollInterval: defaultFactRecordsDomainFamilyBackfillFastPoll,
		IdlePollInterval: defaultFactRecordsDomainFamilyBackfillIdlePoll,
		BatchesPerPass:   defaultFactRecordsDomainFamilyBackfillBatchesPerPass,
		PageSize:         defaultFactRecordsDomainFamilyBackfillPageSize,
	}
	if raw := strings.TrimSpace(getenv(factRecordsDomainFamilyBackfillEnabledEnv)); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return factRecordsDomainFamilyBackfillConfig{}, fmt.Errorf("%s=%q: want true or false", factRecordsDomainFamilyBackfillEnabledEnv, raw)
		}
		cfg.Enabled = enabled
	}
	if raw := strings.TrimSpace(getenv(factRecordsDomainFamilyBackfillFastPollEnv)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < minFactRecordsDomainFamilyBackfillFastPoll {
			return factRecordsDomainFamilyBackfillConfig{}, fmt.Errorf("%s=%q: want a duration of at least %s", factRecordsDomainFamilyBackfillFastPollEnv, raw, minFactRecordsDomainFamilyBackfillFastPoll)
		}
		cfg.FastPollInterval = d
	}
	if raw := strings.TrimSpace(getenv(factRecordsDomainFamilyBackfillIdlePollEnv)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < minFactRecordsDomainFamilyBackfillIdlePoll {
			return factRecordsDomainFamilyBackfillConfig{}, fmt.Errorf("%s=%q: want a duration of at least %s", factRecordsDomainFamilyBackfillIdlePollEnv, raw, minFactRecordsDomainFamilyBackfillIdlePoll)
		}
		cfg.IdlePollInterval = d
	}
	if raw := strings.TrimSpace(getenv(factRecordsDomainFamilyBackfillBatchesPerPassEnv)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return factRecordsDomainFamilyBackfillConfig{}, fmt.Errorf("%s=%q: want a positive integer", factRecordsDomainFamilyBackfillBatchesPerPassEnv, raw)
		}
		cfg.BatchesPerPass = n
	}
	if raw := strings.TrimSpace(getenv(factRecordsDomainFamilyBackfillPageSizeEnv)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return factRecordsDomainFamilyBackfillConfig{}, fmt.Errorf("%s=%q: want a positive integer", factRecordsDomainFamilyBackfillPageSizeEnv, raw)
		}
		cfg.PageSize = n
	}
	return cfg, nil
}

// startFactRecordsDomainFamilyBackfill starts the reducer-owned
// fact_records.domain_family backfill loop when enabled and returns a wait
// function for shutdown before the database closes.
func startFactRecordsDomainFamilyBackfill(
	ctx context.Context,
	cfg factRecordsDomainFamilyBackfillConfig,
	run func(context.Context) error,
	logger *slog.Logger,
) func() {
	if !cfg.Enabled {
		if logger != nil {
			logger.Info("fact_records.domain_family backfill disabled")
		}
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := run(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("fact_records.domain_family backfill stopped", "error", err)
		}
	}()
	return func() { <-done }
}

// runFactRecordsDomainFamilyBackfill runs bounded DB-cursor backfill passes
// under session advisory lock (5318, 11944) on a dedicated single connection
// until a clean full sweep stamps fact_records_domain_family_v1, then idles on
// the marker check at IdlePollInterval.
func runFactRecordsDomainFamilyBackfill(
	ctx context.Context,
	database *sql.DB,
	cfg factRecordsDomainFamilyBackfillConfig,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) error {
	for {
		var report postgres.FactRecordsDomainFamilyBackfillReport
		var emptyRangesSkipped int
		started := time.Now()
		ran, err := withFactRecordsDomainFamilyBackfillLeadership(ctx, database, func(passCtx context.Context, conn *sql.Conn) error {
			bound := packageManifestBackfillConn{conn: conn}
			ctidReport, passErr := family.RunPass(
				passCtx,
				bound,
				family.Options{
					BatchesPerPass: cfg.BatchesPerPass,
					PageSize:       cfg.PageSize,
					PassBudget:     factRecordsDomainFamilyBackfillPassBudget,
				},
			)
			report = mapDomainFamilyCTIDReport(ctidReport)
			emptyRangesSkipped = ctidReport.EmptyRangesSkipped
			return passErr
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		duration := time.Since(started)
		recordFactRecordsDomainFamilyBackfillPass(ctx, instruments, ran, report, err, duration)
		if logger != nil {
			switch {
			case err != nil:
				logger.Error("fact_records.domain_family backfill pass failed",
					"error", err,
					"rows_updated", report.RowsUpdated,
					"batches_run", report.BatchesRun,
					"duration_seconds", duration.Seconds())
			case !ran:
				logger.Info("fact_records.domain_family backfill contended",
					"duration_seconds", duration.Seconds())
			case report.MarkedReady:
				logger.Info("fact_records.domain_family backfill ready marker stamped",
					"rows_updated", report.RowsUpdated,
					"batches_run", report.BatchesRun,
					"sweep_number", report.SweepNumber,
					"duration_seconds", duration.Seconds())
			case !report.AlreadyReady:
				logger.Info("fact_records.domain_family backfill pass",
					"ready", report.Ready,
					"sweep_complete", report.SweepComplete,
					"rows_updated", report.RowsUpdated,
					"batches_run", report.BatchesRun,
					"empty_ranges_skipped", emptyRangesSkipped,
					"cursor_fact_id", report.CursorFactID,
					"sweep_number", report.SweepNumber,
					"duration_seconds", duration.Seconds())
			}
		}
		timer := time.NewTimer(factRecordsDomainFamilyBackfillPollInterval(cfg, ran, report, err))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func mapDomainFamilyCTIDReport(r family.Report) postgres.FactRecordsDomainFamilyBackfillReport {
	return postgres.FactRecordsDomainFamilyBackfillReport{
		RowsUpdated:   r.RowsUpdated,
		BatchesRun:    r.BatchesRun,
		SweepComplete: r.SweepComplete,
		Ready:         r.Ready,
		AlreadyReady:  r.AlreadyReady,
		MarkedReady:   r.MarkedReady,
		CursorFactID:  r.Cursor,
		SweepNumber:   r.SweepNumber,
	}
}

func recordFactRecordsDomainFamilyBackfillPass(
	ctx context.Context,
	instruments *telemetry.Instruments,
	ran bool,
	report postgres.FactRecordsDomainFamilyBackfillReport,
	passErr error,
	duration time.Duration,
) {
	if instruments == nil {
		return
	}
	outcome := telemetry.FactRecordsDomainFamilyBackfillOutcomeContended
	switch {
	case passErr != nil:
		outcome = telemetry.FactRecordsDomainFamilyBackfillOutcomeFailed
	case ran && report.Ready:
		outcome = telemetry.FactRecordsDomainFamilyBackfillOutcomeReady
	case ran:
		outcome = telemetry.FactRecordsDomainFamilyBackfillOutcomeIncomplete
	}
	electedSucceeded := ran && passErr == nil
	instruments.RecordFactRecordsDomainFamilyBackfillPass(ctx, outcome, duration, electedSucceeded, report.Ready, report.RowsUpdated)
}

// factRecordsDomainFamilyBackfillPollInterval keeps mid-sweep passes polling at
// FastPollInterval, while sleeping at IdlePollInterval after SweepComplete (before
// the clean verification sweep), once Ready, on contention, or after an error.
func factRecordsDomainFamilyBackfillPollInterval(
	cfg factRecordsDomainFamilyBackfillConfig,
	ran bool,
	report postgres.FactRecordsDomainFamilyBackfillReport,
	err error,
) time.Duration {
	if ran && !report.Ready && !report.SweepComplete && err == nil {
		return cfg.FastPollInterval
	}
	return cfg.IdlePollInterval
}

// withFactRecordsDomainFamilyBackfillLeadership holds session advisory lock
// (5318, 11944) on a dedicated connection and runs the backfill's queries and
// batch transactions on that same session so even MaxOpenConns=1 cannot starve
// (#11944 Stage 2B PR2b).
func withFactRecordsDomainFamilyBackfillLeadership(
	ctx context.Context,
	database *sql.DB,
	backfill func(context.Context, *sql.Conn) error,
) (bool, error) {
	return withSessionAdvisoryLeadership(
		ctx,
		database,
		factRecordsDomainFamilyBackfillAdvisoryLockClass,
		factRecordsDomainFamilyBackfillAdvisoryLockID,
		"fact_records domain_family backfill",
		backfill,
	)
}
