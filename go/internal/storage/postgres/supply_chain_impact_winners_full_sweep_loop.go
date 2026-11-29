// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Call loop of the bounded full winners sweep (#11119). One call runs step
// transactions until the sweep finishes, the guard stops it, ctx ends, or the
// resweep lock stays busy. The loop owns the copies budget (round-3 ruling
// decision 5):
//
//   - slow start: every call begins at WinnersFullSweepMinCopies and adapts
//     toward the 20 s batch target after each committed batch, so one slow
//     region cannot wedge every call at the largest budget;
//   - halve on abort: a batch that aborts on SQLSTATE 57014 or on the 55 s
//     step deadline retries the same cursor (the aborted batch rolled back,
//     so the row still holds it) at half the budget; at the floor the abort
//     is the call's error, classed statement_timeout.
//
// It also emits the sweep's operator signals: the batch, lock-wait, halving
// and progress metrics, and the start, restart, abort, halving, progress and
// finish log lines.

// winnersFullSweepStepDeadline bounds one sweep step transaction, not only
// each statement: a batch runs eight or more statements, each under the 60 s
// statement_timeout, so only a transaction deadline keeps its age under the
// 60 s acceptance bar.
var winnersFullSweepStepDeadline = 55 * time.Second

// winnersFullSweepProgressLogEvery is the committed-batch interval of the
// progress log line.
const winnersFullSweepProgressLogEvery = 25

// winnersFullSweepStepFunc runs one sweep step transaction at budget.
type winnersFullSweepStepFunc func(ctx context.Context, budget int64) (winnersFullSweepOutcome, error)

// winnersFullSweepBatchError marks an error from a batch step, so the loop
// can tell a batch abort (which it may retry at half the budget) from a
// failed start or final step (which it returns).
type winnersFullSweepBatchError struct {
	// FullID and Batch name the sweep and the batch index that aborted.
	FullID, Batch int64
	Err           error
}

// Error returns the wrapped error's text.
func (e *winnersFullSweepBatchError) Error() string { return e.Err.Error() }

// Unwrap returns the wrapped error.
func (e *winnersFullSweepBatchError) Unwrap() error { return e.Err }

// winnersFullSweepLoop is one sweep call's state; the store builds it and the
// hermetic tests drive it with a fake step.
type winnersFullSweepLoop struct {
	step winnersFullSweepStepFunc
	// pinned is the store's FullSweepCopies: positive pins the budget (the
	// adaptive sizing is off, halving still applies), zero or negative
	// slow-starts at the floor.
	pinned      int64
	deadline    time.Duration
	instruments *telemetry.Instruments
	logger      *slog.Logger
}

// sweepWinnersFull runs the bounded full sweep for one maintainer call. It
// returns a full-path result (the final step carries the sweep totals) or a
// Skipped result that wrote nothing but, at most, the abort of a running
// sweep. No route falls back to the single-transaction full.
func (s SupplyChainImpactWinnersStore) sweepWinnersFull(
	ctx context.Context,
	req winnersFullSweepRequest,
) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	loop := winnersFullSweepLoop{
		step: func(ctx context.Context, budget int64) (winnersFullSweepOutcome, error) {
			return s.stepWinnersFullSweep(ctx, req, budget)
		},
		pinned:      s.FullSweepCopies,
		deadline:    winnersFullSweepStepDeadline,
		instruments: s.Instruments,
		logger:      s.logger(),
	}
	return loop.run(ctx)
}

// logger is the store's sweep logger, slog.Default when none is set.
func (s SupplyChainImpactWinnersStore) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

