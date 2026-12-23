// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Closed retirement states for repository_retirements.state (#7766). The
// commit gate refuses ingest for an open row (readmitted_at IS NULL) in any
// state except complete; a complete row is tombstone history.
const (
	// RetirementStatePending marks a requested retirement the fence has not run yet.
	RetirementStatePending = "pending"
	// RetirementStateRunning marks a retirement the runner is purging.
	RetirementStateRunning = "running"
	// RetirementStateBlocked marks a retirement waiting on a live lease or lock.
	RetirementStateBlocked = "blocked"
	// RetirementStateRepairingGraph marks a retirement re-driving graph retraction.
	RetirementStateRepairingGraph = "repairing_graph"
	// RetirementStateComplete marks a finished retirement: tombstone history.
	RetirementStateComplete = "complete"
	// RetirementStateFailed marks a retirement that stopped with residue.
	RetirementStateFailed = "failed"
)

// Closed retirement phases for repository_retirements.phase (#7766).
const (
	// RetirementPhaseFenced marks a retirement whose phase-1 mark committed.
	RetirementPhaseFenced = "fenced"
	// RetirementPhaseQuiesce marks a retirement draining reducer work.
	RetirementPhaseQuiesce = "quiesce"
	// RetirementPhaseBarrier marks a retirement past the intent barrier.
	RetirementPhaseBarrier = "barrier"
	// RetirementPhaseGraphRetract marks a retirement retracting graph edges.
	RetirementPhaseGraphRetract = "graph_retract"
	// RetirementPhasePurge marks a retirement deleting Postgres rows.
	RetirementPhasePurge = "purge"
	// RetirementPhaseCensus marks a retirement running the residue census.
	RetirementPhaseCensus = "census"
	// RetirementPhaseFinalize marks a retirement deleting the scope rows.
	RetirementPhaseFinalize = "finalize"
	// RetirementPhaseDone marks a retirement that reached complete.
	RetirementPhaseDone = "done"
)

// RetirementReasonOperatorRetired is the only reason code the tombstone
// accepts: retirement is always an explicit operator act, never an automatic
// policy outcome (#7766).
const RetirementReasonOperatorRetired = "operator_retired"

// ErrRetirementAlreadyOpen reports a second open retirement for one
// repository: the caller must close or readmit the open row first.
var ErrRetirementAlreadyOpen = errors.New("repository already has an open retirement")

// ErrRetirementMarkUnresolved reports a mark whose insert conflicted with an
// existing row while the repository had no open retirement left to resume or
// refuse: the conflicting open row closed between the insert and the read, or
// the retirement id collided with another row's key. Nothing was written; a
// retry with a fresh retirement id resolves it.
var ErrRetirementMarkUnresolved = errors.New("retirement mark conflicted with no open retirement to resume; retry")

// RetirementRequest carries the operator inputs that open one tombstone row.
type RetirementRequest struct {
	// RetirementID is the tombstone key ('rr_' prefix).
	RetirementID string
	// RepoID is the git repository scope identity (ingestion_scopes.partition_key).
	RepoID string
	// ScopeID is the default-branch scope being retired.
	ScopeID string
	// ReasonCode is always RetirementReasonOperatorRetired.
	ReasonCode string
	// ReasonHash is the safe hash of the operator's free-text reason.
	ReasonHash string
	// ActorClass names the authenticated actor class (operator, break-glass).
	ActorClass string
	// ActorIDHash is the safe hash of the actor identity, empty when anonymous.
	ActorIDHash string
	// IdempotencyKeyHash is the safe hash of the operator's idempotency key.
	IdempotencyKeyHash string
}

// RetirementRecord is the tombstone row the gate, runner, and read surfaces share.
type RetirementRecord struct {
	// RetirementID is the tombstone key.
	RetirementID string
	// RepoID is the retired repository scope identity.
	RepoID string
	// ScopeID is the retired default-branch scope.
	ScopeID string
	// State is one of the RetirementState* values.
	State string
	// Phase is one of the RetirementPhase* values.
	Phase string
}

