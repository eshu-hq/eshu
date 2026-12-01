// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Driver of the bounded full winners resweep (#11119, option B of the binding
// ruling). The guarded full runs as a sequence of short transactions, each of
// which takes the resweep advisory lock, re-reads the sweep row and the stored
// contract under it, and runs exactly one step:
//
//   - start: fold one bounded staging collapse; when the budget cut it,
//     commit that collapse as a prefold step and repeat (#11836), else pin
//     S_start from the DB clock, the previous watermark, the gate and the
//     start reason by compare-and-set on full_id, and record the scope marks
//     it sees; it runs only when the request proves its reason under the
//     lock;
//   - batch: fold staging through the bounded collapse, run the range probe
//     (stages one identifier-edged interval and drains its fact marks), run
//     the shipped active-facts, operator, rank and apply statements, and
//     advance the cursor by compare-and-set;
//   - final: drain the recorded scope marks that still match, stamp
//     GREATEST(prev, LEAST(S_start, residual_min - 1us)), the contract and
//     the enrichment first-carry claim, and close the sweep.
//
// Only the final step writes the watermark or the contract, so readers stay
// off the table (watermark older than two minutes) while it mixes contracts.
// The waiting wake runs after the final commit, in its own transaction under
// a 2 s lock_timeout, so it never extends the final step.
//
// The one-snapshot argument of the range drain needs every writer of the
// dirty log to hold the resweep advisory lock. In source today: the staging
// collapse (supply_chain_impact_winners_staging_collapse.go), the keyed settle
// and its drains (supply_chain_impact_winners_keyed_settle*.go), the keyed
// tick (supply_chain_impact_winners_keyed.go), the sweep's final scope drain
// (supply_chain_impact_winners_full_sweep_marks.go) and the single-transaction
// full (supply_chain_impact_canonical_winners_rebuild.go) all run after
// claimSupplyChainImpactWinnersResweep; the capture functions (migrations
// 310, 311, 352, 353, 355) insert into staging only. A new dirty-log writer
// outside the lock would break the drain, and
// TestWinnersDirtyLogWritersHoldTheResweepLock guards that list.

// winnersFullSweepStep names what one sweep transaction did.
type winnersFullSweepStep int

const (
	// winnersFullSweepStepNone ran nothing (the lock was busy, or the guard
	// stopped the full); see the result flags.
	winnersFullSweepStepNone winnersFullSweepStep = iota
	// winnersFullSweepStepStarted started (or restarted) a sweep.
	winnersFullSweepStepStarted
	// winnersFullSweepStepBatch committed one batch.
	winnersFullSweepStepBatch
	// winnersFullSweepStepFinished committed the final stamp.
	winnersFullSweepStepFinished
	// winnersFullSweepStepLostRace rolled back: another pod moved the row.
	winnersFullSweepStepLostRace
	// winnersFullSweepStepPrefold committed one budget-truncated staging
	// collapse in place of a start (#11836); the call repeats.
	winnersFullSweepStepPrefold
)

// winnersFullSweepOutcome is one step's report.
type winnersFullSweepOutcome struct {
	Step winnersFullSweepStep
	// Result carries the guard's stop flags (Skipped, ContractCurrent,
	// StoodDown) and, on the final step, the sweep totals.
	Result supplychaincore.SupplyChainImpactWinnersResweep
	// Batch is the committed batch's counts.
	Batch winnersFullSweepCounts
	// Sweep is the sweep row after the step.
	Sweep winnersFullSweep
	// StoredContract is the stored contract version the step read under the
	// lock (0 when none), for the start log line.
	StoredContract int64
	// RestartCause names why a start replaced a running sweep ("" for a
	// fresh start): older_contract, supports_ready_flipped or
	// watermark_moved.
	RestartCause string
	// SweepSeconds is the finished sweep's wall time from its start, on the
	// final step.
	SweepSeconds float64
	// Aborted reports that the step ended a running sweep without a stamp
	// (AbortCause names why) and committed only that.
	Aborted    bool
	AbortCause string
	// SkipReason names why a Skipped step ran nothing, one of the
	// telemetry.SupplyChainImpactWinnersFullSweepSkip* values.
	SkipReason string
	// ScopeMarksRecorded is the scope-mark set a start recorded.
	ScopeMarksRecorded int64
	// PrefoldRows is the staged rows a prefold step folded (#11836).
	// StagingResidual (an upper bound when StagingResidualUpperBound) is
	// the staging queue a start or a prefold left behind.
	PrefoldRows               int64
	StagingResidual           int64
	StagingResidualUpperBound bool
	// PreStartScopeLeft and PreStartFactLeft are the marks captured before
	// S_start the final left queued, by kind: only re-marked and
	// late-committed rows once the start prefolds (#11836).
	PreStartScopeLeft int64
	PreStartFactLeft  int64
}

