// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/metric"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Bounded narrowed wait keys (#11297).
//
// reducer_waiting_items_pkey is a btree over (work_item_id, waits_for_kind,
// waits_for_key). Postgres refuses an index row above roughly 2704 bytes
// (SQLSTATE 54000), and the narrowed corpus key carried the whole verdict-time
// blocking scope set: a fleet with a few hundred holding scopes rendered a key
// of tens of kilobytes, the park INSERT failed inside WorkSink.Fail, and the
// batch worker reads a broken Fail as fatal.
const (
	// WaitingIndexRowBudgetBytes caps the whole index row a narrowed wait may
	// build: the work_item_id, the waits_for_kind, and the rendered key. The
	// work_item_id is unbounded text, so it counts against the cap rather than
	// being assumed small. The cap counts JSON text length; Postgres stores the
	// key as JSONB, which costs one more byte per array element than the text,
	// and the index tuple adds its own headers. The measured worst case (a
	// set of 2-character ids, which maximizes elements per byte) is a
	// 2328-byte index row for a 2000-byte counted row, so the real headroom
	// under the 2704-byte btree limit is 376 bytes, not the 704 the
	// arithmetic gap suggests.
	WaitingIndexRowBudgetBytes = 2000
	// narrowedWaitingKeyOverheadBytes is the slack reserved for the key's field
	// names, brackets, and separators that the set budgets do not count.
	narrowedWaitingKeyOverheadBytes = 64
	// NarrowedWaitingBlockingBudgetBytes bounds the JSON bytes the blocking
	// scope set may add to a narrowed wait key.
	NarrowedWaitingBlockingBudgetBytes = 1200
	// narrowedWaitingRepoBudgetBytes bounds the JSON bytes the read-set
	// repository ids may add. No reader matches on them; they only name the
	// read set.
	narrowedWaitingRepoBudgetBytes = 400
)

// Reasons on eshu_dp_reducer_waiting_key_bounded_total (closed set).
const (
	// waitingKeyBoundedReasonCut: the wait parked with its blocking or read
	// set cut to a sorted prefix.
	waitingKeyBoundedReasonCut = "cut"
	// waitingKeyBoundedReasonUnrepresentable: not even one blocking id fits the
	// index-row budget, so nothing parked and the queue's timer path retries.
	waitingKeyBoundedReasonUnrepresentable = "unrepresentable"
	// waitingKeyBoundedReasonIndexRowRejected: Postgres still rejected the park
	// INSERT with SQLSTATE 54000; Fail logged it and returned nil.
	waitingKeyBoundedReasonIndexRowRejected = "index_row_rejected"
)

// postgresProgramLimitExceeded is the SQLSTATE of a btree row over the index
// size limit ("index row size N exceeds btree version 4 maximum 2704").
const postgresProgramLimitExceeded = "54000"

// narrowedWaitKey is the result of rendering one narrowed corpus waits_for key.
type narrowedWaitKey struct {
	// Key is the waits_for_key JSON; empty when Unrepresentable.
	Key string
	// Cut reports that the blocking or read set was cut to a sorted prefix.
	Cut bool
	// Unrepresentable reports that the cause carries a blocking set but not
	// even its first id fits the index-row budget. The caller must park
	// nothing: the coarse {scope_id, generation_id} key is already satisfied
	// when a narrowed deferral is built (the own generation passed its gate),
	// so a coarse park would reopen the waiter in a tight loop while the
	// fence stays closed. The queue row is already retrying on the 10-minute
	// backstop.
	Unrepresentable bool
}

// BoundWaitingScopeIDs keeps the leading elements of a normalized (sorted,
// deduplicated) id set whose JSON rendering fits budget bytes. It returns the
// kept prefix, the bytes it uses, and whether anything was cut. The kept set
// is a deterministic sorted prefix, so equal inputs render equal keys and a
// repeated Fail stays idempotent.
//
// A bounded blocking set is a sound wake hint because the prefix is drawn only
// from scopes that hold the fence at verdict time:
//   - the waiter cannot proceed while any prefix member holds, so a wake for a
//     scope outside the prefix would only cost a re-deferral and is never
//     needed;
//   - every re-park draws a fresh prefix from the current holders, so the
//     park-time satisfaction check is false and the wait does not spin;
//   - a prefix that clears without an activation is caught by the audit and
//     the 10-minute backstop, exactly as with the full key;
//   - wakes per waiter are a subset of the full-key wakes, never more.
func BoundWaitingScopeIDs(sorted []string, budget int) (kept []string, used int, truncated bool) {
	for i, id := range sorted {
		raw, err := json.Marshal(id)
		if err != nil {
			return sorted[:i], used, true
		}
		next := used + len(raw) + 1 // the element and its separating comma
		if next > budget {
			return sorted[:i], used, true
		}
		used = next
	}
	return sorted, used, false
}