// RetirementPreview carries the dry-run counts the tombstone's WARN log and
// rows_deleted ledger must later account for (#7766).
type RetirementPreview struct {
	// Generations counts scope_generations rows of the scopes.
	Generations int64
	// FactWorkItems counts fact_work_items rows of the scopes.
	FactWorkItems int64
	// ContentFiles counts content_files rows of the repository.
	ContentFiles int64
	// SharedIntents counts shared_projection_intents rows of the repository or scopes.
	SharedIntents int64
	// UnroutableIntents counts shared_projection_unroutable_intents rows
	// of the repository or scopes.
	UnroutableIntents int64
	// DeadLetters counts collector_generation_dead_letters rows of the scopes.
	DeadLetters int64
	// Scopes counts the ingestion_scopes rows the purge deletes. It equals the
	// ledger's ingestion_scopes entry.
	Scopes int64
	// DerivedScopes counts the repository's derived scopes among Scopes. It
	// equals the ledger's derived_ingestion_scopes entry.
	DerivedScopes int64
	// DerivedFacts counts fact_records rows of the derived scopes. It equals the
	// ledger's derived_fact_records entry.
	DerivedFacts int64
}

// RetirementStore owns the repository_retirements tombstone rows. It writes
// no other table and reads only the four preview tables, so the fence, the
// runner, and the admin surface share one query contract. The store only
// reads (QueryContext): the phase-1 fence writes through the fence
// transaction, never through this handle, so wiring passes the read store.
type RetirementStore struct {
	database db.Queryer
}

// NewRetirementStore binds the tombstone queries to the database.
func NewRetirementStore(database db.Queryer) RetirementStore {
	return RetirementStore{database: database}
}

// retirementRecordColumns is the scan order InsertPending and GetOpen share.
const retirementRecordColumns = "retirement_id, repo_id, scope_id, state, phase"

// retirementInsertPendingSQL opens one pending/fenced tombstone row, or
// writes nothing when the row conflicts with an existing one. InsertPending
// and the phase-1 fence marker share it through markRetirement so the two
// writers can never drift apart.
//
// It names no conflict target on purpose (#7766). Two unique partial indexes
// cover a same-repository insert: repository_retirements_open_repo_idx
// (repo_id) and repository_retirements_idempotency_idx (repo_id plus key).
// ON CONFLICT DO UPDATE arbitrates only the index its target names, and
// PostgreSQL checks every other unique index normally, so a concurrent
// same-key loser raised 23505 on the other one. DO NOTHING without a target
// arbitrates every unique index. Keeping both indexes keeps the previous
// release's ON CONFLICT (repo_id, idempotency_key_hash) target valid during
// a rolling upgrade or rollback.
const retirementInsertPendingSQL = `INSERT INTO repository_retirements
		(retirement_id, repo_id, scope_id, state, phase, reason_code, reason_hash,
		 actor_class, actor_id_hash, idempotency_key_hash, scope_id_hash,
		 generation_ids_hash, requested_at, updated_at)
		VALUES ($1, $2, $3, 'pending', 'fenced', $4, $5, $6, $7, $8, '', '', NOW(), NOW())
		ON CONFLICT DO NOTHING
		RETURNING ` + retirementRecordColumns

// retirementOpenRowSQL reads the repository's open tombstone row and its key
// after the insert wrote nothing. It must run as its own statement: under
// READ COMMITTED a new statement sees the winner the insert waited for, which
// a CTE beside the insert (sharing its snapshot) would not. Under REPEATABLE
// READ the insert itself fails with 40001 on a winner its snapshot cannot
// see, so this read never runs on a stale snapshot.
const retirementOpenRowSQL = `SELECT ` + retirementRecordColumns + `, idempotency_key_hash
		FROM repository_retirements WHERE repo_id = $1 AND readmitted_at IS NULL`