// winnersFullSweepRequest is what one sweep call may do.
type winnersFullSweepRequest struct {
	// guard is the contract re-read under the lock that stops the call.
	guard winnersFullGuard
	// reason is the start reason a start records (one of the
	// telemetry.SupplyChainImpactWinnersFullReason* values); empty derives it
	// from the stored contract (no_watermark or contract_version).
	reason string
	// continueOnly forbids a start: the call only continues a running sweep
	// another transaction started after proving its reason under the lock
	// (the keyed-cap start, round-3 ruling decision 2).
	continueOnly bool
}

// winnersFullSweepLockRetries bounds the lock_busy retries of one sweep call
// before it returns Skipped. The sweep row persists, so a returned Skipped
// resumes at the cursor on the next tick; it never abandons the sweep.
const winnersFullSweepLockRetries = 3

// winnersFullSweepLockRetryWait is the wait between lock_busy retries.
var winnersFullSweepLockRetryWait = time.Second

// winnersFullSweepStatementTimeout guards every sweep statement. It is a
// guard, never the mechanism: the copies budget sizes a batch to the 20 s
// target.
const winnersFullSweepStatementTimeout = "60s"

// winnersFullSweepWakeLockTimeout bounds the post-commit wake's lock wait.
const winnersFullSweepWakeLockTimeout = "2s"

// setWinnersFullSweepLockTimeoutSQL scopes lock_timeout to one transaction.
const setWinnersFullSweepLockTimeoutSQL = `SELECT set_config('lock_timeout', $1, true)`

