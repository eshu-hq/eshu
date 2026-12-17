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
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	relationshipReferenceKeyBackfillEnabledEnv  = "ESHU_RELATIONSHIP_REFERENCE_KEY_BACKFILL_ENABLED"
	relationshipReferenceKeyBackfillFastPollEnv = "ESHU_RELATIONSHIP_REFERENCE_KEY_BACKFILL_FAST_POLL_INTERVAL"
	relationshipReferenceKeyBackfillIdlePollEnv = "ESHU_RELATIONSHIP_REFERENCE_KEY_BACKFILL_IDLE_POLL_INTERVAL"
	// #nosec G101 -- env var name for per-pass batch limit, not a credential.
	relationshipReferenceKeyBackfillBatchesPerPassEnv = "ESHU_RELATIONSHIP_REFERENCE_KEY_BACKFILL_BATCHES_PER_PASS"
	relationshipReferenceKeyBackfillPageSizeEnv       = "ESHU_RELATIONSHIP_REFERENCE_KEY_BACKFILL_PAGE_SIZE"

	relationshipReferenceKeyBackfillAdvisoryLockClass = 5318
	relationshipReferenceKeyBackfillAdvisoryLockID    = 12019
	// relationshipReferenceKeyBackfillPassBudget bounds one leadership pass in
	// wall time, mirroring securityAlertKeyBackfillPassBudget (#12019).
	relationshipReferenceKeyBackfillPassBudget = time.Minute

	defaultRelationshipReferenceKeyBackfillFastPoll       = 2 * time.Second
	defaultRelationshipReferenceKeyBackfillIdlePoll       = 5 * time.Minute
	defaultRelationshipReferenceKeyBackfillBatchesPerPass = 25
	defaultRelationshipReferenceKeyBackfillPageSize       = 500
	minRelationshipReferenceKeyBackfillFastPoll           = 100 * time.Millisecond
	minRelationshipReferenceKeyBackfillIdlePoll           = time.Second
)

// relationshipReferenceKeyBackfillConfig configures the reducer-owned bounded
// four-pass resumable relationship_reference_candidate_keys backfill loop (#12019).
type relationshipReferenceKeyBackfillConfig struct {
	Enabled          bool
	FastPollInterval time.Duration
	IdlePollInterval time.Duration
	BatchesPerPass   int
	PageSize         int
}

// loadRelationshipReferenceKeyBackfillConfig reads the relationship reference
// candidate key backfill environment variables. Defaults are enabled=true,
// fastPoll=2s, idlePoll=5m, batchesPerPass=25, pageSize=500. Any unparsable or
// out-of-range explicit value fails startup with an error naming the variable.
func loadRelationshipReferenceKeyBackfillConfig(getenv func(string) string) (relationshipReferenceKeyBackfillConfig, error) {
	cfg := relationshipReferenceKeyBackfillConfig{
		Enabled:          true,
		FastPollInterval: defaultRelationshipReferenceKeyBackfillFastPoll,
		IdlePollInterval: defaultRelationshipReferenceKeyBackfillIdlePoll,
		BatchesPerPass:   defaultRelationshipReferenceKeyBackfillBatchesPerPass,
		PageSize:         defaultRelationshipReferenceKeyBackfillPageSize,
	}
	if raw := strings.TrimSpace(getenv(relationshipReferenceKeyBackfillEnabledEnv)); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return relationshipReferenceKeyBackfillConfig{}, fmt.Errorf("%s=%q: want true or false", relationshipReferenceKeyBackfillEnabledEnv, raw)
		}
		cfg.Enabled = enabled
	}
	if raw := strings.TrimSpace(getenv(relationshipReferenceKeyBackfillFastPollEnv)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < minRelationshipReferenceKeyBackfillFastPoll {
			return relationshipReferenceKeyBackfillConfig{}, fmt.Errorf("%s=%q: want a duration of at least %s", relationshipReferenceKeyBackfillFastPollEnv, raw, minRelationshipReferenceKeyBackfillFastPoll)
		}
		cfg.FastPollInterval = d
	}
	if raw := strings.TrimSpace(getenv(relationshipReferenceKeyBackfillIdlePollEnv)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < minRelationshipReferenceKeyBackfillIdlePoll {
			return relationshipReferenceKeyBackfillConfig{}, fmt.Errorf("%s=%q: want a duration of at least %s", relationshipReferenceKeyBackfillIdlePollEnv, raw, minRelationshipReferenceKeyBackfillIdlePoll)
		}
		cfg.IdlePollInterval = d
	}
	if raw := strings.TrimSpace(getenv(relationshipReferenceKeyBackfillBatchesPerPassEnv)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return relationshipReferenceKeyBackfillConfig{}, fmt.Errorf("%s=%q: want a positive integer", relationshipReferenceKeyBackfillBatchesPerPassEnv, raw)
		}
		cfg.BatchesPerPass = n
	}
	if raw := strings.TrimSpace(getenv(relationshipReferenceKeyBackfillPageSizeEnv)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return relationshipReferenceKeyBackfillConfig{}, fmt.Errorf("%s=%q: want a positive integer", relationshipReferenceKeyBackfillPageSizeEnv, raw)
		}
		cfg.PageSize = n
	}
	return cfg, nil
}

