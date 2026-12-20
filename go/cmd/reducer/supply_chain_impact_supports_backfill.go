// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintgate"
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
	return runSupplyChainImpactSupportsBackfillWithGate(ctx, database, instruments, logger, nil)
}

func runSupplyChainImpactSupportsBackfillWithGate(ctx context.Context, database *sql.DB, instruments *telemetry.Instruments, logger *slog.Logger, gate *maintgate.Gate) error {
	backfill := postgres.SupplyChainImpactSupportsBackfill{DB: postgres.SQLDB{DB: database}}
	knownExploitedFill := postgres.SupplyChainImpactKnownExploitedFill{DB: postgres.SQLDB{DB: database}}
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
		} else if ran && err == nil && complete {
			// Fold the online known_exploited fill (#12366, arbiter Option C)
			// into the existing supports-backfill loop once supports are
			// complete, avoiding an extra standalone goroutine while enforcing
			// the shared maintgate.Gate, WAL pacing, and per-step timeout.
			wait = stepKnownExploitedFillUnderGate(ctx, database, knownExploitedFill.RunStep, gate, logger)
			if ctx.Err() != nil {
				return ctx.Err()
			}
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
	// knownExploitedFillGateLoopName identifies this pass to the shared
	// maintgate.Gate (pg_stat_progress_create_index, replay lag, concurrency).
	knownExploitedFillGateLoopName = "supply_chain_impact_known_exploited_fill"
	// knownExploitedFillPassSteps bounds the steps one leadership pass runs,
	// so a long sweep hands the election back regularly.
	knownExploitedFillPassSteps = 200
	// knownExploitedFillPassBudget bounds one pass in wall time.
	knownExploitedFillPassBudget = time.Minute
	// knownExploitedFillStepTimeout bounds each RunStep call (including
	// nextPair and verifySlice reads) so no single query runs unbounded.
	knownExploitedFillStepTimeout = 30 * time.Second
	// knownExploitedFillWriteStepDelay paces consecutive write chunks so the
	// online fill never bursts WAL behind an active reducer or index build.
	knownExploitedFillWriteStepDelay = 100 * time.Millisecond
	// knownExploitedFillIdlePoll paces a finished, contended, or failed pass.
	knownExploitedFillIdlePoll = 30 * time.Second
)

func knownExploitedFillStepDelay(filled int64) time.Duration {
	if filled <= 0 {
		return 0
	}
	return knownExploitedFillWriteStepDelay
}

// stepKnownExploitedFillUnderGate runs one elected known-exploited fill pass
// gated by the shared maintgate.Gate and returns the next poll delay. When the
// completion marker is already ready, it returns idle without taking the
// leadership lock.
func stepKnownExploitedFillUnderGate(
	ctx context.Context,
	database *sql.DB,
	step func(context.Context) (postgres.SupplyChainImpactKnownExploitedFillReport, error),
	gate *maintgate.Gate,
	logger *slog.Logger,
) time.Duration {
	return stepKnownExploitedFillWithReady(
		ctx,
		func(readyCtx context.Context) (bool, error) {
			if database == nil {
				return false, errors.New("supply chain impact known exploited readiness requires a database")
			}
			return postgres.SupplyChainImpactKnownExploitedReady(readyCtx, postgres.SQLDB{DB: database})
		},
		func(runCtx context.Context) (ran, complete bool, pausedReason string, err error) {
			ran, err = withAdvisoryLeadership(runCtx, database, supportsBackfillAdvisoryLockClass, knownExploitedFillAdvisoryLockID,
				func(passCtx context.Context) error {
					var passErr error
					complete, pausedReason, passErr = runKnownExploitedFillPass(passCtx, step, gate, knownExploitedFillStepDelay, logger)
					return passErr
				})
			return ran, complete, pausedReason, err
		},
		logger,
	)
}

func stepKnownExploitedFillWithReady(
	ctx context.Context,
	readyFn func(context.Context) (bool, error),
	runLeaderPass func(context.Context) (ran, complete bool, pausedReason string, err error),
	logger *slog.Logger,
) time.Duration {
	if readyFn != nil {
		readyCtx, cancel := context.WithTimeout(ctx, knownExploitedFillStepTimeout)
		ready, readyErr := readyFn(readyCtx)
		cancel()
		if ctx.Err() != nil {
			return knownExploitedFillIdlePoll
		}
		if readyErr == nil && ready {
			return knownExploitedFillIdlePoll
		}
		if readyErr != nil && logger != nil {
			logger.Warn("supply chain impact known exploited readiness check failed; falling through to fill pass",
				"error", readyErr)
		}
	}
	started := time.Now()
	ran, complete, pausedReason, err := runLeaderPass(ctx)
	if ctx.Err() != nil {
		return knownExploitedFillIdlePoll
	}
	if err != nil && logger != nil {
		logger.Error("supply chain impact known exploited fill pass failed",
			"error", err, "duration_seconds", time.Since(started).Seconds())
	}
	if pausedReason != "" {
		return maintGatePausePollInterval(pausedReason, supportsBackfillFastPoll, knownExploitedFillIdlePoll)
	}
	if ran && err == nil && !complete {
		return supportsBackfillFastPoll
	}
	return knownExploitedFillIdlePoll
}

// runKnownExploitedFillPass runs steps until the fill completes, the shared
// maintenance gate pauses it (index build, replica lag, concurrency limit, or
// probe error), the step or time budget runs out, or a step fails.
func runKnownExploitedFillPass(
	ctx context.Context,
	step func(context.Context) (postgres.SupplyChainImpactKnownExploitedFillReport, error),
	gate *maintgate.Gate,
	stepDelay func(int64) time.Duration,
	logger *slog.Logger,
) (complete bool, pausedReason string, err error) {
	deadline := time.Now().Add(knownExploitedFillPassBudget)
	for i := 0; i < knownExploitedFillPassSteps && time.Now().Before(deadline); i++ {
		release, reason, gateErr := gate.Acquire(ctx, knownExploitedFillGateLoopName)
		if reason != "" {
			if logger != nil {
				logger.Warn("supply chain impact known exploited fill paused",
					"reason", reason, "error", gateErr)
			}
			return false, reason, nil
		}
		if gateErr != nil {
			return false, "", gateErr
		}
		stepCtx, cancel := context.WithTimeout(ctx, knownExploitedFillStepTimeout)
		report, stepErr := step(stepCtx)
		cancel()
		release()
		if stepErr != nil {
			return false, "", stepErr
		}
		if report.Verified && report.Missing > 0 && logger != nil {
			logger.Warn("supply chain impact known exploited fill verification found disagreeing supports; restarting the sweep",
				"missing", report.Missing, "slice_duration_seconds", report.VerifySliceDuration.Seconds())
		}
		if report.Complete {
			if logger != nil && report.Verified {
				logger.Info("supply chain impact known exploited fill complete")
			}
			return true, "", nil
		}
		if stepDelay != nil {
			if delay := stepDelay(report.Filled); delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return false, "", ctx.Err()
				case <-timer.C:
				}
			}
		}
	}
	return false, "", nil
}