// waitWinnersFullSweepRetry waits one lock_busy retry interval or until ctx
// ends.
func waitWinnersFullSweepRetry(ctx context.Context) error {
	timer := time.NewTimer(winnersFullSweepLockRetryWait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("bounded full winners sweep: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// stepWinnersFullSweep runs one sweep transaction. It commits only a start,
// a batch or the final step; every other outcome rolls back.
func (s SupplyChainImpactWinnersStore) stepWinnersFullSweep(
	ctx context.Context,
	req winnersFullSweepRequest,
	budget int64,
) (winnersFullSweepOutcome, error) {
	var none winnersFullSweepOutcome
	guard := req.guard
	if s.DB == nil {
		return none, fmt.Errorf("supply chain impact winners database is required")
	}
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return none, fmt.Errorf("supply chain impact winners database must support transactions")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return none, fmt.Errorf("begin bounded full winners sweep step: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, pinWinnersFullReadCommittedSQL); err != nil {
		return none, fmt.Errorf("pin bounded full winners sweep isolation: %w", err)
	}
	claimed, err := claimSupplyChainImpactWinnersResweep(ctx, tx)
	if err != nil {
		return none, err
	}
	if !claimed {
		return winnersFullSweepOutcome{
			Result:     supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true},
			SkipReason: telemetry.SupplyChainImpactWinnersFullSweepSkipLockBusy,
		}, nil
	}
	// The guard runs first, exactly as the single-transaction full's
	// re-read does: a stored contract at or above this binary's means the
	// table already carries it, so nothing else runs (a sweep row another
	// writer left running is restarted by the next stale contract).
	stored, err := readWinnersContract(ctx, tx)
	if err != nil {
		return none, err
	}
	if stop, ok := guard.stopsOn(stored); ok {
		reason := telemetry.SupplyChainImpactWinnersFullSweepSkipContractCurrent
		if stop.StoodDown {
			reason = telemetry.SupplyChainImpactWinnersFullSweepSkipStoodDown
		}
		return winnersFullSweepOutcome{Result: stop, SkipReason: reason}, nil
	}
	if _, err := tx.ExecContext(ctx, pinWinnersResweepStatementTimeoutSQL, winnersFullSweepStatementTimeout); err != nil {
		return none, fmt.Errorf("pin bounded full winners sweep statement timeout: %w", err)
	}
	sweep, err := readWinnersFullSweep(ctx, tx)
	if err != nil {
		return none, err
	}
	watermark, err := readWinnersPreStampWatermark(ctx, tx)
	if err != nil {
		return none, err
	}
	// An unreadable gate is the step's error and aborts nothing (round-3
	// ruling decision 1): it is not a closed gate.
	ready, err := SupplyChainImpactSupportsReady(ctx, tx)
	if err != nil {
		return none, err
	}
	plan := planWinnersFullSweepStep(sweep, stored, guard, ready, watermark)
	switch plan {
	case winnersFullSweepPlanStop:
		stop, _ := guard.stopsOn(stored)
		return winnersFullSweepOutcome{Result: stop, Sweep: sweep, SkipReason: telemetry.SupplyChainImpactWinnersFullSweepSkipContractCurrent}, nil
	case winnersFullSweepPlanStandDown:
		return winnersFullSweepOutcome{
			Result: supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true, StoodDown: true}, Sweep: sweep,
			SkipReason: telemetry.SupplyChainImpactWinnersFullSweepSkipStoodDown,
		}, nil
	case winnersFullSweepPlanNotReady:
		// A closed gate writes nothing (round-3 ruling decision 1): the
		// marks of a not-ready period are not complete, so a running sweep
		// is aborted without a stamp, and the next start after the gate
		// reopens is a new sweep from a NULL cursor.
		return winnersFullSweepSkipAborting(ctx, tx, sweep,
			supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true, SupportsNotReady: true},
			telemetry.SupplyChainImpactWinnersFullSweepSkipSupportsNotReady)
	case winnersFullSweepPlanStart:
		reason, skip, err := req.provenStartReason(ctx, tx, stored, sweep.Running)
		if err != nil {
			return none, err
		}
		if skip != "" {
			// The call cannot prove a start reason under the lock: it
			// starts nothing, and a running sweep that needs a restart is
			// aborted so the route that can prove its reason starts anew.
			return winnersFullSweepSkipAborting(ctx, tx, sweep, supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true}, skip)
		}
		out, err := s.startWinnersFullSweepStep(ctx, tx, sweep, reason)
		out.StoredContract = stored.StoredVersion
		out.RestartCause = winnersFullSweepRestartCause(sweep, watermark)
		return out, err
	case winnersFullSweepPlanFinal:
		return s.finishWinnersFullSweepStep(ctx, tx, sweep)
	default:
		out, err := s.batchWinnersFullSweepStep(ctx, tx, sweep, budget)
		if err != nil {
			return out, &winnersFullSweepBatchError{FullID: sweep.FullID, Batch: sweep.BatchesDone + 1, Err: err}
		}
		return out, nil
	}
}

// winnersFullSweepSkipAborting ends a step that writes nothing but may end a
// running sweep: it aborts a running sweep (abortWinnersFullSweepSQL, the
// only write) and commits that, or commits nothing when no sweep runs.
// result is the call's Skipped result and reason its skip reason, also the
// abort cause.
func winnersFullSweepSkipAborting(
	ctx context.Context,
	tx db.Transaction,
	sweep winnersFullSweep,
	result supplychaincore.SupplyChainImpactWinnersResweep,
	reason string,
) (winnersFullSweepOutcome, error) {
	out := winnersFullSweepOutcome{Result: result, Sweep: sweep, SkipReason: reason}
	if !sweep.Running {
		return out, nil
	}
	if err := abortWinnersFullSweep(ctx, tx, sweep.FullID); err != nil {
		return winnersFullSweepOutcome{}, err
	}
	if err := tx.Commit(); err != nil {
		return winnersFullSweepOutcome{}, fmt.Errorf("commit bounded full winners sweep abort: %w", err)
	}
	out.Aborted, out.AbortCause = true, reason
	return out, nil
}

