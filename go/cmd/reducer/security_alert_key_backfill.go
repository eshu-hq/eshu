// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintgate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	securityAlertKeyBackfillEnabledEnv  = "ESHU_SECURITY_ALERT_KEY_BACKFILL_ENABLED"
	securityAlertKeyBackfillFastPollEnv = "ESHU_SECURITY_ALERT_KEY_BACKFILL_FAST_POLL_INTERVAL"
	securityAlertKeyBackfillIdlePollEnv = "ESHU_SECURITY_ALERT_KEY_BACKFILL_IDLE_POLL_INTERVAL"
	// #nosec G101 -- env var name for per-pass batch limit, not a credential.
	securityAlertKeyBackfillBatchesPerPassEnv = "ESHU_SECURITY_ALERT_KEY_BACKFILL_BATCHES_PER_PASS"
	securityAlertKeyBackfillPageSizeEnv       = "ESHU_SECURITY_ALERT_KEY_BACKFILL_PAGE_SIZE"

	securityAlertKeyBackfillAdvisoryLockClass = 5318
	securityAlertKeyBackfillAdvisoryLockID    = 12012
	securityAlertKeyBackfillUnlockTimeout     = 5 * time.Second
	// securityAlertKeyBackfillPassBudget bounds one leadership pass in wall time,
	// mirroring supportsBackfillPassBudget so a long sweep hands leadership back.
	securityAlertKeyBackfillPassBudget = time.Minute

	defaultSecurityAlertKeyBackfillFastPoll       = 2 * time.Second
	defaultSecurityAlertKeyBackfillIdlePoll       = 5 * time.Minute
	defaultSecurityAlertKeyBackfillBatchesPerPass = 25
	defaultSecurityAlertKeyBackfillPageSize       = 500
	minSecurityAlertKeyBackfillFastPoll           = 100 * time.Millisecond
	minSecurityAlertKeyBackfillIdlePoll           = time.Second
)

// securityAlertKeyBackfillConfig configures the reducer-owned bounded resumable
// security-alert reconciliation key backfill loop (#12012).
type securityAlertKeyBackfillConfig struct {
	Enabled          bool
	FastPollInterval time.Duration
	IdlePollInterval time.Duration
	BatchesPerPass   int
	PageSize         int
}

// loadSecurityAlertKeyBackfillConfig reads the security-alert key backfill
// environment variables. Defaults are enabled=true, fastPoll=2s, idlePoll=5m,
// batchesPerPass=25, pageSize=500. Any unparsable or out-of-range explicit value
// fails startup with an error naming the variable.
func loadSecurityAlertKeyBackfillConfig(getenv func(string) string) (securityAlertKeyBackfillConfig, error) {
	cfg := securityAlertKeyBackfillConfig{
		Enabled:          true,
		FastPollInterval: defaultSecurityAlertKeyBackfillFastPoll,
		IdlePollInterval: defaultSecurityAlertKeyBackfillIdlePoll,
		BatchesPerPass:   defaultSecurityAlertKeyBackfillBatchesPerPass,
		PageSize:         defaultSecurityAlertKeyBackfillPageSize,
	}
	if raw := strings.TrimSpace(getenv(securityAlertKeyBackfillEnabledEnv)); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return securityAlertKeyBackfillConfig{}, fmt.Errorf("%s=%q: want true or false", securityAlertKeyBackfillEnabledEnv, raw)
		}
		cfg.Enabled = enabled
	}
	if raw := strings.TrimSpace(getenv(securityAlertKeyBackfillFastPollEnv)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < minSecurityAlertKeyBackfillFastPoll {
			return securityAlertKeyBackfillConfig{}, fmt.Errorf("%s=%q: want a duration of at least %s", securityAlertKeyBackfillFastPollEnv, raw, minSecurityAlertKeyBackfillFastPoll)
		}
		cfg.FastPollInterval = d
	}
	if raw := strings.TrimSpace(getenv(securityAlertKeyBackfillIdlePollEnv)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < minSecurityAlertKeyBackfillIdlePoll {
			return securityAlertKeyBackfillConfig{}, fmt.Errorf("%s=%q: want a duration of at least %s", securityAlertKeyBackfillIdlePollEnv, raw, minSecurityAlertKeyBackfillIdlePoll)
		}
		cfg.IdlePollInterval = d
	}
	if raw := strings.TrimSpace(getenv(securityAlertKeyBackfillBatchesPerPassEnv)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return securityAlertKeyBackfillConfig{}, fmt.Errorf("%s=%q: want a positive integer", securityAlertKeyBackfillBatchesPerPassEnv, raw)
		}
		cfg.BatchesPerPass = n
	}
	if raw := strings.TrimSpace(getenv(securityAlertKeyBackfillPageSizeEnv)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return securityAlertKeyBackfillConfig{}, fmt.Errorf("%s=%q: want a positive integer", securityAlertKeyBackfillPageSizeEnv, raw)
		}
		cfg.PageSize = n
	}
	return cfg, nil
}

// startSecurityAlertKeyBackfill starts the reducer-owned security-alert key
// backfill loop when enabled and returns a wait function for shutdown before
// the database closes.
func startSecurityAlertKeyBackfill(
	ctx context.Context,
	cfg securityAlertKeyBackfillConfig,
	run func(context.Context) error,
	logger *slog.Logger,
) func() {
	if !cfg.Enabled {
		if logger != nil {
			logger.Info("security alert reconciliation key backfill disabled")
		}
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := run(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("security alert reconciliation key backfill stopped", "error", err)
		}
	}()
	return func() { <-done }
}

