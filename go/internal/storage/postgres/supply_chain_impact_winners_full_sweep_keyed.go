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

// The keyed tick's side of the bounded full sweep (#11119 round-3 ruling
// decision 2). No keyed route reaches the single-transaction full:
//
//   - Rule A (keyed exclusion): under the resweep lock, after the contract
//     re-read, the tick reads the sweep row with a plain SELECT. A running
//     sweep of this binary's target owns the table: the tick rolls back and
//     continues that sweep in continue-only mode, which never starts one. A
//     running sweep of a newer target stands the tick down.
//   - Rule B (keyed cap): a tick whose admitted window expands past the
//     keyed cap deletes no admitted row and runs no rebuild. In the same
//     transaction it re-reads the supports-ready gate (a closed gate starts
//     nothing) and starts the sweep by compare-and-set (reason keyed_cap,
//     S_start the tick stamp, the scope-mark set recorded), commits, and
//     continues in the driver. A current-contract sweep may start only in
//     the transaction that proved its reason under the lock.

// peekWinnersFullSweepSQL reads whether a sweep runs and its target, without
// creating the row: zero rows means no sweep ever ran.
const peekWinnersFullSweepSQL = `
SELECT s_start IS NOT NULL, COALESCE(target_contract_version, 0)
FROM ` + winnersFullSweepTable + `
WHERE singleton = 1`

// peekWinnersFullSweep runs peekWinnersFullSweepSQL in the tick transaction.
func peekWinnersFullSweep(ctx context.Context, tx db.Transaction) (running bool, target int64, err error) {
	rows, err := tx.QueryContext(ctx, peekWinnersFullSweepSQL)
	if err != nil {
		return false, 0, fmt.Errorf("read bounded full winners sweep row: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		if err := rows.Scan(&running, &target); err != nil {
			return false, 0, fmt.Errorf("scan bounded full winners sweep row: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, 0, fmt.Errorf("read bounded full winners sweep row: %w", err)
	}
	return running, target, nil
}

// keyedCapSweepRequest is the continue-only call the keyed tick hands a
// running or just-started keyed-cap sweep to. It stops only on a newer
// stored contract: the stored contract is current on this route.
var keyedCapSweepRequest = winnersFullSweepRequest{
	guard:        winnersFullUnlessNewer,
	reason:       telemetry.SupplyChainImpactWinnersFullReasonKeyedCap,
	continueOnly: true,
}

// keyedTickSweepExclusion applies rule A in the tick transaction. handled
// reports that the tick must return result: a stand-down, or the continued
// sweep after the tick transaction rolled back.
func (s SupplyChainImpactWinnersStore) keyedTickSweepExclusion(
	ctx context.Context,
	tx db.Transaction,
) (result supplychaincore.SupplyChainImpactWinnersResweep, handled bool, err error) {
	running, target, err := peekWinnersFullSweep(ctx, tx)
	if err != nil || !running {
		return result, false, err
	}
	switch {
	case target > SupplyChainImpactWinnersContractVersion:
		return supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true, StoodDown: true}, true, nil
	case target == SupplyChainImpactWinnersContractVersion:
		// The tick wrote nothing yet; releasing its lock lets the sweep's
		// own step transactions take it.
		if err := tx.Rollback(); err != nil {
			return result, true, fmt.Errorf("roll back keyed tick before the running full sweep: %w", err)
		}
		result, err = s.sweepWinnersFull(ctx, keyedCapSweepRequest)
		return result, true, err
	default:
		// An older binary's sweep: its next step stands down on the stored
		// contract, and this tick's stamp restarts any sweep that resumes.
		return result, false, nil
	}
}

// startKeyedCapSweep applies rule B after runKeyedOrFull found the admitted
// window over the keyed cap and the tick's own staging collapse folded every
// staged mark it saw (a truncated one prefolds instead, #11836 ruling C:
// prefoldKeyedCapSweep): in the tick transaction, which still holds the
// lock and deleted no admitted row, it re-reads the supports-ready gate, starts
// the sweep at S_start = the tick stamp, records the scope-mark set, commits,
// and continues the sweep in the driver. A closed gate (Skipped with
// SupportsNotReady) and a lost compare-and-set both roll back through the
// caller's deferred rollback and start nothing.
func (s SupplyChainImpactWinnersStore) startKeyedCapSweep(
	ctx context.Context,
	tx db.Transaction,
	tickStamp time.Time,
) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	var (
		sweep    winnersFullSweep
		started  *winnersFullSweep
		recorded int64
		stored   supplychaincore.SupplyChainImpactWinnersContract
		ready    bool
		residual winnersStagingResidual
	)
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseSweepStart, func() error {
		// The maintainer read the gate before the lease; a gate that
		// closed since then must not get a start committed (the next step
		// would only abort it), so the start re-reads it under the lock.
		var err error
		if ready, err = SupplyChainImpactSupportsReady(ctx, tx); err != nil || !ready {
			return err
		}
		if sweep, err = readWinnersFullSweep(ctx, tx); err != nil {
			return err
		}
		if stored, err = readWinnersContract(ctx, tx); err != nil {
			return err
		}
		prev, err := readWinnersPreStampWatermark(ctx, tx)
		if err != nil {
			return err
		}
		started, recorded, err = startWinnersFullSweepInTx(ctx, tx, sweep, telemetry.SupplyChainImpactWinnersFullReasonKeyedCap, tickStamp, prev)
		if err != nil || started == nil {
			return err
		}
		residual, err = countWinnersStagingResidual(ctx, tx, "count staging residual at the keyed-cap sweep start")
		return err
	}); err != nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{}, err
	}
	if !ready {
		s.Instruments.RecordSupplyChainImpactWinnersFullSweepSkipped(ctx, telemetry.SupplyChainImpactWinnersFullSweepSkipSupportsNotReady)
		return supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true, SupportsNotReady: true}, nil
	}
	if started == nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{Skipped: true}, nil
	}
	if err := s.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseCommit, tx.Commit); err != nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{}, fmt.Errorf("commit keyed-cap full winners sweep start: %w", err)
	}
	s.Instruments.RecordSupplyChainImpactWinnersFullSweepStart(ctx, sweep.Running)
	out := winnersFullSweepOutcome{
		Step: winnersFullSweepStepStarted, Sweep: *started, StoredContract: stored.StoredVersion, ScopeMarksRecorded: recorded,
		StagingResidual: residual.count, StagingResidualUpperBound: residual.upperBound,
	}
	if sweep.Running {
		out.RestartCause = "older_contract"
	}
	winnersFullSweepLoop{instruments: s.Instruments, logger: s.logger()}.logStart(ctx, out)
	return s.sweepWinnersFull(ctx, keyedCapSweepRequest)
}
