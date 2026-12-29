// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// SupplyChainImpactTx is the transaction surface one impact write runs in.
// The conflict-domain lock, the finding upsert, and the retraction of
// superseded findings must commit or roll back together (#6831).
type SupplyChainImpactTx interface {
	factwrite.Execer
	// QueryContext runs a read inside the write transaction: the changed-row
	// read and the recovery CVE read (#9695).
	QueryContext(ctx context.Context, query string, args ...any) (SupplyChainImpactRows, error)
	Commit() error
	Rollback() error
}

// SupplyChainImpactBeginner opens the transaction for one impact write.
// Production wires postgres.SupplyChainImpactBeginner over the reducer's
// instrumented database.
type SupplyChainImpactBeginner interface {
	BeginSupplyChainImpactTx(context.Context) (SupplyChainImpactTx, error)
}

// RunSupplyChainImpactTx runs one pass in its own transaction: commit on
// success, rollback on any statement failure, so a pass never leaves a
// half-applied upsert or retraction behind.
func RunSupplyChainImpactTx(
	ctx context.Context,
	beginner SupplyChainImpactBeginner,
	write SupplyChainImpactWrite,
	rows []factwrite.VersionedRow,
	meta []ChangedRow,
	payloads []map[string]any,
	protected ProtectedScanImpactPublicationSet,
	hasProtected bool,
	now time.Time,
) (SupplyChainImpactTxOutcome, error) {
	tx, err := beginner.BeginSupplyChainImpactTx(ctx)
	if err != nil {
		return SupplyChainImpactTxOutcome{}, fmt.Errorf("begin supply chain impact transaction: %w", err)
	}
	outcome, err := commitSupplyChainImpactRows(ctx, tx, write, rows, meta, payloads, protected, hasProtected, now)
	if err != nil {
		// Only the lock-wait observation and the statement timings accumulated
		// before the failure survive a failed pass: they are durations and
		// counts, not results. The caller records the timings under
		// outcome=rolled_back, beside RecordSupplyChainImpactWriteTx.
		failed := SupplyChainImpactTxOutcome{goEvidenceLocked: outcome.goEvidenceLocked, goEvidenceLockWait: outcome.goEvidenceLockWait, Statements: outcome.Statements}
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			return failed, fmt.Errorf("%w; rollback: %v", err, rbErr)
		}
		return failed, err
	}
	commitStarted := time.Now()
	commitErr := tx.Commit()
	outcome.Statements.add(supplyChainImpactTxStmtCommit, time.Since(commitStarted), 0)
	if commitErr != nil {
		// The lock-wait observation and the statement timings survive a failed
		// commit too: the pass ran its statements and timed its commit.
		failed := SupplyChainImpactTxOutcome{goEvidenceLocked: outcome.goEvidenceLocked, goEvidenceLockWait: outcome.goEvidenceLockWait, Statements: outcome.Statements}
		return failed, fmt.Errorf("commit supply chain impact transaction: %w", commitErr)
	}
	return outcome, nil
}

