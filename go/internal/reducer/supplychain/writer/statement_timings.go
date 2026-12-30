// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"fmt"
	"time"

	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// This file holds the per-statement write-transaction timing (#11430): the
// closed statement set, the pass's accumulation, and the timed phase helpers
// the statement runner calls. Only clock reads and struct stores run inside
// the transaction; the writer records the accumulation after the commit or
// rollback returns, beside RecordSupplyChainImpactWriteTx.

// SupplyChainImpactTxOutcome is what one committed pass reports: how many rows
// it retracted, which CVEs its rows changed, which groups it touched (#10408),
// and, for a recovery write, every CVE the scope's rows name. suppressionCVEs
// are the changed suppressions' CVEs (#10019); suppression is the diff report.
type SupplyChainImpactTxOutcome struct {
	retracted           int
	changedCVEs         []string
	derivedCVEs         []string
	recoveryCVEs        []string
	rekey               RekeyReport
	suppressionCVEs     []string
	affectedProductCVEs []string
	// touchedGroups are the coalesced advisory-group ids (#10411) the
	// pass's changed rows, changed suppressions, and (on recovery) every
	// stored row name. See SupplyChainImpactWriteResult.TouchedGroupIDs.
	touchedGroups []string
	// identityChangedCVEs and identityTouchedGroups are changedCVEs and
	// touchedGroups judged on the identity digest (D7, fanout_identity_gate.go).
	identityChangedCVEs, identityTouchedGroups []string
	suppression                                SuppressionDiffReport
	affectedProductDiff                        AffectedProductDiffReport
	// passStateSkipped reports the generation fence held (#10422): the
	// pass's generation was stale, so the per-scope pass-state row was
	// left untouched.
	PassStateSkipped bool
	// staleCopyRepairs counts the stored copies whose retraction state this
	// pass flipped (#10765); the handler counts them after the commit.
	staleCopyRepairs StaleCopyRepairs
	// goEvidenceLocked/Wait say whether the pass took the shared lock and how long its
	// lock statements took (#11327); the writer records them on the lock-wait histogram, even on a failed recheck.
	goEvidenceLocked   bool
	goEvidenceLockWait time.Duration
	// statements accumulates the per-statement-group wall time of the pass's
	// write transaction (#11430): one sample per entered group, the chunked
	// fact insert aggregated to one. Only clock reads and struct stores run
	// inside the transaction; the writer records the accumulation after the
	// commit or rollback returns, beside RecordSupplyChainImpactWriteTx, so
	// the timing adds no logging or metric IO to the tx. A failed pass keeps
	// the groups that ran, recorded under outcome=rolled_back.
	Statements SupplyChainImpactTxStatementTimings
}

// SupplyChainImpactTxStatement names one timed region of the impact write
// transaction, in emission order. The order matches
// telemetry.SupplyChainImpactWriteTxStatementLabels.
type SupplyChainImpactTxStatement int

const (
	supplyChainImpactTxStmtConflictLock SupplyChainImpactTxStatement = iota
	supplyChainImpactTxStmtSuppressionDiff
	// SupplyChainImpactTxStmtAffectedProductDiff defines a supply-chain domain constant in the writer package.
	SupplyChainImpactTxStmtAffectedProductDiff
	supplyChainImpactTxStmtAdmission
	supplyChainImpactTxStmtStoredRead
	// SupplyChainImpactTxStmtFactInsert defines a supply-chain domain constant in the writer package.
	SupplyChainImpactTxStmtFactInsert
	supplyChainImpactTxStmtSupportsUpsert
	supplyChainImpactTxStmtWinnersCapture
	supplyChainImpactTxStmtRetract
	// SupplyChainImpactTxStmtSupportsDelete defines a supply-chain domain constant in the writer package.
	SupplyChainImpactTxStmtSupportsDelete
	supplyChainImpactTxStmtRecoveryRead
	supplyChainImpactTxStmtPassState
	supplyChainImpactTxStmtGoEvidenceClose
	supplyChainImpactTxStmtCommit
	supplyChainImpactTxStmtCount
)

// supplyChainImpactTxStatementLabels maps each timed region to its closed
// telemetry label.
var supplyChainImpactTxStatementLabels = [supplyChainImpactTxStmtCount]string{
	telemetry.SupplyChainImpactWriteTxStatementConflictLock,
	telemetry.SupplyChainImpactWriteTxStatementSuppressionDiff,
	telemetry.SupplyChainImpactWriteTxStatementAffectedProductDiff,
	telemetry.SupplyChainImpactWriteTxStatementAdmission,
	telemetry.SupplyChainImpactWriteTxStatementStoredRead,
	telemetry.SupplyChainImpactWriteTxStatementFactInsert,
	telemetry.SupplyChainImpactWriteTxStatementSupportsUpsert,
	telemetry.SupplyChainImpactWriteTxStatementWinnersCapture,
	telemetry.SupplyChainImpactWriteTxStatementRetract,
	telemetry.SupplyChainImpactWriteTxStatementSupportsDelete,
	telemetry.SupplyChainImpactWriteTxStatementRecoveryRead,
	telemetry.SupplyChainImpactWriteTxStatementPassState,
	telemetry.SupplyChainImpactWriteTxStatementGoEvidenceClose,
	telemetry.SupplyChainImpactWriteTxStatementCommit,
}