// NarrowedWaitingKey renders the narrowed corpus waits_for key for one parked
// intent: the waiter's own scope and generation plus the verdict-time blocking
// scope set and read set the activation wake matches on, both cut to a sorted
// prefix so the whole index row (work_item_id and kind included) stays under
// WaitingIndexRowBudgetBytes. ok is false when the inputs carry no narrowing
// (empty scope, generation, or blocking set); a blocking set that cannot be
// represented reports Unrepresentable instead.
func NarrowedWaitingKey(scopeID, generationID, workItemID string, blockingScopeIDs, repoIDs []string) (narrowedWaitKey, bool) {
	scope := strings.TrimSpace(scopeID)
	gen := strings.TrimSpace(generationID)
	if scope == "" || gen == "" {
		return narrowedWaitKey{}, false
	}
	allBlocking := normalizeWaitingScopeIDs(blockingScopeIDs)
	if len(allBlocking) == 0 {
		return narrowedWaitKey{}, false
	}
	base, err := json.Marshal(WaitingKey{ScopeID: scope, GenerationID: gen})
	if err != nil {
		return narrowedWaitKey{Unrepresentable: true}, true
	}
	room := WaitingIndexRowBudgetBytes - len(workItemID) -
		len(WaitingKindRelationshipGenerationActive) - len(base) - narrowedWaitingKeyOverheadBytes
	blocking, blockingUsed, blockingCut := BoundWaitingScopeIDs(allBlocking, min(NarrowedWaitingBlockingBudgetBytes, room))
	if len(blocking) == 0 {
		return narrowedWaitKey{Unrepresentable: true}, true
	}
	repos, _, reposCut := BoundWaitingScopeIDs(normalizeWaitingScopeIDs(repoIDs),
		max(0, min(narrowedWaitingRepoBudgetBytes, room-blockingUsed)))
	raw, err := json.Marshal(WaitingKey{
		ScopeID: scope, GenerationID: gen, BlockingScopeIDs: blocking, RepoIDs: repos,
	})
	if err != nil {
		return narrowedWaitKey{Unrepresentable: true}, true
	}
	return narrowedWaitKey{Key: string(raw), Cut: blockingCut || reposCut}, true
}

// recordWaitingKeyBounded counts one bounded narrowed wait on
// eshu_dp_reducer_waiting_key_bounded_total with a closed reason.
func recordWaitingKeyBounded(ctx context.Context, instruments *telemetry.Instruments, reason string) {
	if instruments == nil || instruments.ReducerWaitingKeyBounded == nil {
		return
	}
	instruments.ReducerWaitingKeyBounded.Add(ctx, 1, metric.WithAttributes(telemetry.AttrReason(reason)))
}

// waitingIndexRowRejectedError is a park INSERT that Postgres rejected with
// SQLSTATE 54000: the row is too large for the primary-key btree. It is
// deterministic for that key, so retrying the INSERT cannot help; Fail logs,
// counts, and leaves the queue row on its backstop instead of ending the
// process.
type waitingIndexRowRejectedError struct {
	workItemID string
	kind       string
	keyBytes   int
	err        error
}

func (e *waitingIndexRowRejectedError) Error() string {
	return fmt.Sprintf("park waiting reducer work: index row rejected (kind %s, work_item_id %d bytes, key %d bytes): %v",
		e.kind, len(e.workItemID), e.keyBytes, e.err)
}

func (e *waitingIndexRowRejectedError) Unwrap() error { return e.err }

