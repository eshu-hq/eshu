// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// GetResolvedRelationshipsForRepos returns active resolved relationships that
// touch any candidate repository as either source or target.
func (s *RelationshipStore) GetResolvedRelationshipsForRepos(
	ctx context.Context,
	repoIDs []string,
) ([]relationships.ResolvedRelationship, error) {
	repoIDs = uniqueNonEmptyStrings(repoIDs)
	if len(repoIDs) == 0 {
		return nil, nil
	}

	placeholderList, args := repoIDPlaceholders(repoIDs)
	sqlRows, err := s.database.QueryContext(ctx, fmt.Sprintf(listResolvedByReposSQL, placeholderList, placeholderList), args...)
	if err != nil {
		return nil, fmt.Errorf("list resolved by repos: %w", err)
	}
	defer func() { _ = sqlRows.Close() }()

	return scanResolvedRelationshipRows(sqlRows, "by repos")
}

// errCorpusFencedResolvedNoRows reports a fused fence-and-read result with no
// row at all. The LEFT JOIN from the single-row fence CTE always yields one,
// so this means the backend violated the query shape; it fails the read
// rather than inventing a verdict.
var errCorpusFencedResolvedNoRows = errors.New(
	"list resolved by repos with corpus fence: no rows returned",
)

// GetResolvedRelationshipsForReposWithCorpusFence returns the active resolved
// relationships touching any candidate repository together with the
// corpus-completeness fence verdict, both from ONE statement snapshot
// (#6740), so a foreign scope that retires and re-activates its generation
// mid-pass can never pair a passing verdict with a partial row set. When
// complete is false the rows are nil and must not be consumed. An empty
// repository set still evaluates the fence (there is no read to couple it
// to). A query error fails safe: the caller receives the error, never a
// verdict.
func (s *RelationshipStore) GetResolvedRelationshipsForReposWithCorpusFence(
	ctx context.Context,
	repoIDs []string,
) ([]relationships.ResolvedRelationship, bool, error) {
	repoIDs = uniqueNonEmptyStrings(repoIDs)
	if len(repoIDs) == 0 {
		complete, err := s.AreActiveScopeRelationshipGenerationsComplete(ctx)
		if err != nil {
			return nil, false, err
		}
		return nil, complete, nil
	}

	placeholderList, args := repoIDPlaceholders(repoIDs)
	sqlRows, err := s.database.QueryContext(
		ctx, fmt.Sprintf(listResolvedByReposWithCorpusFenceSQL, placeholderList, placeholderList), args...,
	)
	if err != nil {
		return nil, false, fmt.Errorf("list resolved by repos with corpus fence: %w", err)
	}
	defer func() { _ = sqlRows.Close() }()

	return scanCorpusFencedResolvedRows(sqlRows)
}

// scanCorpusFencedResolvedRows reads the fused fence-and-read result: every
// row carries the same fence verdict (one materialized CTE row), and rows with
// a NULL relationship_type are the LEFT JOIN filler for an incomplete corpus
// or an empty match. No row at all is impossible from the LEFT JOIN shape and
// is reported as an error rather than read as a verdict.
func scanCorpusFencedResolvedRows(rows db.Rows) ([]relationships.ResolvedRelationship, bool, error) {
	return scanCorpusFencedResolvedRowsInto(rows, nil)
}