// supplyChainImpactTxStatementSample is one region's accumulation: its total
// wall time, how many timed calls it aggregated (chunks for the fact insert),
// and the rows those calls carried.
type supplyChainImpactTxStatementSample struct {
	seconds float64
	calls   int
	rows    int64
}

// SupplyChainImpactTxStatementTimings accumulates one pass's per-region wall
// time. It is written by the writer goroutine only, so it needs no lock.
type SupplyChainImpactTxStatementTimings struct {
	samples [supplyChainImpactTxStmtCount]supplyChainImpactTxStatementSample
	present [supplyChainImpactTxStmtCount]bool
}

// add folds one timed call into the region's accumulation. It is safe on a nil
// receiver, so callers never branch on whether timing is enabled.
func (t *SupplyChainImpactTxStatementTimings) add(stmt SupplyChainImpactTxStatement, d time.Duration, rows int64) {
	if t == nil {
		return
	}
	t.samples[stmt].seconds += d.Seconds()
	t.samples[stmt].calls++
	t.samples[stmt].rows += rows
	t.present[stmt] = true
}

// Sample reports one region's accumulation: total seconds, timed calls, rows,
// and whether the region ran.
func (t SupplyChainImpactTxStatementTimings) Sample(stmt SupplyChainImpactTxStatement) (seconds float64, calls int, rows int64, ok bool) {
	if !t.present[stmt] {
		return 0, 0, 0, false
	}
	s := t.samples[stmt]
	return s.seconds, s.calls, s.rows, true
}

// ToTelemetry converts the accumulation to emission order, skipping the
// regions the pass never entered.
func (t SupplyChainImpactTxStatementTimings) ToTelemetry() []telemetry.SupplyChainImpactWriteTxStatementTiming {
	var out []telemetry.SupplyChainImpactWriteTxStatementTiming
	for stmt := SupplyChainImpactTxStatement(0); stmt < supplyChainImpactTxStmtCount; stmt++ {
		if !t.present[stmt] {
			continue
		}
		out = append(out, telemetry.SupplyChainImpactWriteTxStatementTiming{
			Statement: supplyChainImpactTxStatementLabels[stmt],
			Seconds:   t.samples[stmt].seconds,
		})
	}
	return out
}

// SupplyChainImpactWriteTxStatementOutcome maps a pass result to the closed
// statement-histogram outcome: committed, or rolled_back for every failure. A
// go-evidence recheck abort rolls its transaction back like any other failure,
// so it records rolled_back here even though the whole-tx histogram keeps its
// own recheck_aborted series.
func SupplyChainImpactWriteTxStatementOutcome(err error) string {
	if err == nil {
		return "committed"
	}
	return "rolled_back"
}

// commitSupplyChainImpactRows runs one pass's statements inside tx and returns
// what it retracted and changed. The per-statement timings accumulate on the
// returned outcome; a failed pass keeps the groups that ran.
func commitSupplyChainImpactRows(
	ctx context.Context,
	tx SupplyChainImpactTx,
	write SupplyChainImpactWrite,
	rows []factwrite.VersionedRow,
	meta []ChangedRow,
	payloads []map[string]any,
	protected ProtectedScanImpactPublicationSet,
	hasProtected bool,
	now time.Time,
) (SupplyChainImpactTxOutcome, error) {
	var timings SupplyChainImpactTxStatementTimings
	outcome, err := commitSupplyChainImpactRowsTimed(ctx, tx, write, rows, meta, payloads, protected, hasProtected, now, &timings)
	outcome.Statements = timings
	return outcome, err
}

// runTimedAffectedProductDiff runs the own-scope affected_product diff inside
// tx and folds its wall time and diff-row count into timings (#11743).
func runTimedAffectedProductDiff(
	ctx context.Context,
	tx SupplyChainImpactTx,
	write SupplyChainImpactWrite,
	timings *SupplyChainImpactTxStatementTimings,
) (AffectedProductDiffReport, error) {
	started := time.Now()
	rep, err := RunAffectedProductDiff(ctx, tx, write.ScopeID, write.GenerationID,
		write.ScopeFactKinds, write.Recovery, write.SuppressionDiffTimeout)
	timings.add(SupplyChainImpactTxStmtAffectedProductDiff, time.Since(started), int64(rep.Rows))
	return rep, err
}