// classifyWaitingInsertError wraps a park INSERT error: only SQLSTATE 54000
// becomes a *waitingIndexRowRejectedError; every other error keeps the
// existing wrapping and reaches the caller unchanged.
func classifyWaitingInsertError(err error, workItemID, kind, keyJSON string) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == postgresProgramLimitExceeded {
		return &waitingIndexRowRejectedError{workItemID: workItemID, kind: kind, keyBytes: len(keyJSON), err: err}
	}
	return fmt.Errorf("park waiting reducer work: %w", err)
}

// logWaitingIndexRowRejected records a park the btree rejected: an ERROR an
// operator can alert on, with the work item, wait kind, and key size, plus the
// closed-reason counter. Log fields are identifiers and sizes only.
func (q ReducerQueue) logWaitingIndexRowRejected(ctx context.Context, intent reducercontract.Intent, rejected *waitingIndexRowRejectedError) {
	recordWaitingKeyBounded(ctx, q.Instruments, waitingKeyBoundedReasonIndexRowRejected)
	logger := q.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.ErrorContext(ctx, "reducer waiting park rejected as an oversized index row; the queue backstop retries the item",
		slog.String("intent_id", intent.IntentID),
		slog.String("waits_for_kind", rejected.kind),
		slog.Int("key_bytes", rejected.keyBytes),
		slog.Int("work_item_id_bytes", len(rejected.workItemID)),
		telemetry.FailureClassAttr("waiting_index_row_rejected"),
		slog.String("error", rejected.err.Error()),
	)
}

// Phases on eshu_dp_reducer_waiting_park_deadlock_retries_total (closed set).
const (
	// parkDeadlockPhaseTransaction: the park transaction aborted with 40P01
	// and re-runs whole.
	parkDeadlockPhaseTransaction = "park_transaction"
	// parkDeadlockPhaseRecheck: the post-commit satisfaction re-check aborted
	// with 40P01 and re-runs alone; the committed park does not re-run.
	parkDeadlockPhaseRecheck = "recheck"
)

// isParkDeadlock reports whether err is a Postgres deadlock (SQLSTATE
// 40P01) under the shared claim classifier (#12143). Only 40P01 retries: a
// serialization failure (40001) or any other park error keeps its existing
// handling.
func isParkDeadlock(err error) bool {
	return pgshared.ClaimConflictClass(err) == "deadlock"
}

// recordParkDeadlockRetry counts one park 40P01 retry on
// eshu_dp_reducer_waiting_park_deadlock_retries_total{phase,
// failure_class=deadlock} and logs a WARN an operator can join to the
// Postgres deadlock report by intent and attempt.
func (q ReducerQueue) recordParkDeadlockRetry(ctx context.Context, phase string, attempt int, intent reducercontract.Intent, err error) {
	if q.Instruments != nil && q.Instruments.ReducerWaitingParkDeadlockRetries != nil {
		q.Instruments.ReducerWaitingParkDeadlockRetries.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrPhase(phase),
			telemetry.AttrFailureClass("deadlock"),
		))
	}
	logger := q.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.WarnContext(ctx, "reducer waiting park deadlock; retrying park",
		slog.String(telemetry.MetricDimensionPhase, phase),
		slog.Int("attempt", attempt),
		slog.Int("max_attempts", reducerClaimConflictAttempts),
		slog.String("intent_id", intent.IntentID),
		slog.String(telemetry.LogKeyFailureClass, "deadlock"),
		slog.String("error", err.Error()),
	)
}

