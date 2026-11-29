// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Driver of the bounded full winners resweep (#11119, option B of the binding
// ruling). The guarded full runs as a sequence of short transactions, each of
// which takes the resweep advisory lock, re-reads the sweep row and the stored
// contract under it, and runs exactly one step:
//
//   - start: pin S_start from the DB clock, the previous watermark and the
//     supports-ready gate, by compare-and-set on full_id;
//   - batch: fold staging through the bounded collapse, run the range probe
//     (stages one identifier-edged interval and drains its fact marks), run
//     the shipped active-facts, operator, rank and apply statements, and
//     advance the cursor by compare-and-set;
//   - final: stamp GREATEST(prev, LEAST(S_start, residual_min - 1us)), the
//     contract and the enrichment first-carry claim, and close the sweep.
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
// tick (supply_chain_impact_winners_keyed.go) and the single-transaction full
// (supply_chain_impact_canonical_winners_rebuild.go) all run after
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
	// winnersFullSweepStepLegacy means the gate is closed: the caller runs
	// the single-transaction full (the closed-gate key space has no
	// identifier-edged cursor yet, #11119 handoff).
	winnersFullSweepStepLegacy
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
	guard winnersFullGuard,
	budget int64,
) (winnersFullSweepOutcome, error) {
	var none winnersFullSweepOutcome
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
		return winnersFullSweepOutcome{Result: supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true}}, nil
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
		return winnersFullSweepOutcome{Result: stop}, nil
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
	ready, err := SupplyChainImpactSupportsReady(ctx, tx)
	if err != nil {
		// An unreadable gate never flips the sweep onto the guarded key
		// space: the caller runs the single-transaction full, which picks
		// the payload-expression probe on the same failure.
		ready = false
	}
	plan := planWinnersFullSweepStep(sweep, stored, guard, ready, watermark)
	switch plan {
	case winnersFullSweepPlanStop:
		stop, _ := guard.stopsOn(stored)
		return winnersFullSweepOutcome{Result: stop, Sweep: sweep}, nil
	case winnersFullSweepPlanStandDown:
		return winnersFullSweepOutcome{Result: supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true, StoodDown: true}, Sweep: sweep}, nil
	case winnersFullSweepPlanLegacy:
		if sweep.Running {
			// A gate that closed mid-sweep ends the sweep without a stamp:
			// the single-transaction full the caller runs next rebuilds and
			// stamps the whole table.
			if err := abortWinnersFullSweep(ctx, tx, sweep.FullID); err != nil {
				return none, err
			}
			if err := tx.Commit(); err != nil {
				return none, fmt.Errorf("commit bounded full winners sweep abort: %w", err)
			}
		}
		return winnersFullSweepOutcome{Step: winnersFullSweepStepLegacy, Sweep: sweep}, nil
	case winnersFullSweepPlanStart:
		out, err := s.startWinnersFullSweepStep(ctx, tx, sweep)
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
	winnersFullSweepPlanLegacy
	winnersFullSweepPlanStart
	winnersFullSweepPlanBatch
	winnersFullSweepPlanFinal
)

// planWinnersFullSweepStep decides the step once the guard let the full run
// (the stored contract is below this binary's, or absent). A running sweep of
// this binary's contract continues across ticks and pods.
// A running sweep of a newer binary's contract stands this binary down; one
// of an older binary's, or one pinned to the other side of the gate, restarts.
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
			return winnersFullSweepPlanLegacy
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
		return winnersFullSweepPlanLegacy
	}
	return winnersFullSweepPlanStart
}

// startWinnersFullSweepStep pins S_start, the previous watermark and the gate
// and commits the start. A lost compare-and-set rolls back.
func (s SupplyChainImpactWinnersStore) startWinnersFullSweepStep(
	ctx context.Context,
	tx db.Transaction,
	sweep winnersFullSweep,
) (winnersFullSweepOutcome, error) {
	var none winnersFullSweepOutcome
	sStart, err := scanWinnersTime(ctx, tx, selectWinnersKeyedTickClockSQL, "read bounded full winners sweep clock")
	if err != nil {
		return none, err
	}
	prev, err := readWinnersPreStampWatermark(ctx, tx)
	if err != nil {
		return none, err
	}
	started, err := startWinnersFullSweep(ctx, tx, sweep.FullID, SupplyChainImpactWinnersContractVersion, sStart, prev, true)
	if err != nil {
		return none, err
	}
	if started == nil {
		return winnersFullSweepOutcome{Step: winnersFullSweepStepLostRace, Sweep: sweep}, nil
	}
	if err := tx.Commit(); err != nil {
		return none, fmt.Errorf("commit bounded full winners sweep start: %w", err)
	}
	s.Instruments.RecordSupplyChainImpactWinnersFullSweepStart(ctx, sweep.Running)
	return winnersFullSweepOutcome{Step: winnersFullSweepStepStarted, Sweep: *started}, nil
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
