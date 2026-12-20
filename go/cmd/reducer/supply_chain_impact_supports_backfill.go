// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	supportsBackfillAdvisoryLockID = 10880
	// supportsBackfillPassSteps bounds the steps one leadership pass runs, so a
	// long sweep hands the election back regularly.
	supportsBackfillPassSteps = 200
	// supportsBackfillPassBudget bounds one pass in wall time.
	supportsBackfillPassBudget = time.Minute

	// supportsBackfillIdlePoll paces a finished, contended, or failed pass. A
	// finished sweep costs a marker read and a dirty-scope check per poll, and
	// that poll is also how soon a scope an old writer marked gets drained.
	supportsBackfillIdlePoll = 30 * time.Second
)

// startSupplyChainImpactSupportsBackfill starts the reducer-owned supports
// backfill and returns a wait function for shutdown before the database closes.
func startSupplyChainImpactSupportsBackfill(ctx context.Context, run func(context.Context) error, logger *slog.Logger) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := run(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("supply chain impact supports backfill stopped", "error", err)
		}
	}()
	return func() { <-done }
}

// runSupplyChainImpactSupportsBackfill repeats the backfill until the readiness
// marker is set, then idles on a marker read. Each pass has one elected reducer
// owner across replicas; a replica that loses the election waits for the next
// poll.
func runSupplyChainImpactSupportsBackfill(ctx context.Context, database *sql.DB, instruments *telemetry.Instruments, logger *slog.Logger) error {
	backfill := postgres.SupplyChainImpactSupportsBackfill{DB: postgres.SQLDB{DB: database}}
	for {
		started := time.Now()
		complete := false
		ran, err := withSupportsBackfillLeadership(ctx, database, func(passCtx context.Context) error {
			var passErr error
			complete, passErr = runSupportsBackfillPass(passCtx, backfill.RunStep, instruments, logger)
			return passErr
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch {
		case err != nil:
			recordSupportsBackfillStep(ctx, instruments, telemetry.SupplyChainImpactSupportsBackfillStepFailed)
			if logger != nil {
				logger.Error("supply chain impact supports backfill pass failed", "error", err, "duration_seconds", time.Since(started).Seconds())
			}
		case !ran:
			recordSupportsBackfillStep(ctx, instruments, telemetry.SupplyChainImpactSupportsBackfillStepContended)
		}
		wait := supportsBackfillIdlePoll
		if ran && err == nil && !complete {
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

// runSupportsBackfillPass runs steps until the backfill completes, the step
// budget or the time budget runs out, or a step fails. It records telemetry for
// every step and reports whether the marker is set.
func runSupportsBackfillPass(
	ctx context.Context,
	step func(context.Context) (postgres.SupplyChainImpactSupportsBackfillReport, error),
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (bool, error) {
	deadline := time.Now().Add(supportsBackfillPassBudget)
	for i := 0; i < supportsBackfillPassSteps && time.Now().Before(deadline); i++ {
		stepStarted := time.Now()
		report, err := step(ctx)
		if err != nil {
			// A failed verification slice still reports its duration, so a
			// statement timeout shows on the slice histogram. A slice cut short by
			// shutdown is not a failure and records nothing, like the step itself.
			if report.VerifySlice != "" && ctx.Err() == nil {
				instruments.RecordSupplyChainImpactSupportsVerifySlice(ctx, report.VerifySlice, report.VerifySliceDuration)
			}
			return false, err
		}
		outcome := supportsBackfillOutcome(report)
		recordSupportsBackfillStep(ctx, instruments, outcome)
		instruments.RecordSupplyChainImpactSupportsBackfillStepResult(ctx, outcome, time.Since(stepStarted), report.DirtyScopes)
		if report.VerifySlice != "" {
			instruments.RecordSupplyChainImpactSupportsVerifySlice(ctx, report.VerifySlice, report.VerifySliceDuration)
		}
		instruments.RecordSupplyChainImpactSupportsRows(ctx, telemetry.SupplyChainImpactSupportsActionUnchanged,
			telemetry.SupplyChainImpactSupportsSourceBackfill, report.Unchanged)
		// The backfill's write-on-change upsert reports one Written count for
		// supports it inserted or changed, so source=backfill counts both under
		// action=inserted; only the writer source separates inserted from updated.
		instruments.RecordSupplyChainImpactSupportsRows(ctx, telemetry.SupplyChainImpactSupportsActionInserted,
			telemetry.SupplyChainImpactSupportsSourceBackfill, report.Written)
		instruments.RecordSupplyChainImpactSupportsRows(ctx, telemetry.SupplyChainImpactSupportsActionDeleted,
			telemetry.SupplyChainImpactSupportsSourceBackfill, report.Removed)
		if outcome == telemetry.SupplyChainImpactSupportsBackfillStepGap && logger != nil {
			logger.Warn("supply chain impact supports backfill verification found live findings without a support; restarting the sweep",
				"missing_capped", report.Missing, "slice_duration_seconds", report.VerifySliceDuration.Seconds())
		}
		if report.Complete && report.DirtyScopes == 0 {
			instruments.RecordSupplyChainImpactSupportsBackfillReady(ctx, true)
			if outcome == telemetry.SupplyChainImpactSupportsBackfillStepComplete && logger != nil {
				logger.Info("supply chain impact supports backfill complete")
			}
			return true, nil
		}
		instruments.RecordSupplyChainImpactSupportsBackfillReady(ctx, false)
	}
	return false, nil
}

// supportsBackfillOutcome classifies one step into the closed outcome set.
func supportsBackfillOutcome(report postgres.SupplyChainImpactSupportsBackfillReport) string {
	switch {
	case report.Drained > 0:
		return telemetry.SupplyChainImpactSupportsBackfillStepDrain
	case report.Verified && report.Missing > 0:
		return telemetry.SupplyChainImpactSupportsBackfillStepGap
	case report.Complete && report.Verified:
		return telemetry.SupplyChainImpactSupportsBackfillStepComplete
	case report.Complete:
		return telemetry.SupplyChainImpactSupportsBackfillStepIdle
	case report.VerifySlice != "":
		// An advance, an orphan cleanup, or a last slice the fence held back.
		return telemetry.SupplyChainImpactSupportsBackfillStepVerify
	default:
		return telemetry.SupplyChainImpactSupportsBackfillStepChunk
	}
}

func recordSupportsBackfillStep(ctx context.Context, instruments *telemetry.Instruments, outcome string) {
	instruments.RecordSupplyChainImpactSupportsBackfillStep(ctx, outcome)
}

// withSupportsBackfillLeadership holds a session advisory lock on a dedicated
// connection while fn runs. The lock only elects the one reducer that sweeps; the
// steps run on the normal pool, each under the conflict-domain locks that keep
// them safe against writers. A contending reducer skips the pass.
func withSupportsBackfillLeadership(ctx context.Context, database *sql.DB, fn func(context.Context) error) (ran bool, err error) {
	return withAdvisoryLeadership(ctx, database, supportsBackfillAdvisoryLockClass, supportsBackfillAdvisoryLockID, fn)
}

// The known-exploited fill loop (#12366, arbiter Option C). It backfills the
// typed known_exploited column on supports written before migration 537
// under its own marker; the keyed TOP-1 probe reads the typed column only
// after this marker and the key-presence marker both complete, while every
// wide path derives the flag from the payload, so the loop is an online
// optimization gate, never a correctness gate. It runs only when the
// winners maintainer runs (startupCfg.winnersEnabled): the maintainer is
// the consumer the marker serves. Structured slog lines are the operator
// signal; no new telemetry surface ships with it.

const (
	// knownExploitedFillAdvisoryLockID elects the one reducer running the
	// fill under supportsBackfillAdvisoryLockClass (5319). It must stay
	// distinct from every other lock id under that class (10880 supports
	// backfill, 10884 asset-index backfill, 10885 legacy retraction; 10881,
	// 10882 and 10883 are retired fill ids) — a uniqueness test pins it.
	knownExploitedFillAdvisoryLockID = 10886
	// knownExploitedFillPassSteps bounds the steps one leadership pass runs,
	// so a long sweep hands the election back regularly.
	knownExploitedFillPassSteps = 200
	// knownExploitedFillPassBudget bounds one pass in wall time.
	knownExploitedFillPassBudget = time.Minute
	// knownExploitedFillIdlePoll paces a finished, contended, or failed pass.
	knownExploitedFillIdlePoll = 30 * time.Second
)

// startKnownExploitedFillIfEnabled starts the fill loop when the winners
// maintainer is enabled and returns a wait function for shutdown before the
// database closes. When disabled it returns a no-op.
func startKnownExploitedFillIfEnabled(ctx context.Context, enabled bool, database *sql.DB, logger *slog.Logger) func() {
	if !enabled {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := runKnownExploitedFill(ctx, database, logger); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("supply chain impact known exploited fill stopped", "error", err)
		}
	}()
	return func() { <-done }
}

// runKnownExploitedFill repeats elected fill passes until the marker
// completes, then idles on a marker read per poll (a completed fill's step
// is that read). A replica that loses the election waits for the next poll.
func runKnownExploitedFill(ctx context.Context, database *sql.DB, logger *slog.Logger) error {
	fill := postgres.SupplyChainImpactKnownExploitedFill{DB: postgres.SQLDB{DB: database}}
	for {
		started := time.Now()
		complete := false
		ran, err := withAdvisoryLeadership(ctx, database, supportsBackfillAdvisoryLockClass, knownExploitedFillAdvisoryLockID,
			func(passCtx context.Context) error {
				var passErr error
				complete, passErr = runKnownExploitedFillPass(passCtx, fill.RunStep, logger)
				return passErr
			})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && logger != nil {
			logger.Error("supply chain impact known exploited fill pass failed",
				"error", err, "duration_seconds", time.Since(started).Seconds())
		}
		wait := knownExploitedFillIdlePoll
		if ran && err == nil && !complete {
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

// runKnownExploitedFillPass runs steps until the fill completes, the step or
// time budget runs out, or a step fails. It reports whether the marker is set.
func runKnownExploitedFillPass(
	ctx context.Context,
	step func(context.Context) (postgres.SupplyChainImpactKnownExploitedFillReport, error),
	logger *slog.Logger,
) (bool, error) {
	deadline := time.Now().Add(knownExploitedFillPassBudget)
	for i := 0; i < knownExploitedFillPassSteps && time.Now().Before(deadline); i++ {
		report, err := step(ctx)
		if err != nil {
			return false, err
		}
		if report.Verified && report.Missing > 0 && logger != nil {
			logger.Warn("supply chain impact known exploited fill verification found disagreeing supports; restarting the sweep",
				"missing", report.Missing, "slice_duration_seconds", report.VerifySliceDuration.Seconds())
		}
		if report.Complete {
			if logger != nil && report.Verified {
				logger.Info("supply chain impact known exploited fill complete")
			}
			return true, nil
		}
	}
	return false, nil
}