// RetryWithAtomicPark commits the lease-fenced retry UPDATE and the wait-row
// INSERT(s) in one transaction (#12617), then runs the satisfaction re-check
// on the pool after commit (#11228). A multi-row producer park is
// all-or-none in this transaction; the pre-#12617 path committed each
// producer row separately (#11000).
//
// Lock order: the retry UPDATE runs FIRST, so this transaction takes the
// fact_work_items row lock (X) before any reducer_waiting_items row (W). W is
// locked only on a re-park: InsertWaitingItemQuery's ON CONFLICT DO UPDATE
// row-locks the row an earlier park committed, while a first park inserts a
// row no waker can see. Activation is the waker that holds X before W:
// RelationshipStore.lockAndWake runs lockInflightOwnGateConsumersSQL
// (claimed/running X, FOR UPDATE) and then WakeWaitingByKey. With the INSERT
// first, a re-park racing the activation of its own generation can cycle
// (W -> X against X -> W, SQLSTATE 40P01);
// TestReducerQueueFailParkActivationLockOrderLive drives that interleaving.
//
// The wake statements (ReopenWaitingRowsQuery,
// WakeNarrowedCorpusWaitsForScopeQuery, WakeProducerTerminalCrossScopeQuery,
// WakeWinnersWatermarkQuery) lock W in their due CTE, as far as the join
// fetches it, and UPDATE X only `WHERE work.stage = 'reducer' AND work.status
// = 'retrying'`. A statement whose snapshot follows X's claim sees 'claimed'
// and never waits on X. The audit's batch SELECT drops its SKIP LOCKED locks
// when it ends; it reopens through ReopenWaitingRowsQuery, and its reconcile
// (reconcileWaitingRow, #12621) locks W only, with SKIP LOCKED, and re-reads X
// without a lock, so it never waits and joins no cycle.
//
// The order does not cover a wake statement that took its snapshot while X
// was still 'retrying' and reaches X after a claim and this UPDATE: it waits
// on X while it may hold W, and Postgres aborts one side with 40P01. That
// needs a claim and a handler run inside one wake statement. When this side
// loses, the abort is transient: RetryWithAtomicPark retries a 40P01 a
// bounded number of times (the shared claim bound, reducerClaimConflictAttempts,
// with the claim jittered backoff, #12143). A park-transaction abort re-runs
// the whole transaction; an abort in the post-commit re-check re-runs only
// that re-check. Each retry counts
// eshu_dp_reducer_waiting_park_deadlock_retries_total{phase} and logs a WARN
// with the attempt and phase; recordRetryOutcome still fires exactly once,
// after the commit that sticks.
//
// A zero-row retry UPDATE (claim lost) returns ErrReducerClaimRejected before
// any INSERT, so no orphan wait row can survive. Wait keys insert in sorted
// plan order.
func (q ReducerQueue) RetryWithAtomicPark(
	ctx context.Context,
	intent reducercontract.Intent,
	entry WaitingDeferral,
	plan WaitingParkPlan,
	query string,
	args []any,
	requeueReason telemetry.RequeueReason,
	retryFailureClass string,
	now time.Time,
) error {
	beginner, ok := q.database.(db.Beginner)
	if !ok {
		return errors.New("reducer queue database must support Begin to park waiting work")
	}
	// Bounded 40P01 retry (#12617 R1): the shared claim bound and jittered
	// backoff (#12143). A deadlocked attempt rolled back whole, so re-running
	// the transaction is idempotent; recordRetryOutcome fires inside
	// parkTransactionOnce, only after the commit that sticks.
	var parked bool
	for attempt := 1; ; attempt++ {
		var err error
		parked, err = q.parkTransactionOnce(ctx, beginner, intent, entry, plan, query, args, requeueReason, retryFailureClass, now)
		if err == nil {
			break
		}
		if !isParkDeadlock(err) {
			return err
		}
		if attempt >= reducerClaimConflictAttempts {
			return fmt.Errorf("fail reducer work: park deadlock after %d attempts: %w", attempt, err)
		}
		q.recordParkDeadlockRetry(ctx, parkDeadlockPhaseTransaction, attempt, intent, err)
		if waitErr := pgshared.SleepContext(ctx, q.claimConflictDelay(attempt)); waitErr != nil {
			return fmt.Errorf("fail reducer work: %w", waitErr)
		}
	}
	if !parked {
		// The 54000 fallback committed the retry without a wait row, so
		// there is no parked key to re-check.
		return nil
	}
	for _, keyJSON := range plan.Keys {
		if err := q.recheckParkedWaitingKeyWithDeadlockRetry(ctx, intent, entry, keyJSON, now); err != nil {
			return err
		}
	}
	return nil
}