// scanCorpusFencedResolvedRowsInto is scanCorpusFencedResolvedRows for a
// result that may carry one more column after the verdict: the #8283 input
// fingerprint, scanned into fingerprint when it is non-nil.
func scanCorpusFencedResolvedRowsInto(
	rows db.Rows, fingerprint *string,
) ([]relationships.ResolvedRelationship, bool, error) {
	var result []relationships.ResolvedRelationship
	sawRow := false
	complete := false
	for rows.Next() {
		var rowComplete bool
		var sourceRepoID, targetRepoID, sourceEntityID, targetEntityID, relType sql.NullString
		var r relationships.ResolvedRelationship
		var resSrc string
		var detailsBytes []byte
		dest := []any{&rowComplete}
		if fingerprint != nil {
			dest = append(dest, fingerprint)
		}
		if err := rows.Scan(append(dest,
			&sourceRepoID,
			&targetRepoID,
			&sourceEntityID,
			&targetEntityID,
			&relType,
			&r.Confidence,
			&r.EvidenceCount,
			&r.Rationale,
			&resSrc,
			&detailsBytes,
		)...); err != nil {
			return nil, false, fmt.Errorf("scan resolved by repos with corpus fence: %w", err)
		}
		sawRow = true
		complete = rowComplete
		if !rowComplete || !relType.Valid {
			continue
		}
		r.SourceRepoID = nullableString(sourceRepoID)
		r.TargetRepoID = nullableString(targetRepoID)
		r.SourceEntityID = nullableString(sourceEntityID)
		r.TargetEntityID = nullableString(targetEntityID)
		r.RelationshipType = relationships.RelationshipType(relType.String)
		r.ResolutionSource = relationships.ResolutionSource(resSrc)
		if len(detailsBytes) > 0 {
			if err := json.Unmarshal(detailsBytes, &r.Details); err != nil {
				return nil, false, fmt.Errorf("unmarshal resolved by repos with corpus fence details: %w", err)
			}
		}
		result = append(result, r)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate resolved by repos with corpus fence: %w", err)
	}
	if !sawRow {
		return nil, false, errCorpusFencedResolvedNoRows
	}
	if !complete {
		return nil, false, nil
	}
	return result, true, nil
}

// repoIDPlaceholders renders the positional placeholder list and bind
// arguments shared by the by-repos reads, which repeat the list for the
// source and target predicates.
func repoIDPlaceholders(repoIDs []string) (string, []any) {
	placeholders := make([]string, len(repoIDs))
	args := make([]any, len(repoIDs))
	for i, repoID := range repoIDs {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		args[i] = repoID
	}
	return strings.Join(placeholders, ", "), args
}