// startRelationshipReferenceKeyBackfill starts the reducer-owned relationship
// reference candidate key backfill loop when enabled and returns a wait
// function for shutdown before the database closes.
func startRelationshipReferenceKeyBackfill(
	ctx context.Context,
	cfg relationshipReferenceKeyBackfillConfig,
	run func(context.Context) error,
	logger *slog.Logger,
) func() {
	if !cfg.Enabled {
		if logger != nil {
			logger.Info("relationship reference candidate key backfill disabled")
		}
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := run(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("relationship reference candidate key backfill stopped", "error", err)
		}
	}()
	return func() { <-done }
}

// runRelationshipReferenceKeyBackfill runs bounded four-pass resumable backfill
// passes under session advisory lock (5318, 12019) on a dedicated single
// connection until Pass 1 (0 pre-v3), Pass 2 (0 missing active), and Pass 3 (0
// verified orphans) complete and Pass 4 stamps relationship_reference_candidate_keys_v3,
// then idles on the marker + pre-v3 revalidation check at IdlePollInterval
// (revoking the marker and immediately re-running Pass 1..4 if a rollback or
// rolling-deploy pod writes pre-v3 rows after cutover).
func runRelationshipReferenceKeyBackfill(
	ctx context.Context,
	database *sql.DB,
	cfg relationshipReferenceKeyBackfillConfig,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) error {
	return runRelationshipReferenceKeyBackfillWithGate(ctx, database, cfg, instruments, logger, nil)
}