// runSecurityAlertKeyBackfill runs bounded resumable lookup-key backfill passes
// under a dedicated session advisory lock (5318, 12012) until the rebuild
// completes with a verified 0-orphan census and stamps the ready marker, then
// idles on the marker check at IdlePollInterval.
func runSecurityAlertKeyBackfill(
	ctx context.Context,
	database *sql.DB,
	cfg securityAlertKeyBackfillConfig,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) error {
	return runSecurityAlertKeyBackfillWithGate(ctx, database, cfg, instruments, logger, nil)
}

func runSecurityAlertKeyBackfillWithGate(
	ctx context.Context,
	database *sql.DB,
	cfg securityAlertKeyBackfillConfig,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	gate *maintgate.Gate,
) error {
	for {
		release, paused, gateErr := acquireMaintenanceGate(
			ctx, gate, "security_alert_key_backfill", cfg.FastPollInterval, cfg.IdlePollInterval,
		)
		if gateErr != nil {
			return gateErr
		}
		if paused {
			continue
		}
		var report postgres.SecurityAlertReconciliationKeyBackfillReport
		started := time.Now()
		var ran bool
		var err error
		func() {
			defer release()
			ran, err = withSecurityAlertKeyBackfillLeadership(ctx, database, func(passCtx context.Context, conn *sql.Conn) error {
				bound := packageManifestBackfillConn{conn: conn}
				var passErr error
				report, passErr = postgres.RunSecurityAlertReconciliationKeyBackfillPass(
					passCtx, bound, cfg.BatchesPerPass, cfg.PageSize, securityAlertKeyBackfillPassBudget,
				)
				return passErr
			})
		}()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		duration := time.Since(started)
		recordSecurityAlertKeyBackfillPass(ctx, instruments, ran, report, err, duration)
		if logger != nil {
			switch {
			case err != nil:
				logger.Error("security alert reconciliation key backfill pass failed",
					"error", err, "duration_seconds", duration.Seconds())
			case !ran:
				logger.Info("security alert reconciliation key backfill contended",
					"duration_seconds", duration.Seconds())
			case report.MarkedReady:
				logger.Info("security alert reconciliation key backfill ready marker stamped",
					"orphans_found", report.OrphansFound,
					"orphans_deleted", report.OrphansDeleted,
					"orphans_remaining", report.OrphansRemaining,
					"duration_seconds", duration.Seconds())
			case !report.AlreadyReady:
				logger.Info("security alert reconciliation key backfill pass",
					"ready", report.Ready,
					"completed", report.Completed,
					"orphans_found", report.OrphansFound,
					"orphans_deleted", report.OrphansDeleted,
					"orphans_remaining", report.OrphansRemaining,
					"duration_seconds", duration.Seconds())
			}
		}
		timer := time.NewTimer(securityAlertKeyBackfillPollInterval(cfg, ran, report.Ready, err))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func recordSecurityAlertKeyBackfillPass(
	ctx context.Context,
	instruments *telemetry.Instruments,
	ran bool,
	report postgres.SecurityAlertReconciliationKeyBackfillReport,
	passErr error,
	duration time.Duration,
) {
	if instruments == nil {
		return
	}
	outcome := telemetry.SecurityAlertKeyBackfillOutcomeContended
	switch {
	case passErr != nil:
		outcome = telemetry.SecurityAlertKeyBackfillOutcomeFailed
	case ran && report.Ready:
		outcome = telemetry.SecurityAlertKeyBackfillOutcomeReady
	case ran:
		outcome = telemetry.SecurityAlertKeyBackfillOutcomeIncomplete
	}
	electedSucceeded := ran && passErr == nil
	recordOrphans := electedSucceeded && (report.Completed || report.Ready)
	instruments.RecordSecurityAlertKeyBackfillPass(ctx, outcome, duration, electedSucceeded, report.Ready, report.OrphansRemaining, recordOrphans)
}

func securityAlertKeyBackfillPollInterval(
	cfg securityAlertKeyBackfillConfig,
	ran, ready bool,
	err error,
) time.Duration {
	if ran && !ready && err == nil {
		return cfg.FastPollInterval
	}
	return cfg.IdlePollInterval
}

// withSecurityAlertKeyBackfillLeadership holds session advisory lock (5318, 12012)
// on a dedicated connection and runs the backfill's queries and page transactions
// on that same session so even a single-connection pool cannot starve. As with
// withSessionAdvisoryLeadership, backfill must open them with
// packageManifestBackfillConn.Begin, not conn.BeginTx (#12525).
func withSecurityAlertKeyBackfillLeadership(
	ctx context.Context,
	database *sql.DB,
	backfill func(context.Context, *sql.Conn) error,
) (ran bool, err error) {
	conn, err := database.Conn(ctx)
	if err != nil {
		return false, fmt.Errorf("open security alert key backfill lock connection: %w", err)
	}
	defer func() { err = errors.Join(err, conn.Close()) }()

	var locked bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1, $2)",
		securityAlertKeyBackfillAdvisoryLockClass, securityAlertKeyBackfillAdvisoryLockID).Scan(&locked); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return false, fmt.Errorf("acquire security alert key backfill lock: %w", err)
	}
	if !locked {
		return false, nil
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), securityAlertKeyBackfillUnlockTimeout)
		defer cancel()
		var unlocked bool
		unlockErr := conn.QueryRowContext(unlockCtx, "SELECT pg_advisory_unlock($1, $2)",
			securityAlertKeyBackfillAdvisoryLockClass, securityAlertKeyBackfillAdvisoryLockID).Scan(&unlocked)
		if unlockErr != nil || !unlocked {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			if unlockErr != nil {
				err = errors.Join(err, fmt.Errorf("release security alert key backfill lock: %w", unlockErr))
			} else {
				err = errors.Join(err, errors.New("release security alert key backfill lock: session did not hold lock"))
			}
		}
	}()
	return true, backfill(ctx, conn)
}