// run is the call loop; see the file comment.
func (l winnersFullSweepLoop) run(ctx context.Context) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	budget := WinnersFullSweepMinCopies
	if l.pinned > 0 {
		budget = l.pinned
	}
	busy := 0
	var waited time.Duration
	for {
		if err := ctx.Err(); err != nil {
			return supplychaincore.SupplyChainImpactWinnersResweep{}, fmt.Errorf("bounded full winners sweep: %w", err)
		}
		started := time.Now()
		out, err := l.runStep(ctx, budget)
		elapsed := time.Since(started)
		if err != nil {
			next, retry, err := l.retryBudget(ctx, err, budget)
			if !retry {
				return supplychaincore.SupplyChainImpactWinnersResweep{}, err
			}
			budget = next
			continue
		}
		if out.Aborted {
			l.logAbort(ctx, out)
			out.Sweep.Running = false
		}
		l.recordProgress(ctx, out)
		switch out.Step {
		case winnersFullSweepStepFinished:
			l.logFinish(ctx, out)
			return out.Result, nil
		case winnersFullSweepStepBatch:
			if l.pinned <= 0 {
				budget = nextWinnersFullSweepBudget(budget, elapsed)
			}
			l.instruments.RecordSupplyChainImpactWinnersFullSweepBatch(ctx, elapsed)
			if out.Sweep.BatchesDone%winnersFullSweepProgressLogEvery == 0 || out.Sweep.RangesDone {
				l.logger.InfoContext(ctx, "supply chain impact winners full sweep progress",
					slog.Int64("full_id", out.Sweep.FullID),
					slog.Int64("batch", out.Sweep.BatchesDone),
					slog.Int64("budget", budget),
					slog.Int64("batch_copies", out.Batch.Copies),
					slog.Int64("batch_identifiers", out.Batch.Identifiers),
					slog.Float64("batch_seconds", elapsed.Seconds()),
					slog.Int64("copies_scanned", out.Sweep.Counts.Copies),
					slog.Bool("ranges_done", out.Sweep.RangesDone))
			}
		case winnersFullSweepStepStarted:
			l.logStart(ctx, out)
		case winnersFullSweepStepPrefold:
			// #11836 ruling C: the start's collapse was budget-truncated and
			// committed alone; the next step folds the next budget or starts.
			l.logger.InfoContext(ctx, "supply chain impact winners full sweep prefolded staging before its start",
				slog.Int64("prefold_rows", out.PrefoldRows),
				slog.Int64("staging_residual", out.StagingResidual),
				slog.Bool("staging_residual_upper_bound", out.StagingResidualUpperBound))
		case winnersFullSweepStepLostRace:
		default:
			if out.SkipReason != telemetry.SupplyChainImpactWinnersFullSweepSkipLockBusy {
				// The guard, the gate or an unproven start ended the call:
				// it wrote nothing but, at most, the abort above.
				l.instruments.RecordSupplyChainImpactWinnersFullSweepSkipped(ctx, out.SkipReason)
				return out.Result, nil
			}
			busy++
			if busy >= winnersFullSweepLockRetries {
				l.instruments.RecordSupplyChainImpactWinnersFullSweepLockWait(ctx, waited, false)
				l.instruments.RecordSupplyChainImpactWinnersFullSweepSkipped(ctx, out.SkipReason)
				return supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true}, nil
			}
			waitStart := time.Now()
			if err := waitWinnersFullSweepRetry(ctx); err != nil {
				return supplychaincore.SupplyChainImpactWinnersResweep{}, err
			}
			waited += time.Since(waitStart)
			continue
		}
		if busy > 0 {
			l.instruments.RecordSupplyChainImpactWinnersFullSweepLockWait(ctx, waited, true)
		}
		busy, waited = 0, 0
	}
}

// runStep runs one step under the per-step transaction deadline.
func (l winnersFullSweepLoop) runStep(ctx context.Context, budget int64) (winnersFullSweepOutcome, error) {
	if l.deadline <= 0 {
		return l.step(ctx, budget)
	}
	stepCtx, cancel := context.WithTimeout(ctx, l.deadline)
	defer cancel()
	out, err := l.step(stepCtx, budget)
	if err != nil && ctx.Err() == nil && errors.Is(stepCtx.Err(), context.DeadlineExceeded) {
		err = &winnersFullSweepDeadlineError{Err: err}
	}
	return out, err
}

// winnersFullSweepDeadlineError marks a step that ran past the per-step
// deadline while the call's own context was still live.
type winnersFullSweepDeadlineError struct{ Err error }