func scanResolvedRelationshipRows(rows db.Rows, label string) ([]relationships.ResolvedRelationship, error) {
	var result []relationships.ResolvedRelationship
	for rows.Next() {
		var r relationships.ResolvedRelationship
		var sourceRepoID sql.NullString
		var targetRepoID sql.NullString
		var sourceEntityID sql.NullString
		var targetEntityID sql.NullString
		var relType, resSrc string
		var detailsBytes []byte
		if err := rows.Scan(
			&sourceRepoID,
			&targetRepoID,
			&sourceEntityID,
			&targetEntityID,
			&relType,
			&r.Confidence,
			&r.EvidenceCount,
			&r.Rationale,
			&resSrc,
			&detailsBytes,
		); err != nil {
			return nil, fmt.Errorf("scan resolved %s: %w", label, err)
		}
		r.SourceRepoID = nullableString(sourceRepoID)
		r.TargetRepoID = nullableString(targetRepoID)
		r.SourceEntityID = nullableString(sourceEntityID)
		r.TargetEntityID = nullableString(targetEntityID)
		r.RelationshipType = relationships.RelationshipType(relType)
		r.ResolutionSource = relationships.ResolutionSource(resSrc)
		if len(detailsBytes) > 0 {
			if err := json.Unmarshal(detailsBytes, &r.Details); err != nil {
				return nil, fmt.Errorf("unmarshal resolved %s details: %w", label, err)
			}
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

func uniqueNonEmptyStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

// ActivateResolutionGenerationForClaim activates a relationship generation
// only while the exact reducer claim that produced it remains live. Locking the
// queue row in the same statement serializes publication against recovery's
// deletion; matching last_attempt_at rejects an older execution after reclaim.
func (s *RelationshipStore) ActivateResolutionGenerationForClaim(
	ctx context.Context,
	generationID string,
	scopeID string,
	workItemID string,
	claimedAt time.Time,
) error {
	now := time.Now().UTC()
	affected, err := s.activateWithConsumerWake(ctx, activateResolutionGenerationForClaimSQL,
		[]any{generationID, scopeID, now, now, workItemID, claimedAt.UTC()},
		scopeID, generationID, now)
	if err != nil {
		return fmt.Errorf("activate resolution generation for reducer claim: %w", err)
	}
	if affected == 0 {
		return reducercontract.ErrExecutionClaimRejected
	}
	return nil
}

// defaultActivationWakeLockTimeout bounds how long the activation transaction
// waits on an in-flight consumer row lock (#7597), like the projector Ack's
// lock_timeout (#6738). A 55P03 fails the activation retryably; the
// deployment_mapping item re-runs and activation is idempotent.
const defaultActivationWakeLockTimeout = 2 * time.Second

const activationWakeSetClause = pgshared.ActivationWakeSetClause

// lockInflightOwnGateConsumersSQL waits for, then holds, every in-flight
// own-gate consumer row of the activated scope generation (#7597), in the
// byte order (COLLATE "C") every multi-row reducer locker uses, the batch ack
// included, so the two cannot form a lock cycle. A consumer
// whose final counted Fail is committing finishes first, so the wake
// statement that follows (a fresh snapshot) sees it dead-lettered; a Fail that
// starts later waits for this transaction and then sees the active generation
// through its own post-dead-letter wake (wakeAfterProducerTerminalDeadLetter).
// It is the only statement here that waits on a consumer row. Zero rows in
// the common case: no own-gate consumer is claimed or running.
// LockInflightOwnGateConsumersSQL is the consumer-row lock query exported for
// lock-order proofs outside the package.
var LockInflightOwnGateConsumersSQL = lockInflightOwnGateConsumersSQL

var lockInflightOwnGateConsumersSQL = `
SELECT work_item_id
FROM fact_work_items
WHERE scope_id = $1
  AND generation_id = $2
  AND stage = 'reducer'
  AND status IN ('claimed', 'running')
  AND domain IN (` + pgshared.SQLStringList(pgshared.OwnGateConsumerDomainStrings()) + `)
ORDER BY work_item_id COLLATE "C"
FOR UPDATE
`

var wakeProducerTerminalConsumersSQL = pgshared.WakeProducerTerminalConsumersSQL

// ActivationWakeContentionError reports an activation transaction that hit
// lock_timeout (55P03) or a deadlock (40P01) and rolled back (#7597). It is
// Retryable with no class, so the deployment_mapping item re-runs on its
// ordinary counted budget; activation is idempotent.
type ActivationWakeContentionError struct {
	err error
}

// Error names the contention.
func (e ActivationWakeContentionError) Error() string {
	return fmt.Sprintf("activate relationship generation: lock contention, retrying: %v", e.err)
}

// Unwrap exposes the driver error.
func (e ActivationWakeContentionError) Unwrap() error { return e.err }

// Retryable opts the rolled-back activation into the counted retry path.
func (ActivationWakeContentionError) Retryable() bool { return true }

// activateWithConsumerWake runs one relationship_generations activation
// statement and the #7597 consumer wake in one transaction: the #11256
// rendezvous lock, then activation, then SET LOCAL lock_timeout, then
// lockInflightOwnGateConsumersSQL, then wakeProducerTerminalConsumersSQL. Lock
// order: advisory exclusive lock on this scope (reducerqueue.ActivationRendezvousKey, taken
// before any row lock, so a parking wait can order itself against this
// transaction) -> claimant work row (claim variant) -> relationship_generations
// -> in-flight consumer rows (ordered by work_item_id) -> dead-lettered
// consumer rows (SKIP LOCKED). A same-scope activation waits on the advisory
// lock with no timeout (it waited on the generation rows the same way); a
// parking wait holds the shared lock for at most one statement. It returns the
// activation statement's affected rows; zero rolls back with no wake.
// TestEveryRelationshipActivationWakesConsumers enumerates the module source
// so no activation statement can run outside this function.
func (s *RelationshipStore) activateWithConsumerWake(
	ctx context.Context,
	activationSQL string,
	args []any,
	scopeID, generationID string,
	now time.Time,
) (int64, error) {
	beginner, ok := s.database.(db.Beginner)
	if !ok {
		return 0, errors.New("relationship store database must support Begin to activate a generation")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin activation: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	// #11256: the rendezvous lock comes first, before any row lock, so it
	// cannot join a lock cycle. A narrowed wait parking while this
	// transaction is open waits for its commit instead of missing it.
	if _, err := tx.ExecContext(ctx, reducerqueue.ActivationRendezvousLockSQL, reducerqueue.ActivationRendezvousKey(scopeID)); err != nil {
		return 0, classifyActivationError(err)
	}
	result, err := tx.ExecContext(ctx, activationSQL, args...)
	if err != nil {
		return 0, classifyActivationError(err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("activation rows affected: %w", err)
	}
	if affected == 0 {
		return 0, nil
	}
	timeout := s.activationLockTimeout
	if timeout <= 0 {
		timeout = defaultActivationWakeLockTimeout
	}
	if _, err := tx.ExecContext(ctx, "SELECT set_config('lock_timeout', $1, true)",
		fmt.Sprintf("%dms", timeout.Milliseconds())); err != nil {
		return 0, fmt.Errorf("activation wake: set lock timeout: %w", err)
	}
	// #11624: the waiting-wake requeue count waits for the commit below.
	wakeCtx, deferredRequeues := pgshared.DeferWakeRequeues(ctx)
	woken, err := s.lockAndWake(wakeCtx, tx, scopeID, generationID, now)
	if err != nil {
		pgshared.RecordOwnGateWake(ctx, s.instruments, telemetry.OwnGateWakeSiteActivation, telemetry.OwnGateWakeOutcomeError)
		return 0, classifyActivationError(err)
	}
	if err := tx.Commit(); err != nil {
		pgshared.RecordOwnGateWake(ctx, s.instruments, telemetry.OwnGateWakeSiteActivation, telemetry.OwnGateWakeOutcomeError)
		return 0, classifyActivationError(err)
	}
	committed = true
	deferredRequeues.Flush(ctx, s.instruments)
	s.wakeRelationshipActivationWaitsAfterCommit(ctx, scopeID, generationID)
	pgshared.RecordOwnGateWake(ctx, s.instruments, telemetry.OwnGateWakeSiteActivation, pgshared.WakeOutcome(woken))
	if n := woken; n > 0 {
		slog.Default().InfoContext(ctx, "relationship generation activation reopened own-gate consumers",
			"scope_id", scopeID, "generation_id", generationID, "woken_consumers", n)
	}
	return affected, nil
}

// lockAndWake runs the activation wake's in-flight lock and wake statements
// inside tx and returns how many consumers the wake reopened.
func (s *RelationshipStore) lockAndWake(
	ctx context.Context, tx db.Transaction, scopeID, generationID string, now time.Time,
) (int64, error) {
	rows, err := tx.QueryContext(ctx, lockInflightOwnGateConsumersSQL, scopeID, generationID)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return 0, rowsErr
	}
	result, err := tx.ExecContext(ctx, wakeProducerTerminalConsumersSQL, now, scopeID, generationID)
	if err != nil {
		return 0, err
	}
	woken, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	// #10876: the same activation reopens parked resolution waits for this
	// scope generation in the same transaction, under the same lock order.
	// The wake key is the wait's own (scope, generation); the claim gate and
	// the handler re-check the exact requirement, so the wake is a hint. An
	// empty key skips the wake, mirroring the phase Upsert guard: the wake
	// statement would reject it and fail the activation.
	if wakeKey := reducerqueue.WaitingScopeGenerationKey(scopeID, generationID); wakeKey != "" {
		if _, _, err := reducerqueue.WakeWaitingByKey(ctx, tx, s.instruments, reducerqueue.WaitingWakeSiteInTx,
			reducerqueue.WaitingKindRelationshipGenerationActive, wakeKey, now); err != nil {
			return 0, err
		}
	}
	// #10877: the same activation reopens narrowed corpus waits naming this
	// scope in their verdict-time blocking set. The retried handler
	// re-checks the restricted fence, so the wake stays a hint.
	if err := reducerqueue.WakeNarrowedCorpusWaitsForScope(ctx, tx, s.instruments, reducerqueue.WaitingWakeSiteInTx, scopeID, now); err != nil {
		return 0, err
	}
	return woken, nil
}

// classifyActivationError makes lock_timeout and deadlock retryable and
// returns every other error unchanged.
func classifyActivationError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "55P03" || pgErr.Code == "40P01") {
		return ActivationWakeContentionError{err: err}
	}
	return err
}

// RelationshipActivationPostCommitWakeTimeout bounds the post-commit re-wake (#11250).
const RelationshipActivationPostCommitWakeTimeout = 5 * time.Second

// wakeRelationshipActivationWaitsAfterCommit re-runs the coarse and narrowed
// relationship_generation_active wakes on the pool after
// activateWithConsumerWake commits (#11250), detached and bounded.
func (s *RelationshipStore) wakeRelationshipActivationWaitsAfterCommit(
	ctx context.Context,
	scopeID, generationID string,
) {
	if s.skipPostCommitWake {
		return
	}
	s.wakeRelationshipActivationWaitsAfterCommitWithin(
		ctx, scopeID, generationID, RelationshipActivationPostCommitWakeTimeout,
	)
}

// wakeRelationshipActivationWaitsAfterCommitWithin is the bounded form.
func (s *RelationshipStore) wakeRelationshipActivationWaitsAfterCommitWithin(
	ctx context.Context,
	scopeID, generationID string,
	timeout time.Duration,
) {
	wakeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	now := time.Now().UTC()
	if wakeKey := reducerqueue.WaitingScopeGenerationKey(scopeID, generationID); wakeKey != "" {
		if _, _, err := reducerqueue.WakeWaitingByKey(wakeCtx, s.database, s.instruments, telemetry.WaitingWakeSiteRelationshipPostCommit,
			reducerqueue.WaitingKindRelationshipGenerationActive, wakeKey, now); err != nil {
			slog.WarnContext(context.WithoutCancel(ctx),
				"relationship activation post-commit coarse waiting wake failed; the audit and backstop still bound the miss",
				slog.String("queue", "reducer"),
				slog.String("op", "relationship_activation_post_commit_wake"),
				slog.String(telemetry.LogKeyScopeID, scopeID),
				slog.String(telemetry.LogKeyGenerationID, generationID),
				slog.String("error", err.Error()),
				slog.String(telemetry.LogKeyOutcome, telemetry.WaitingWakeOutcomeError),
			)
		}
	}
	if err := reducerqueue.WakeNarrowedCorpusWaitsForScope(wakeCtx, s.database, s.instruments, telemetry.WaitingWakeSiteRelationshipPostCommit, scopeID, now); err != nil {
		slog.WarnContext(context.WithoutCancel(ctx),
			"relationship activation post-commit narrowed waiting wake failed; the audit and backstop still bound the miss",
			slog.String("queue", "reducer"),
			slog.String("op", "relationship_activation_post_commit_narrowed_wake"),
			slog.String(telemetry.LogKeyScopeID, scopeID),
			slog.String(telemetry.LogKeyGenerationID, generationID),
			slog.String("error", err.Error()),
			slog.String(telemetry.LogKeyOutcome, telemetry.WaitingWakeOutcomeError),
		)
	}
}