// captureTimedWinnersDirtyKeys stages the identifiers the pass wrote when a
// capturer is present, folding the statement into the pass's winners_capture
// timing. A pass that names nothing to capture, or runs on a transaction
// without a capturer, records nothing.
func captureTimedWinnersDirtyKeys(
	ctx context.Context,
	tx SupplyChainImpactTx,
	write SupplyChainImpactWrite,
	meta []ChangedRow,
	stored []StoredFinding,
	keep []string,
	timings *SupplyChainImpactTxStatementTimings,
) error {
	capturer, ok := tx.(winners.SupplyChainImpactWinnersCapturer)
	if !ok {
		return nil
	}
	idents := DirtyIdentifiersToCapture(meta, stored, write.GenerationID)
	if len(idents) == 0 {
		return nil
	}
	idents = excludeRetiredWinnersDirtyIdentifiers(idents, stored, keep, write.GenerationID, write.FencingToken, write.PartialEvidence, write.ScopedCVEIDs)
	if len(idents) == 0 {
		return nil
	}
	captureStarted := time.Now()
	captured, err := capturer.CaptureWinnersDirtyFacts(ctx, idents)
	timings.add(supplyChainImpactTxStmtWinnersCapture, time.Since(captureStarted), captured)
	if err != nil {
		return fmt.Errorf("capture supply chain impact winners dirty keys: %w", err)
	}
	return nil
}

// retractTimedSupersededFindings runs the replace-set retraction — a single
// statement that deletes superseded supports directly (#10880 PR-C2, no
// tombstoned facts) — folding it into the pass's retract timing. It returns
// the deleted support count. The retraction also stages the winners dirty
// keys, and the transaction counts the deleted supports with the pass's other
// support rows once it commits.
func retractTimedSupersededFindings(
	ctx context.Context,
	tx SupplyChainImpactTx,
	write SupplyChainImpactWrite,
	keep []string,
	supports SupplyChainImpactSupportsMaintainer,
	hasSupports bool,
	timings *SupplyChainImpactTxStatementTimings,
) (int, error) {
	retractStarted := time.Now()
	deleted, marked, err := retractSupersededSupplyChainImpactFindings(ctx, tx, write.ScopeID, write.GenerationID, keep, write.ScopedCVEIDs)
	timings.add(supplyChainImpactTxStmtRetract, time.Since(retractStarted), int64(deleted))
	if err != nil {
		return 0, err
	}
	if hasSupports {
		supports.RecordRetractedImpactSupports(ctx, int64(deleted))
	}
	// The capture count is the marked keys, not the deleted rows:
	// twin findings that share one key collapse to one staged mark. It rides
	// the retraction whether or not this transaction maintains supports.
	if capturer, ok := tx.(winners.SupplyChainImpactWinnersCapturer); ok {
		capturer.RecordWinnersCapture(ctx, telemetry.SupplyChainImpactWinnersSourceFactRetract, int64(marked))
	}
	return deleted, nil
}

// readTimedRecoveryReport reads the recovery CVE and advisory-group ids the
// scope's rows name, folding both reads into the pass's recovery_read timing.
func readTimedRecoveryReport(
	ctx context.Context,
	tx SupplyChainImpactTx,
	write SupplyChainImpactWrite,
	timings *SupplyChainImpactTxStatementTimings,
) (cves, groups []string, err error) {
	recoveryCVEIDsStarted := time.Now()
	cves, err = readSupplyChainImpactCVEIDs(ctx, tx, write.ScopeID, write.GenerationID)
	timings.add(supplyChainImpactTxStmtRecoveryRead, time.Since(recoveryCVEIDsStarted), int64(len(cves)))
	if err != nil {
		return nil, nil, err
	}
	recoveryGroupIDsStarted := time.Now()
	groups, err = readSupplyChainImpactGroupIDs(ctx, tx, write.ScopeID, write.GenerationID)
	timings.add(supplyChainImpactTxStmtRecoveryRead, time.Since(recoveryGroupIDsStarted), int64(len(groups)))
	if err != nil {
		return nil, nil, err
	}
	return cves, groups, nil
}

// closeTimedGoEvidence runs the closing go-evidence statements — the shared
// locks, the recheck, and the owed marker when the pass owes one — folding
// them into the pass's go_evidence_close timing.
func closeTimedGoEvidence(
	ctx context.Context,
	tx SupplyChainImpactTx,
	write SupplyChainImpactWrite,
	owed bool,
	timings *SupplyChainImpactTxStatementTimings,
) (locked bool, wait time.Duration, err error) {
	goEvidenceCloseStarted := time.Now()
	locked, wait, err = lockAndRecheckGoEvidence(ctx, tx, write.GoEvidence)
	timings.add(supplyChainImpactTxStmtGoEvidenceClose, time.Since(goEvidenceCloseStarted), 0)
	if err == nil && owed {
		owedStarted := time.Now()
		wait, err = recordOwedAfterGoEvidenceLock(ctx, tx, write, locked, wait)
		timings.add(supplyChainImpactTxStmtGoEvidenceClose, time.Since(owedStarted), 0)
	}
	return locked, wait, err
}