// retirementResetFailedSQL resets a same-key failed tombstone back to
// pending (#10822 S1), clearing the failure and lease columns while
// preserving fenced_at, the captured graph keys, phase, graph_step_cursor,
// and attempt_count. markRetirement issues it on every same-key resume (not
// only when the open row reads failed): the statement matches zero rows for
// a non-failed row, and running it unconditionally keeps its column grants
// on the least-privilege manifest's always-executed path, so the necessity
// proof still exercises every granted column.
const retirementResetFailedSQL = `UPDATE repository_retirements
		SET state = 'pending', failure_class = '', failure_details = '{}'::jsonb,
		    blocked_reason = '', lease_owner = NULL, claim_until = NULL,
		    next_attempt_at = NOW(), updated_at = NOW()
		WHERE retirement_id = $1 AND readmitted_at IS NULL AND state = 'failed'
		RETURNING ` + retirementRecordColumns

// markRetirement opens or resumes the repository's tombstone row on q, which
// is the pool for InsertPending and the fence transaction for the marker. A
// fresh row or a same-key open row returns that row; a same-key failed row
// first resets to pending (#10822 S1). A different-key open
// row fails with ErrRetirementAlreadyOpen. A conflict with no open row left
// (it closed between the two statements, or the retirement id collided with
// another row's primary key) fails with ErrRetirementMarkUnresolved and
// writes nothing. No error is retried here.
func markRetirement(ctx context.Context, q db.Queryer, req RetirementRequest) (RetirementRecord, error) {
	rec, inserted, err := queryRetirementRecord(ctx, q, retirementInsertPendingSQL,
		req.RetirementID, req.RepoID, req.ScopeID, req.ReasonCode,
		req.ReasonHash, req.ActorClass, req.ActorIDHash, req.IdempotencyKeyHash)
	if err != nil {
		return RetirementRecord{}, fmt.Errorf("retirement insert %s: %w", req.RepoID, err)
	}
	if inserted {
		return rec, nil
	}
	rec, keyHash, found, err := readOpenRetirementRow(ctx, q, req.RepoID)
	if err != nil {
		return RetirementRecord{}, err
	}
	if !found {
		return RetirementRecord{}, fmt.Errorf("retirement insert %s: %w", req.RepoID, ErrRetirementMarkUnresolved)
	}
	if keyHash != req.IdempotencyKeyHash {
		return RetirementRecord{}, fmt.Errorf("retirement insert %s: %w", req.RepoID, ErrRetirementAlreadyOpen)
	}
	// Same-key resume: a failed tombstone resets to pending so the runner
	// (or a re-POST) can drive it again (#10822 S1). The update runs on
	// every resume and matches only a failed row.
	reset, resetFound, err := queryRetirementRecord(ctx, q, retirementResetFailedSQL, rec.RetirementID)
	if err != nil {
		return RetirementRecord{}, fmt.Errorf("retirement reset failed %s: %w", req.RepoID, err)
	}
	if resetFound {
		return reset, nil
	}
	// Under READ COMMITTED, a concurrent same-key re-POST may have reset the
	// failed row between the open-row read and retirementResetFailedSQL (or
	// closed it); re-read so the loser never returns stale State="failed".
	if rec.State == RetirementStateFailed {
		refreshed, refreshedKey, refreshedFound, err := readOpenRetirementRow(ctx, q, req.RepoID)
		if err != nil {
			return RetirementRecord{}, err
		}
		if !refreshedFound {
			return RetirementRecord{}, fmt.Errorf("retirement insert %s: %w", req.RepoID, ErrRetirementMarkUnresolved)
		}
		if refreshedKey != req.IdempotencyKeyHash {
			return RetirementRecord{}, fmt.Errorf("retirement insert %s: %w", req.RepoID, ErrRetirementAlreadyOpen)
		}
		return refreshed, nil
	}
	return rec, nil
}