func runRelationshipReferenceKeyBackfillWithGate(
	ctx context.Context,
	database *sql.DB,
	cfg relationshipReferenceKeyBackfillConfig,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	gate *maintgate.Gate,
) error {
	var state postgres.RelationshipReferenceCandidateKeyBackfillState
	for {
		release, paused, gateErr := acquireMaintenanceGate(
			ctx, gate, "relationship_reference_key_backfill", cfg.FastPollInterval, cfg.IdlePollInterval,
		)
		if gateErr != nil {
			return gateErr
		}
		if paused {
			continue
		}
		var report postgres.RelationshipReferenceCandidateKeyBackfillReport
		started := time.Now()
		var ran bool
		var err error
		func() {
			defer release()
			ran, err = withRelationshipReferenceKeyBackfillLeadership(ctx, database, func(passCtx context.Context, conn *sql.Conn) error {
				bound := packageManifestBackfillConn{conn: conn}
				var passErr error
				report, passErr = postgres.RunRelationshipReferenceCandidateKeyBackfillPass(
					passCtx, bound, &state, cfg.BatchesPerPass, cfg.PageSize, relationshipReferenceKeyBackfillPassBudget,
				)
				return passErr
			})
		}()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !ran || err != nil || report.Ready {
			state.Reset()
		}
		duration := time.Since(started)
		recordRelationshipReferenceKeyBackfillPass(ctx, instruments, ran, report, err, duration)
		if logger != nil {
			switch {
			case err != nil:
				logger.Error("relationship reference candidate key backfill pass failed",
					"error", err, "duration_seconds", duration.Seconds())
			case !ran:
				logger.Info("relationship reference candidate key backfill contended",
					"duration_seconds", duration.Seconds())
			case report.MarkedReady:
				logger.Info("relationship reference candidate key backfill ready marker stamped",
					"marker_revoked", report.MarkerRevoked,
					"pass1_upserted", report.Pass1Upserted,
					"pass1_deleted", report.Pass1Deleted,
					"pass2_upserted", report.Pass2Upserted,
					"orphans_found", report.OrphansFound,
					"orphans_deleted", report.OrphansDeleted,
					"orphans_remaining", report.OrphansRemaining,
					"duration_seconds", duration.Seconds())
			case !report.AlreadyReady:
				logger.Info("relationship reference candidate key backfill pass",
					"ready", report.Ready,
					"completed", report.Completed,
					"marker_revoked", report.MarkerRevoked,
					"pass1_upserted", report.Pass1Upserted,
					"pass1_deleted", report.Pass1Deleted,
					"pass2_upserted", report.Pass2Upserted,
					"orphans_found", report.OrphansFound,
					"orphans_deleted", report.OrphansDeleted,
					"orphans_remaining", report.OrphansRemaining,
					"duration_seconds", duration.Seconds())
			}
		}
		timer := time.NewTimer(relationshipReferenceKeyBackfillPollInterval(cfg, ran, report.Ready, err))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func recordRelationshipReferenceKeyBackfillPass(
	ctx context.Context,
	instruments *telemetry.Instruments,
	ran bool,
	report postgres.RelationshipReferenceCandidateKeyBackfillReport,
	passErr error,
	duration time.Duration,
) {
	if instruments == nil {
		return
	}
	outcome := telemetry.RelationshipReferenceKeyBackfillOutcomeContended
	switch {
	case passErr != nil:
		outcome = telemetry.RelationshipReferenceKeyBackfillOutcomeFailed
	case ran && report.MarkerRevoked:
		outcome = telemetry.RelationshipReferenceKeyBackfillOutcomeRevoked
	case ran && report.Ready:
		outcome = telemetry.RelationshipReferenceKeyBackfillOutcomeReady
	case ran:
		outcome = telemetry.RelationshipReferenceKeyBackfillOutcomeIncomplete
	}
	electedSucceeded := ran && passErr == nil
	recordOrphans := electedSucceeded && (report.Completed || report.Ready || report.OrphansRemaining > 0)
	instruments.RecordRelationshipReferenceKeyBackfillPass(ctx, outcome, duration, electedSucceeded, report.Ready, report.OrphansRemaining, recordOrphans)
}

func relationshipReferenceKeyBackfillPollInterval(
	cfg relationshipReferenceKeyBackfillConfig,
	ran, ready bool,
	err error,
) time.Duration {
	if ran && !ready && err == nil {
		return cfg.FastPollInterval
	}
	return cfg.IdlePollInterval
}

// withRelationshipReferenceKeyBackfillLeadership holds session advisory lock
// (5318, 12019) on a dedicated connection and runs the backfill's queries and
// page transactions on that same session so even a single-connection pool
// cannot starve (#12019).
func withRelationshipReferenceKeyBackfillLeadership(
	ctx context.Context,
	database *sql.DB,
	backfill func(context.Context, *sql.Conn) error,
) (bool, error) {
	return withSessionAdvisoryLeadership(
		ctx,
		database,
		relationshipReferenceKeyBackfillAdvisoryLockClass,
		relationshipReferenceKeyBackfillAdvisoryLockID,
		"relationship reference candidate key backfill",
		backfill,
	)
}