// commitSupplyChainImpactRowsTimed is the timed body behind
// commitSupplyChainImpactRows: the same statements in the same order, each
// region folded into timings with clock reads and struct stores only, never
// logging or metric IO.
func commitSupplyChainImpactRowsTimed(
	ctx context.Context,
	tx SupplyChainImpactTx,
	write SupplyChainImpactWrite,
	rows []factwrite.VersionedRow,
	meta []ChangedRow,
	payloads []map[string]any,
	protected ProtectedScanImpactPublicationSet,
	hasProtected bool,
	now time.Time,
	timings *SupplyChainImpactTxStatementTimings,
) (SupplyChainImpactTxOutcome, error) {
	var publisher ProtectedScanImpactPublisher
	var authorizer ProtectedScanImpactAuthorizer
	if hasProtected {
		var ok bool
		publisher, ok = tx.(ProtectedScanImpactPublisher)
		if !ok {
			return SupplyChainImpactTxOutcome{}, fmt.Errorf("protected scan impact publication transaction is required")
		}
		authorizer, ok = tx.(ProtectedScanImpactAuthorizer)
		if !ok {
			return SupplyChainImpactTxOutcome{}, fmt.Errorf("protected scan impact authorization transaction is required")
		}
		if err := authorizer.AuthorizeProtectedScanImpactResults(ctx, protected); err != nil {
			return SupplyChainImpactTxOutcome{}, fmt.Errorf("authorize protected scan impact result: %w", err)
		}
	}
	// Lock before any impact row lock this transaction takes, so the only
	// wait two passes of one (scope, generation) can form is on this lock:
	// no lock-order cycle is possible. Passes for other scopes or
	// generations hash to other keys and never wait here.
	lockStarted := time.Now()
	_, lockErr := tx.ExecContext(
		ctx, LockSupplyChainImpactConflictDomainQuery,
		SupplyChainImpactConflictDomainKeyExported(write.ScopeID, write.GenerationID),
	)
	timings.add(supplyChainImpactTxStmtConflictLock, time.Since(lockStarted), 0)
	if lockErr != nil {
		return SupplyChainImpactTxOutcome{}, fmt.Errorf("lock supply chain impact conflict domain: %w", lockErr)
	}
	// The suppression diff runs before the admission row is written: its
	// duplicate answer reads only previously committed admissions, so a
	// first pass is never judged by its own upsert, and the fail-closed
	// answer for a pending generation rolls back with no admission row. The
	// union lands on changedCVEs below, before the owed marker is recorded,
	// so a suppression-only change still sets the marker (#10019).
	suppStarted := time.Now()
	supp, err := runSuppressionDiff(ctx, tx, write.ScopeID, write.GenerationID,
		write.ScopeFactKinds, write.Recovery, write.SuppressionDiffTimeout)
	timings.add(supplyChainImpactTxStmtSuppressionDiff, time.Since(suppStarted), 0)
	if err != nil {
		return SupplyChainImpactTxOutcome{suppression: supp}, err
	}
	// Diff own-scope vulnerability.affected_product facts before admission for
	// the same reason (#11743): unanchored NVD scopes write zero finding rows,
	// so changed/retracted affected_product CVEs must enter ChangedCVEIDs and
	// fanout_owed before admission records this generation as covered.
	apDiff, err := runTimedAffectedProductDiff(ctx, tx, write, timings)
	if err != nil {
		return SupplyChainImpactTxOutcome{suppression: supp, affectedProductDiff: apDiff}, err
	}
	// Admission second, still before any row is touched: a pass whose fencing
	// token is older than one already admitted for this (scope, generation) is
	// rejected whole. Without it a stale pass that commits after a fresher one
	// still inserts fact ids the fresher pass did not derive, leaving a union
	// no pass derived (#7142). A partial-evidence pass is admitted like any
	// other: it upserts, and only the retraction below is skipped.
	admissionStarted := time.Now()
	admitted, err := tryAdmitSupplyChainImpactWrite(ctx, tx, write.ScopeID, write.GenerationID, write.FencingToken, now)
	timings.add(supplyChainImpactTxStmtAdmission, time.Since(admissionStarted), 0)
	if err != nil {
		return SupplyChainImpactTxOutcome{}, err
	}
	if !admitted {
		return SupplyChainImpactTxOutcome{}, SupplyChainImpactWriteSupersededError{
			ScopeID:      write.ScopeID,
			GenerationID: write.GenerationID,
			FencingToken: write.FencingToken,
		}
	}
	// Claim the #11031 first-seen stamps after admission (a rejected stale
	// pass never stamps). Rows already carry the pre-stamp marshal, so
	// remarshal only when the claim resolved stamps: stamping passes pay a
	// second marshal per row, unstamped passes keep the single one. The
	// store is optional: only the production transaction implements it,
	// so unit-test transactions keep writing stamp-free payloads the cohort
	// classifier excludes as no-stamp.
	if err := claimSupplyChainImpactFirstSeen(ctx, tx, write, rows, payloads, now); err != nil {
		return SupplyChainImpactTxOutcome{suppression: supp}, err
	}
	// Read what the pass is about to overwrite, after the lock (no concurrent
	// pass of this conflict domain can change it) and before the upsert, so the
	// change set compares the new rows with the rows they replace (#9695).
	storedStarted := time.Now()
	stored, err := ReadStoredSupplyChainImpactFindings(ctx, tx, write.ScopeID, write.GenerationID)
	timings.add(supplyChainImpactTxStmtStoredRead, time.Since(storedStarted), int64(len(stored)))
	if err != nil {
		return SupplyChainImpactTxOutcome{suppression: supp}, err
	}
	// The supports of the pass's rows, in this transaction and under the lock above
	// (WriteSupplyChainImpactFindingRows is the one step every admission of finding
	// rows runs, the advisory-group cell's included). No fact row is written.
	if err := WriteSupplyChainImpactFindingRows(ctx, tx, rows, timings); err != nil {
		return SupplyChainImpactTxOutcome{}, err
	}
	supports, hasSupports := tx.(SupplyChainImpactSupportsMaintainer)
	// keep is the fact-id set this pass wrote: the retraction below tombstones
	// every other active row of the generation. It is built once so the
	// capture and the retraction name the same set.
	keep := make([]string, 0, len(rows))
	for _, row := range rows {
		keep = append(keep, row.FactID)
	}
	// Name the keys this pass changed for the winners keyed resweep (#9805), in
	// the transaction that changes them. A rewrite to an identical digest names
	// nothing, so an unchanged rerun issues no extra statement. A key this
	// pass's own retraction tombstones is named there, so the capture leaves
	// it out: one pass stages one dirty row per key (#11411).
	if err := captureTimedWinnersDirtyKeys(ctx, tx, write, meta, stored, keep, timings); err != nil {
		return SupplyChainImpactTxOutcome{}, err
	}
	if hasProtected {
		if err := publisher.PublishProtectedScanImpactResults(ctx, protected); err != nil {
			return SupplyChainImpactTxOutcome{}, fmt.Errorf("publish protected scan impact result: %w", err)
		}
	}
	rowChanged := ChangedCVEIDs(meta, stored, write.GenerationID, write.FencingToken, !write.PartialEvidence, write.ScopedCVEIDs)
	suppMembers := ExpandSuppressionCVEIDsThroughMembers(supp.CveIDs, meta, stored)
	if len(suppMembers) > 0 {
		rowChanged = finding.UnionSortedStrings(rowChanged, suppMembers)
	}
	if len(apDiff.CveIDs) > 0 {
		rowChanged = finding.UnionSortedStrings(rowChanged, apDiff.CveIDs)
	}
	// The touched-group set (#10411) is computed from the same meta and
	// stored rows with the same change judgement, keyed coalesced so
	// CVE-less rows name their advisory group. Suppression ids join it the
	// way they join changedCVEs: a changed suppression names CVE and
	// advisory ids (#10409), and a group keyed by either id is named by
	// exactly that id. A suppression that scopes neither id names no group
	// here either — the same blind spot
	// countSuppressionsWithoutIdentityScope reports for the holder fan-out.
	touchedGroups := TouchedGroupIDs(meta, stored, write.GenerationID, write.FencingToken, !write.PartialEvidence, write.ScopedCVEIDs)
	if len(supp.CveIDs) > 0 {
		touchedGroups = finding.UnionSortedStrings(touchedGroups, supp.CveIDs)
	}
	// Derived is the disjoint-compare input (#9740): every row the pass
	// wrote plus every row its retraction deletes. The suppression diff
	// joins the union because a suppression-only change rewrites rows the
	// meta below already carries; naming its ids twice is harmless.
	derived := finding.UnionSortedStrings(DerivedCVEIDs(meta, stored, write.GenerationID, write.FencingToken, !write.PartialEvidence, write.ScopedCVEIDs), suppMembers)
	if len(apDiff.CveIDs) > 0 {
		derived = finding.UnionSortedStrings(derived, apDiff.CveIDs)
	}
	idMeta, idStored := identityChangedRows(meta, stored)
	idChanged := finding.UnionSortedStrings(ChangedCVEIDs(idMeta, idStored, write.GenerationID, write.FencingToken, !write.PartialEvidence, write.ScopedCVEIDs), suppMembers)
	if len(apDiff.CveIDs) > 0 {
		idChanged = finding.UnionSortedStrings(idChanged, apDiff.CveIDs)
	}
	idTouched := finding.UnionSortedStrings(TouchedGroupIDs(idMeta, idStored, write.GenerationID, write.FencingToken, !write.PartialEvidence, write.ScopedCVEIDs), supp.CveIDs)
	outcome := SupplyChainImpactTxOutcome{
		identityChangedCVEs:   idChanged,
		identityTouchedGroups: idTouched,
		changedCVEs:           rowChanged,
		derivedCVEs:           derived,
		suppressionCVEs:       supp.CveIDs,
		affectedProductCVEs:   apDiff.CveIDs,
		touchedGroups:         touchedGroups,
		suppression:           supp,
		affectedProductDiff:   apDiff,
	}
	// The genuine identity-change subset rides alongside the touched set so
	// the D6 counter fires only on real re-keys, never on commit shape
	// (#10408 F1): ordinary EPSS-only refreshes, admissions, rollovers, and
	// same-key rewrites report Count false.
	outcome.rekey = ReportRekeyIdentity(meta, stored, write.GenerationID, write.FencingToken, !write.PartialEvidence, write.ScopedCVEIDs)
	outcome.staleCopyRepairs = StaleCopyRepairsOf(meta, stored, write.GenerationID)
	// The owed marker also covers the advisory-group enqueue (#10411): a
	// pass whose only changes are CVE-less (group keys live in advisory_id)
	// has empty changedCVEs but still owes its touched groups a
	// projection, so the crash-recovery rerun must re-drive it too.
	// The marker updates this pass's own fact_work_items row, the row a fence's holder
	// reopen updates, so it is recorded after the go-evidence lock below: holding it while
	// waiting for the lock would close a cycle with a fence holding the exclusive lock.
	owed := write.Owed != nil && (len(outcome.changedCVEs) > 0 || len(outcome.touchedGroups) > 0)
	if !write.PartialEvidence {
		deleted, err := retractTimedSupersededFindings(ctx, tx, write, keep, supports, hasSupports, timings)
		if err != nil {
			return SupplyChainImpactTxOutcome{}, err
		}
		outcome.retracted = deleted
	}
	if write.Recovery {
		recoveryCVEs, recoveryGroups, err := readTimedRecoveryReport(ctx, tx, write, timings)
		if err != nil {
			return SupplyChainImpactTxOutcome{}, err
		}
		outcome.recoveryCVEs = recoveryCVEs
		outcome.touchedGroups = finding.UnionSortedStrings(outcome.touchedGroups, recoveryGroups)
	}
	// Record the scope's durable per-scope pass state last (#10389): a
	// partial pass marks the scope stuck with its causes, a full complete
	// pass clears it, and a scoped complete leaves the state untouched
	// because it re-derives only its stamped subset (#9779). It runs on the
	// admitted path only, and it fails the pass when the state cannot be
	// recorded: state that disagrees with the committed rows is worse than
	// a retried pass. A stale generation's pass records nothing (#10422);
	// the skip rides the outcome to a handler signal so operators can see
	// it. Late placement is load-bearing: the fence decides on the
	// freshest READ COMMITTED snapshot, so a newer generation that commits
	// while this pass's bulk writes run is seen and the stale write
	// skipped, instead of committing over the newer clear. Only a commit
	// landing between this statement and the commit below can still
	// interleave, and no bulk work runs in that window.
	passStateStarted := time.Now()
	outcome.PassStateSkipped, err = recordSupplyChainImpactScopePassState(ctx, tx, write, now)
	timings.add(supplyChainImpactTxStmtPassState, time.Since(passStateStarted), 0)
	if err != nil {
		return SupplyChainImpactTxOutcome{}, err
	}
	// The go-evidence lock and recheck close the pass (#11327), apart from the owed
	// marker: the shared lock is held for a recheck and a commit, so a fence waits
	// milliseconds. No statement above writes, row-locks or table-locks fact_work_items
	// or writes or row-locks a scope or generation row (the pre-lock classifier and the
	// storage census pin this), so this wait cannot close a cycle with a fence holding the exclusive lock.
	locked, wait, err := closeTimedGoEvidence(ctx, tx, write, owed, timings)
	outcome.goEvidenceLocked, outcome.goEvidenceLockWait = locked, wait
	if err != nil {
		return SupplyChainImpactTxOutcome{goEvidenceLocked: locked, goEvidenceLockWait: wait}, err
	}
	return outcome, nil
}