func readOpenRetirementRow(ctx context.Context, q db.Queryer, repoID string) (RetirementRecord, string, bool, error) {
	rows, err := q.QueryContext(ctx, retirementOpenRowSQL, repoID)
	if err != nil {
		return RetirementRecord{}, "", false, fmt.Errorf("retirement open row %s: %w", repoID, err)
	}
	found := rows.Next()
	var rec RetirementRecord
	var keyHash string
	var scanErr error
	if found {
		scanErr = rows.Scan(&rec.RetirementID, &rec.RepoID, &rec.ScopeID, &rec.State, &rec.Phase, &keyHash)
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if !found {
		if rowsErr != nil {
			return RetirementRecord{}, "", false, fmt.Errorf("retirement open row %s: %w", repoID, rowsErr)
		}
		return RetirementRecord{}, "", false, nil
	}
	if scanErr != nil {
		return RetirementRecord{}, "", false, fmt.Errorf("retirement open row scan: %w", scanErr)
	}
	if rowsErr != nil {
		return RetirementRecord{}, "", false, fmt.Errorf("retirement open row %s: %w", repoID, rowsErr)
	}
	return rec, keyHash, true, nil
}

// queryRetirementRecord runs a statement that returns at most one tombstone
// record and reports whether it returned one.
func queryRetirementRecord(ctx context.Context, q db.Queryer, query string, args ...any) (RetirementRecord, bool, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return RetirementRecord{}, false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return RetirementRecord{}, false, rows.Err()
	}
	var rec RetirementRecord
	if err := rows.Scan(&rec.RetirementID, &rec.RepoID, &rec.ScopeID, &rec.State, &rec.Phase); err != nil {
		return RetirementRecord{}, false, fmt.Errorf("scan: %w", err)
	}
	return rec, true, nil
}

// InsertPending opens a pending/fenced tombstone row for the request. A
// repeated or concurrent call with the same idempotency key returns the
// existing open row without opening a second one. A different key while a
// row is open fails with ErrRetirementAlreadyOpen; a conflict that leaves no
// open row fails with ErrRetirementMarkUnresolved.
func (s RetirementStore) InsertPending(ctx context.Context, req RetirementRequest) (RetirementRecord, error) {
	if strings.TrimSpace(req.RetirementID) == "" {
		return RetirementRecord{}, fmt.Errorf("retirement insert: empty retirement id")
	}
	if strings.TrimSpace(req.RepoID) == "" {
		return RetirementRecord{}, fmt.Errorf("retirement insert: empty repo id")
	}
	if strings.TrimSpace(req.ScopeID) == "" {
		return RetirementRecord{}, fmt.Errorf("retirement insert: empty scope id")
	}
	if strings.TrimSpace(req.IdempotencyKeyHash) == "" {
		return RetirementRecord{}, fmt.Errorf("retirement insert: empty idempotency key")
	}
	if req.ReasonCode != RetirementReasonOperatorRetired {
		return RetirementRecord{}, fmt.Errorf("retirement insert: reason %q is not operator-driven", req.ReasonCode)
	}
	return markRetirement(ctx, s.database, req)
}