// parkTransactionOnce runs one attempt of the park transaction: the
// lease-fenced retry UPDATE, the wait-row INSERT(s), and COMMIT. parked is
// meaningful only when err is nil, and is then false only on the 54000
// fallback, which commits the retry without a wait row and so has no key for
// the caller to re-check.
func (q ReducerQueue) parkTransactionOnce(
	ctx context.Context,
	beginner db.Beginner,
	intent reducercontract.Intent,
	entry WaitingDeferral,
	plan WaitingParkPlan,
	query string,
	args []any,
	requeueReason telemetry.RequeueReason,
	retryFailureClass string,
	now time.Time,
) (parked bool, err error) {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("fail reducer work: begin: %w", err)
	}
	txDone := false
	defer func() {
		if !txDone {
			_ = tx.Rollback()
		}
	}()

	matched, err := QueryTerminalMatchCount(ctx, tx, "fail reducer work", query, args...)
	if err != nil {
		return false, err
	}
	if matched != 1 {
		// Claim lost: return before any wait-row INSERT so the deferred
		// rollback never has an orphan wait row to drop.
		return false, ErrReducerClaimRejected
	}
	for _, keyJSON := range plan.Keys {
		if err := insertWaitingItem(ctx, tx, intent, entry, keyJSON, now); err != nil {
			var rejected *waitingIndexRowRejectedError
			if errors.As(err, &rejected) {
				// #11297/#12617: SQLSTATE 54000 aborts this Postgres
				// transaction (25P02), so roll it back (undoing the retry
				// UPDATE above) before committing the retry UPDATE without
				// a wait row; the 10-minute backstop bounds the wait
				// without crash-looping.
				txDone = true
				_ = tx.Rollback()
				return false, q.retryWithoutWaitOnIndexRowRejected(ctx, intent, query, args, requeueReason, retryFailureClass, rejected, plan.Cut)
			}
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("fail reducer work: commit: %w", err)
	}
	txDone = true

	q.recordRetryOutcome(ctx, requeueReason, retryFailureClass, matched)
	if plan.Cut {
		recordWaitingKeyBounded(ctx, q.Instruments, waitingKeyBoundedReasonCut)
	}
	return true, nil
}

// recheckParkedWaitingKeyWithDeadlockRetry runs one key's post-commit
// satisfaction re-check, retrying a 40P01 abort under the same shared bound
// and jittered backoff as the park transaction. Only the re-check re-runs:
// the park already committed and its outcome was already recorded. The
// re-check is idempotent (a satisfaction read plus a wake that matches only
// still-parked rows), so a retry after a partial wake is safe.
func (q ReducerQueue) recheckParkedWaitingKeyWithDeadlockRetry(
	ctx context.Context,
	intent reducercontract.Intent,
	entry WaitingDeferral,
	keyJSON string,
	now time.Time,
) error {
	for attempt := 1; ; attempt++ {
		err := RecheckParkedWaitingKey(ctx, q.database, q.Instruments, intent, entry, keyJSON, now)
		if err == nil {
			return nil
		}
		if !isParkDeadlock(err) {
			return fmt.Errorf("park waiting reducer work: %w", err)
		}
		if attempt >= reducerClaimConflictAttempts {
			return fmt.Errorf("park waiting reducer work: recheck deadlock after %d attempts: %w", attempt, err)
		}
		q.recordParkDeadlockRetry(ctx, parkDeadlockPhaseRecheck, attempt, intent, err)
		if waitErr := pgshared.SleepContext(ctx, q.claimConflictDelay(attempt)); waitErr != nil {
			return fmt.Errorf("park waiting reducer work: %w", waitErr)
		}
	}
}

func (q ReducerQueue) retryWithoutWaitOnIndexRowRejected(
	ctx context.Context,
	intent reducercontract.Intent,
	query string,
	args []any,
	requeueReason telemetry.RequeueReason,
	retryFailureClass string,
	rejected *waitingIndexRowRejectedError,
	cut bool,
) error {
	matched, err := QueryTerminalMatchCount(ctx, q.database, "fail reducer work", query, args...)
	if err != nil {
		return err
	}
	if matched != 1 {
		return ErrReducerClaimRejected
	}
	q.recordRetryOutcome(ctx, requeueReason, retryFailureClass, matched)
	// The rejected key was still cut to fit the index-row budget before
	// Postgres refused it, so the cut counts on this branch too; otherwise
	// the cut series under-reports exactly the keys that overflow.
	if cut {
		recordWaitingKeyBounded(ctx, q.Instruments, waitingKeyBoundedReasonCut)
	}
	q.logWaitingIndexRowRejected(ctx, intent, rejected)
	return nil
}