// RetractSupersededSupplyChainImpactFindingsQuery deletes every support row of this
// (scope, generation) that the current pass did not just write (#6831, moved from
// tombstoning fact rows to deleting supports by #10880 PR-C2 i). A finding's fact
// id embeds its whole logical identity, including repository_id, so a pass that
// later anchors a finding to a repository mints a NEW fact id; without this
// statement the earlier repo-less row stays next to it forever.
// (The conflict-domain advisory lock lives in writer_admission.go on this side;
// the C2 duplicate block is dropped to keep one definition.)
//
// NOT IN (SELECT unnest($3)) instead of fact_id <> ALL($3): the reducer's pgx
// connection caches prepared statements, and under a generic plan
// <> ALL($param) is a linear per-row array scan -- measured 2889 ms for 20000
// scope rows against a 10000-id keep set, versus 57 ms for the hashed subplan
// this form always gets (#6831). The keep set never carries NULL, so NOT IN has
// no NULL trap here.
//
// There is no per-row fencing predicate: a stale pass is rejected whole by the
// admission row before any statement runs, and the conflict-domain lock
// serializes the passes of one pair, so a row a fresher pass wrote is never in
// this pass's reach (arbiter-prc-design F4). The deleted rows' keys are staged
// for the winners resweep by the same statement (#9805, routed through the
// staging queue by #10837) and recorded in the retracted-keys table (#10880
// PR-C1 c), which reports two CTE-based counts: the supports it deleted and the
// distinct keys it marked. A retracted row is always a change. The DISTINCT
// collapses twin findings that share one key to one mark. The caller keeps the
// deleted count as FactsRetracted (prior finding rows, per the write-result
// contract) and the marked count as the fact_retract capture count.
//
// Arguments: $1 scope id, $2 generation id, $3 keep set of fact ids.
const RetractSupersededSupplyChainImpactFindingsQuery = `
WITH retracted AS (
    DELETE FROM supply_chain_impact_finding_supports
    WHERE scope_id = $1
      AND generation_id = $2
      AND fact_id NOT IN (SELECT unnest($3::text[]))` + retractedSupportsReturningSQL + retractedStagingSQL + retractedFindingKeysRecordSQL + retractedCountsSQL