// winnersFullSweepRestartCause names why a start replaces the running sweep,
// in planWinnersFullSweepStep's order; "" when no sweep was running.
func winnersFullSweepRestartCause(sweep winnersFullSweep, watermark time.Time) string {
	switch {
	case !sweep.Running:
		return ""
	case sweep.TargetContract < SupplyChainImpactWinnersContractVersion:
		return "older_contract"
	case !sweep.SupportsReady:
		return "supports_ready_flipped"
	case !watermark.Equal(sweep.PrevWatermark):
		return "watermark_moved"
	default:
		return "unknown"
	}
}

// winnersFullSweepPlan is what one step transaction runs, decided under the
// lock from the sweep row, the stored contract, the guard and the gate.
type winnersFullSweepPlan int

const (
	winnersFullSweepPlanStop winnersFullSweepPlan = iota
	winnersFullSweepPlanStandDown
	winnersFullSweepPlanNotReady
	winnersFullSweepPlanStart
	winnersFullSweepPlanBatch
	winnersFullSweepPlanFinal
)

// planWinnersFullSweepStep decides the step once the guard let the full run
// (the stored contract is below this binary's, or absent). A running sweep of
// this binary's contract continues across ticks and pods.
// A running sweep of a newer binary's contract stands this binary down; a
// closed gate writes nothing (the step aborts a running sweep); one of an
// older binary's, or one pinned to the other side of the gate, restarts.
// A watermark that moved since the start also restarts it: no batch stamps,
// so a moved watermark means a binary that does not read the sweep row (an
// older full or keyed tick during a roll or a rollback) wrote the table
// mid-sweep, and the rows behind the cursor may no longer be this contract's.
// With no sweep running the guard decides, exactly as the single-transaction
// full's contract re-read does.
func planWinnersFullSweepStep(
	sweep winnersFullSweep,
	stored supplychaincore.SupplyChainImpactWinnersContract,
	guard winnersFullGuard,
	ready bool,
	watermark time.Time,
) winnersFullSweepPlan {
	binary := SupplyChainImpactWinnersContractVersion
	if sweep.Running {
		switch {
		case sweep.TargetContract > binary:
			return winnersFullSweepPlanStandDown
		case !ready:
			return winnersFullSweepPlanNotReady
		case sweep.TargetContract < binary || !sweep.SupportsReady || !watermark.Equal(sweep.PrevWatermark):
			return winnersFullSweepPlanStart
		case sweep.RangesDone:
			return winnersFullSweepPlanFinal
		default:
			return winnersFullSweepPlanBatch
		}
	}
	if _, stop := guard.stopsOn(stored); stop {
		if stored.StoredVersion > binary {
			return winnersFullSweepPlanStandDown
		}
		return winnersFullSweepPlanStop
	}
	if !ready {
		return winnersFullSweepPlanNotReady
	}
	return winnersFullSweepPlanStart
}

// provenStartReason decides, under the lock, whether this call may start a
// sweep and with which reason; skip names why not ("" when it may). A
// continue-only call never starts one. The supports-ready call re-reads
// full_needed under the lock (round-3 ruling decision 3) and starts only
// while it is still true. A contract-guarded call already proved its reason
// through the guard: the stored contract is absent or older.
func (r winnersFullSweepRequest) provenStartReason(
	ctx context.Context,
	tx db.Transaction,
	stored supplychaincore.SupplyChainImpactWinnersContract,
	running bool,
) (reason, skip string, err error) {
	switch {
	case r.continueOnly && !running:
		return "", telemetry.SupplyChainImpactWinnersFullSweepSkipNoRunningSweep, nil
	case r.continueOnly:
		return "", telemetry.SupplyChainImpactWinnersFullSweepSkipRestartNotProven, nil
	case r.reason == telemetry.SupplyChainImpactWinnersFullReasonSupportsReady:
		gate, err := readWinnersSupportsGate(ctx, tx)
		if err != nil {
			return "", "", err
		}
		if !gate.FullNeeded {
			return "", telemetry.SupplyChainImpactWinnersFullSweepSkipFullNotNeeded, nil
		}
		return r.reason, "", nil
	case r.reason != "":
		return r.reason, "", nil
	case !stored.Present:
		return telemetry.SupplyChainImpactWinnersFullReasonNoWatermark, "", nil
	default:
		return telemetry.SupplyChainImpactWinnersFullReasonContractVersion, "", nil
	}
}