// Error returns the wrapped error's text with the deadline named.
func (e *winnersFullSweepDeadlineError) Error() string {
	return fmt.Sprintf("bounded full winners sweep step deadline: %v", e.Err)
}

// Unwrap returns the wrapped error.
func (e *winnersFullSweepDeadlineError) Unwrap() error { return e.Err }

// winnersFullSweepAbortCause classes err as a batch abort the loop may retry
// at half the budget: the cause label, or "" when err is anything else (a
// start or final failure, a parent cancellation, an SQL error).
func winnersFullSweepAbortCause(err error) string {
	var batch *winnersFullSweepBatchError
	if !errors.As(err, &batch) {
		return ""
	}
	var deadline *winnersFullSweepDeadlineError
	switch {
	case errors.As(err, &deadline):
		return telemetry.SupplyChainImpactWinnersFullSweepHalvingStepDeadline
	case winnersResweepTimeoutClass(err) != "":
		return telemetry.SupplyChainImpactWinnersFullSweepHalvingStatementTimeout
	default:
		return ""
	}
}

// retryBudget decides whether a failed step is retried: only a batch abort on
// statement_timeout or the step deadline, at half the budget, while the
// budget is above the floor and the call's own context is live. It logs and
// counts each halving. When it does
// not retry it returns the error the call reports: err itself, or for an
// abort at the floor err wrapped with the statement_timeout failure class
// and its cause.
func (l winnersFullSweepLoop) retryBudget(ctx context.Context, err error, budget int64) (int64, bool, error) {
	// A 57014 the caller's own cancellation raised (shutdown, a lost
	// lease) is the call's error, never a slow batch: no halving is logged
	// or counted (review P3-2).
	if ctx.Err() != nil {
		return budget, false, err
	}
	cause := winnersFullSweepAbortCause(err)
	if cause == "" {
		return budget, false, err
	}
	var batch *winnersFullSweepBatchError
	_ = errors.As(err, &batch)
	next, ok := halveWinnersFullSweepBudget(budget)
	if !ok {
		l.logger.ErrorContext(ctx, "supply chain impact winners full sweep batch aborted at the budget floor",
			slog.Int64("full_id", batch.FullID),
			slog.Int64("batch", batch.Batch),
			slog.Int64("budget", budget),
			slog.String("cause", cause),
			slog.String("failure_class", "statement_timeout"),
			slog.String("error", err.Error()))
		return budget, false, fmt.Errorf("bounded full winners sweep batch aborted at the %d-copy floor (failure class statement_timeout, cause %s): %w",
			budget, cause, err)
	}
	l.instruments.RecordSupplyChainImpactWinnersFullSweepHalving(ctx, cause)
	l.logger.WarnContext(ctx, "supply chain impact winners full sweep batch aborted, retrying at half the budget",
		slog.Int64("full_id", batch.FullID),
		slog.Int64("batch", batch.Batch),
		slog.Int64("budget_from", budget),
		slog.Int64("budget_to", next),
		slog.String("cause", cause))
	return next, true, nil
}

// recordProgress sets the sweep-row gauges from a step that read the row.
func (l winnersFullSweepLoop) recordProgress(ctx context.Context, out winnersFullSweepOutcome) {
	if out.Sweep.FullID == 0 && !out.Sweep.Running {
		return
	}
	l.instruments.RecordSupplyChainImpactWinnersFullSweepProgress(ctx, out.Sweep.Running,
		out.Sweep.BatchesDone, out.Sweep.Counts.Copies)
}

// logAbort logs and counts a running sweep a step ended without a stamp,
// with its cause, so a silent restart never doubles the wall time unseen.
func (l winnersFullSweepLoop) logAbort(ctx context.Context, out winnersFullSweepOutcome) {
	l.instruments.RecordSupplyChainImpactWinnersFullSweepAbort(ctx, out.AbortCause)
	l.logger.WarnContext(ctx, "supply chain impact winners full sweep aborted",
		slog.Int64("full_id", out.Sweep.FullID),
		slog.String("cause", out.AbortCause),
		slog.String("reason", out.Sweep.Reason),
		slog.Int64("batches_done", out.Sweep.BatchesDone),
		slog.Int64("copies_scanned", out.Sweep.Counts.Copies))
}