// RetractSupersededSupplyChainImpactFindingsScopedQuery is the scoped-pass
// (#9779) twin of the replace-set retraction above: same CTE-based
// deleted/marked counts, but the statement only deletes rows inside the stamped
// CVE set ($4). Rows outside it are not the pass's to retire, so they are left
// byte-identical however stale the next full pass would find them. Rows
// without a cve_id never match the set and converge on the next full pass.
const RetractSupersededSupplyChainImpactFindingsScopedQuery = `
WITH retracted AS (
    DELETE FROM supply_chain_impact_finding_supports
    WHERE scope_id = $1
      AND generation_id = $2
      AND fact_id NOT IN (SELECT unnest($3::text[]))
      AND cve_id = ANY($4::text[])` + retractedSupportsReturningSQL + retractedStagingSQL + retractedFindingKeysRecordSQL + retractedCountsSQL

// retractedSupportsReturningSQL is the RETURNING list both retraction statements
// share: the five columns the winners dirty staging keys on, then the raw cve id
// and member set the retracted-keys record needs. The values come from the
// support's derived columns, which hold the same expressions the fact payload was
// read with, so the staged keys equal what the tombstone statement staged.
const retractedSupportsReturningSQL = `
    RETURNING
        package_id,
        repository_id,
        subject_digest,
        COALESCE(NULLIF(cve_id, ''), NULLIF(advisory_id, ''), '') AS c0,
        advisory_id,
        cve_id,
        COALESCE(payload #>> '{provenance,advisory_group_members}', '[]') AS members
),`