// GetOpen returns the repository's open tombstone row, or nil when none is
// open. The predicate matches the partial open-row index exactly.
func (s RetirementStore) GetOpen(ctx context.Context, repoID string) (*RetirementRecord, error) {
	const lookup = `SELECT ` + retirementRecordColumns + ` FROM repository_retirements
		WHERE repo_id = $1 AND readmitted_at IS NULL LIMIT 1`
	rows, err := s.database.QueryContext(ctx, lookup, repoID)
	if err != nil {
		return nil, fmt.Errorf("retirement lookup: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var rec RetirementRecord
	if err := rows.Scan(&rec.RetirementID, &rec.RepoID, &rec.ScopeID, &rec.State, &rec.Phase); err != nil {
		return nil, fmt.Errorf("retirement lookup scan: %w", err)
	}
	return &rec, nil
}

// stampRetirementReadmitted stamps readmitted_at on a complete tombstone
// row, re-admitting the repository as a fresh first generation (#7766). It
// reports whether this call won the stamp: two concurrent re-admitting
// commits serialize on the row and only one stamps it. The caller issues it
// inside the admitting commit transaction, so a rollback undoes both.
func stampRetirementReadmitted(ctx context.Context, database db.ExecQueryer, retirementID string, now time.Time) (bool, error) {
	const stamp = `UPDATE repository_retirements SET readmitted_at = $2, updated_at = $2
		WHERE retirement_id = $1 AND readmitted_at IS NULL AND state = 'complete'`
	result, err := database.ExecContext(ctx, stamp, retirementID, now.UTC())
	if err != nil {
		return false, fmt.Errorf("stamp retirement readmission: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("stamp retirement readmission rows: %w", err)
	}
	return affected == 1, nil
}

// Preview returns the dry-run counts for the repository and scopes. It writes
// nothing and is the arbiter-review input before the irreversible act (#7766).
// It resolves the repository's own scope set with the predicate the purge locks,
// so the counts cover the derived scope and any scope the caller did not know of;
// scopeIDs only adds to that set (#10054). The three scope and derived counts
// compare directly with the purge ledger.
func (s RetirementStore) Preview(ctx context.Context, repoID string, scopeIDs []string) (RetirementPreview, error) {
	// scope_set stays one row per scope: ANY over a subquery compares each
	// output row, so an array_agg'd ids column would demand text = text[]
	// (42883). Postgres materializes the multiply-referenced CTE once.
	const preview = `WITH scope_set AS (
			SELECT s.scope_id FROM ingestion_scopes AS s
			WHERE ` + retirementScopesOfRepoSQL + ` OR s.scope_id = ANY($2)
		)
		SELECT
		(SELECT count(*) FROM scope_generations WHERE scope_id IN (SELECT scope_id FROM scope_set)),
		(SELECT count(*) FROM fact_work_items WHERE scope_id IN (SELECT scope_id FROM scope_set)),
		(SELECT count(*) FROM content_files WHERE repo_id = $1),
		(SELECT count(*) FROM shared_projection_intents WHERE repository_id = $1 OR scope_id IN (SELECT scope_id FROM scope_set)),
		(SELECT count(*) FROM shared_projection_unroutable_intents WHERE repository_id = $1 OR scope_id IN (SELECT scope_id FROM scope_set)),
		(SELECT count(*) FROM collector_generation_dead_letters WHERE scope_id IN (SELECT scope_id FROM scope_set)),
		(SELECT count(*) FROM scope_set),
		(SELECT count(*) FROM ingestion_scopes WHERE scope_id = '` + goReachabilityScopePrefix + `' || $1::text),
		(SELECT count(*) FROM fact_records WHERE scope_id = '` + goReachabilityScopePrefix + `' || $1::text)`
	if scopeIDs == nil {
		scopeIDs = []string{}
	}
	rows, err := s.database.QueryContext(ctx, preview, repoID, scopeIDs)
	if err != nil {
		return RetirementPreview{}, fmt.Errorf("retirement preview: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return RetirementPreview{}, fmt.Errorf("retirement preview: %w", err)
		}
		return RetirementPreview{}, fmt.Errorf("retirement preview: no row returned")
	}
	var counts RetirementPreview
	if err := rows.Scan(&counts.Generations, &counts.FactWorkItems, &counts.ContentFiles, &counts.SharedIntents,
		&counts.UnroutableIntents, &counts.DeadLetters, &counts.Scopes, &counts.DerivedScopes, &counts.DerivedFacts); err != nil {
		return RetirementPreview{}, fmt.Errorf("retirement preview scan: %w", err)
	}
	return counts, nil
}