// startWinnersFullSweepStep folds one bounded staging collapse into the
// dirty log, pins S_start, the previous watermark and the gate, records the
// scope marks the start sees (round-3 ruling decision 4) and commits the
// start. A collapse the budget cut commits alone as a prefold step instead
// (#11836 ruling C), so every staged pre-start mark reaches the recorded set.
// A lost compare-and-set rolls back.
func (s SupplyChainImpactWinnersStore) startWinnersFullSweepStep(
	ctx context.Context,
	tx db.Transaction,
	sweep winnersFullSweep,
	reason string,
) (winnersFullSweepOutcome, error) {
	var none winnersFullSweepOutcome
	collapsed, err := collapseWinnersStagingForShards(ctx, tx, int64(s.StagingCollapseMaxRows), s.effectiveShardCount())
	if err != nil {
		return none, err
	}
	if collapsed.truncated() {
		return s.commitWinnersFullSweepPrefold(ctx, tx, sweep, collapsed)
	}
	sStart, err := scanWinnersTime(ctx, tx, selectWinnersKeyedTickClockSQL, "read bounded full winners sweep clock")
	if err != nil {
		return none, err
	}
	prev, err := readWinnersPreStampWatermark(ctx, tx)
	if err != nil {
		return none, err
	}
	started, recorded, err := startWinnersFullSweepInTx(ctx, tx, sweep, reason, sStart, prev)
	if err != nil {
		return none, err
	}
	if started == nil {
		return winnersFullSweepOutcome{Step: winnersFullSweepStepLostRace, Sweep: sweep}, nil
	}
	out := winnersFullSweepOutcome{Step: winnersFullSweepStepStarted, Sweep: *started, ScopeMarksRecorded: recorded}
	if err := readWinnersFullSweepStartResidual(ctx, tx, &out); err != nil {
		return none, err
	}
	if err := tx.Commit(); err != nil {
		return none, fmt.Errorf("commit bounded full winners sweep start: %w", err)
	}
	s.Instruments.RecordSupplyChainImpactWinnersFullSweepStart(ctx, sweep.Running)
	return out, nil
}

// wakeWinnersFullSweepAfterCommit runs the waiting wake after the final
// commit, in its own transaction under a 2 s lock_timeout (#11119 ruling
// decision 5). A failed wake is reported, not fatal: the stamp committed, and
// the next maintainer commit wakes the same waits. The reopened-row count is
// deferred to the wake transaction's commit (#11624), the same contract the
// single-transaction full and the keyed tick keep: a rolled-back wake never
// moves the requeue counter.
func (s SupplyChainImpactWinnersStore) wakeWinnersFullSweepAfterCommit(ctx context.Context, watermark time.Time) error {
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return fmt.Errorf("supply chain impact winners database must support transactions")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin bounded full winners sweep wake: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, setWinnersFullSweepLockTimeoutSQL, winnersFullSweepWakeLockTimeout); err != nil {
		return fmt.Errorf("scope bounded full winners sweep wake lock_timeout: %w", err)
	}
	wakeCtx, deferredRequeues := deferWakeRequeues(ctx) // #11624: count at commit.
	if _, err := wakeWinnersWatermark(wakeCtx, tx, s.Instruments, WaitingWakeSiteInTx, watermark, time.Now().UTC()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit bounded full winners sweep wake: %w", err)
	}
	deferredRequeues.flush(ctx, s.Instruments)
	return nil
}