// retractedStagingSQL stages the distinct retracted keys for the winners resweep
// through the staging queue, as the tombstone statement did (#9805, #10837).
const retractedStagingSQL = `
ordered AS (
    SELECT DISTINCT package_id, repository_id, subject_digest, c0, advisory_id
    FROM retracted
    ORDER BY package_id, repository_id, subject_digest, c0, advisory_id
),
upserted AS (
    INSERT INTO supply_chain_impact_winners_dirty_staging
        (kind, source, package_id, repository_id, subject_digest, c0, advisory_id, shard_id)
    SELECT 'fact', 'fact_retract', package_id, repository_id, subject_digest, c0, advisory_id,
           eshu_supply_chain_impact_winners_shard(package_id, repository_id, subject_digest, c0, advisory_id)
    FROM ordered
    RETURNING 1
)`

// retractedCountsSQL reports the two counts the writer reads back: the supports
// deleted and the distinct keys marked.
const retractedCountsSQL = `
SELECT (SELECT count(*) FROM retracted) AS deleted,
       (SELECT count(*) FROM upserted) AS marked
`

// retractSupersededSupplyChainImpactFindings runs the replace-set retraction
// for one pass and returns its CTE-based counts: the prior finding rows it
// deleted, and the distinct dirty-log keys it marked. A scoped pass
// (#9779) retracts inside its stamped CVE set only.
func retractSupersededSupplyChainImpactFindings(
	ctx context.Context,
	tx SupplyChainImpactTx,
	scopeID string,
	generationID string,
	keepFactIDs []string,
	scopedCVEIDs []string,
) (deleted, marked int, err error) {
	query := RetractSupersededSupplyChainImpactFindingsQuery
	args := []any{scopeID, generationID, keepFactIDs}
	if len(scopedCVEIDs) > 0 {
		query = RetractSupersededSupplyChainImpactFindingsScopedQuery
		args = append(args, scopedCVEIDs)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, 0, fmt.Errorf("retract superseded supply chain impact findings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var deleted64, marked64 int64
	found := false
	for rows.Next() {
		if err := rows.Scan(&deleted64, &marked64); err != nil {
			return 0, 0, fmt.Errorf("read supply chain impact retraction counts: %w", err)
		}
		found = true
	}
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("read supply chain impact retraction counts: %w", err)
	}
	if !found {
		return 0, 0, fmt.Errorf("retract superseded supply chain impact findings: no count row")
	}
	return int(deleted64), int(marked64), nil
}