// logStart logs a committed start; a restart names the cause.
func (l winnersFullSweepLoop) logStart(ctx context.Context, out winnersFullSweepOutcome) {
	attrs := []any{
		slog.Int64("full_id", out.Sweep.FullID),
		slog.String("reason", out.Sweep.Reason),
		slog.Int64("scope_marks_recorded", out.ScopeMarksRecorded),
		slog.Int64("target_contract_version", out.Sweep.TargetContract),
		slog.Int64("stored_contract_version", out.StoredContract),
		slog.Time("s_start", out.Sweep.SStart),
		slog.Time("previous_watermark", out.Sweep.PrevWatermark),
		slog.Int64("staging_residual", out.StagingResidual),
		slog.Bool("staging_residual_upper_bound", out.StagingResidualUpperBound),
	}
	if out.RestartCause != "" {
		l.logger.WarnContext(ctx, "supply chain impact winners full sweep restarted",
			append(attrs, slog.String("cause", out.RestartCause))...)
		return
	}
	l.logger.InfoContext(ctx, "supply chain impact winners full sweep started", attrs...)
}

// logFinish logs the committed final stamp.
func (l winnersFullSweepLoop) logFinish(ctx context.Context, out winnersFullSweepOutcome) {
	r := out.Result
	l.logger.InfoContext(ctx, "supply chain impact winners full sweep finished",
		slog.Int64("full_id", out.Sweep.FullID),
		slog.Int64("contract_version", SupplyChainImpactWinnersContractVersion),
		slog.Int64("batches", out.Sweep.BatchesDone),
		slog.Float64("sweep_seconds", out.SweepSeconds),
		slog.Int64("copies_scanned", out.Sweep.Counts.Copies),
		slog.Int64("inserted", r.Inserted),
		slog.Int64("updated", r.Updated),
		slog.Int64("deleted", r.Deleted),
		slog.Int64("unchanged", r.Unchanged),
		slog.Int64("marks_drained", r.Identifiers),
		slog.Int64("pre_start_scope_marks_left", out.PreStartScopeLeft),
		slog.Int64("pre_start_fact_marks_left", out.PreStartFactLeft),
		slog.Time("previous_watermark", r.PreviousWatermark),
		slog.Time("watermark", r.Watermark))
}

// sampleWinnersFullSweepSQL reads the sweep row's progress without creating
// it (the create-on-read statement runs only under the resweep lock). Zero
// rows means no sweep ever ran.
const sampleWinnersFullSweepSQL = `
SELECT s_start IS NOT NULL, batches_done, copies_scanned
FROM ` + winnersFullSweepTable + `
WHERE singleton = 1`

// sampleWinnersFullSweep sets the sweep progress gauges from the persisted
// row. It reads nothing without instruments and is best effort: a failed read
// (an older schema, a busy database) leaves the gauges at their last value
// and logs at debug, because the gauges are the only consumer.
func (s SupplyChainImpactWinnersStore) sampleWinnersFullSweep(ctx context.Context) {
	if s.Instruments == nil || s.DB == nil {
		return
	}
	rows, err := s.DB.QueryContext(ctx, sampleWinnersFullSweepSQL)
	if err != nil {
		s.logger().DebugContext(ctx, "supply chain impact winners full sweep sample failed", slog.String("error", err.Error()))
		return
	}
	defer func() { _ = rows.Close() }()
	var (
		running         bool
		batches, copies int64
	)
	if rows.Next() {
		if err := rows.Scan(&running, &batches, &copies); err != nil {
			s.logger().DebugContext(ctx, "supply chain impact winners full sweep sample failed", slog.String("error", err.Error()))
			return
		}
	}
	if err := rows.Err(); err != nil {
		s.logger().DebugContext(ctx, "supply chain impact winners full sweep sample failed", slog.String("error", err.Error()))
		return
	}
	s.Instruments.RecordSupplyChainImpactWinnersFullSweepProgress(ctx, running, batches, copies)
}
