// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"time"

	"go.opentelemetry.io/otel/metric"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	nornicDBTransactionCommitFailedCode = "Neo.ClientError.Transaction.TransactionCommitFailed"
	nornicDBTransactionOutdatedCode     = "Neo.TransientError.Transaction.Outdated"
	nornicDBStatementSyntaxErrorCode    = "Neo.ClientError.Statement.SyntaxError"

	graphWriteRetryReasonConnectivity   = "connectivity_error"
	graphWriteRetryReasonTransient      = "transient_error"
	graphWriteRetryReasonWriteConflict  = "write_conflict"
	graphWriteRetryReasonUniqueConflict = "commit_unique_conflict"

	nornicDBRelationshipSnapshotConflictMessage = "UNWIND MERGE chain relationship update failed: not found"
	// These fragments bracket NornicDB's start/end node identifiers when a
	// backend restart makes a just-resolved relationship endpoint unreadable.
	// Both are required so the neighbouring "create failed: not found" shape
	// remains terminal.
	nornicDBRelationshipCreateMissingEndpointPrefix = "UNWIND MERGE chain relationship create failed: "
	nornicDBRelationshipCreateMissingEndpointSuffix = " does not exist"
)

// RetryingExecutor wraps an Executor with retry logic for transient Neo4j
// errors such as deadlocks. Concurrent MERGE operations on shared nodes
// (Repository, Directory, Module) can trigger Neo4j deadlocks that resolve
// on retry.
type RetryingExecutor struct {
	Inner       Executor
	MaxRetries  int                    // default 3
	BaseDelay   time.Duration          // default 50ms, doubles per retry with jitter
	Instruments *telemetry.Instruments // optional; records retry counter
}

// Execute delegates to Inner, retrying on transient Neo4j errors (deadlocks,
// lock timeouts) with exponential backoff and jitter.
func (r *RetryingExecutor) Execute(ctx context.Context, stmt Statement) error {
	return r.runWithRetry(
		ctx,
		string(stmt.Operation),
		func() error { return r.Inner.Execute(ctx, stmt) },
		func(err error) string { return classifyRetryableGraphWriteError(err, stmt) },
		nil,
		[]Statement{stmt},
	)
}

// ExecuteGroup delegates to Inner.ExecuteGroup, retrying on transient Neo4j
// errors, relationship snapshot conflicts, and commit-time UNIQUE conflicts
// when every statement in the group is replay-safe and converges on
// re-execution. Without this retry, concurrent canonical writers on the
// same identity surface backend races as non-retryable projection failures
// even though re-executing the group is safe by construction. Worker-knob
// serialization (e.g. ESHU_PROJECTION_WORKERS=1) is not an acceptable
// mitigation under the root AGENTS.md rule against serializing work to mask a
// race — the design must absorb the race here.
//
// Driver-level session.ExecuteWrite retries handle Neo.TransientError.*
// codes. If the driver returns TransactionExecutionLimit after exhausting its
// own budget, this loop does not repeat that entire budget. The outer loop
// additionally covers Neo.ClientError.Transaction.TransactionCommitFailed
// when the typed code or fallback message classifies as a NornicDB commit-time
// UNIQUE conflict on a MERGE-shaped group.
// An exact NornicDB client transaction timeout on a recognized atomic RUNS_ON
// group goes to the durable queue after rollback, without another local attempt.
func (r *RetryingExecutor) ExecuteGroup(ctx context.Context, stmts []Statement) error {
	ge, ok := r.Inner.(GroupExecutor)
	if !ok {
		return fmt.Errorf("inner executor does not support ExecuteGroup")
	}
	return r.runWithRetry(
		ctx,
		groupOperationLabel(stmts),
		func() error { return ge.ExecuteGroup(ctx, stmts) },
		func(err error) string { return classifyRetryableGraphWriteGroupError(err, stmts) },
		stmts,
		stmts,
	)
}

// ExecuteProbe delegates to Inner.ExecuteProbe when Inner implements
// ProbeExecutor. It returns an error without retrying when Inner does not
// support probing, mirroring ExecuteGroup's fail-closed capability check so
// the caller's type assertion for ProbeExecutor at this layer succeeds while
// the call itself still reports "unsupported" -- callers MUST treat that
// error as "unknown", not "zero rows" (see ProbeExecutor's doc).
//
// Deliberately does NOT retry, unlike Execute and ExecuteGroup (#5998 review).
// The rationale-retract probe is a latency optimisation whose fallback is both
// cheap and always correct: that caller treats an error as "unknown" and runs
// the DELETE it guards. Not every caller has that fallback: the deployment-
// source target guard (#6759) fails its pass on a probe error instead, and
// the queue retries the whole pass, so it too needs no in-executor retry.
// Routing probes through runWithRetry would inherit the write budget
// -- four attempts, each bounded by ESHU_CANONICAL_WRITE_TIMEOUT (30s by
// default on NornicDB, 300s on Neo4j since #7471) -- so a backend sustaining
// TransientError could hold the partition lease for roughly two minutes on
// NornicDB (twenty on Neo4j) before the fail-safe DELETE even starts, to
// avoid a single DELETE the guard exists to make cheaper. Failing straight
// through bounds the worst case at that one DELETE (or, for the deployment-
// source guard, at one failed pass the queue retries). The DELETE that follows
// still retries, so no transient-error resilience is lost on the write path;
// only the read that decides whether to attempt it gives up early.
func (r *RetryingExecutor) ExecuteProbe(ctx context.Context, stmt Statement) (bool, error) {
	pe, ok := r.Inner.(ProbeExecutor)
	if !ok {
		return false, fmt.Errorf("inner executor does not support ExecuteProbe")
	}
	return pe.ExecuteProbe(ctx, stmt)
}

// ExecuteCountProbe delegates to Inner.ExecuteCountProbe when Inner
// implements CountProbeExecutor, without retrying. It mirrors ExecuteProbe's
// fail-closed capability check and no-retry rationale (writer.go): the
// caller treats the "unsupported" error as "unknown" and proceeds with the
// guarded write, so retrying the read would only hold the caller's scope
// lease longer before the fail-safe write it was deciding about.
func (r *RetryingExecutor) ExecuteCountProbe(ctx context.Context, stmt Statement) (int64, error) {
	pe, ok := r.Inner.(CountProbeExecutor)
	if !ok {
		return 0, fmt.Errorf("inner executor does not support ExecuteCountProbe: %w", ErrCountProbeUnsupported)
	}
	return pe.ExecuteCountProbe(ctx, stmt)
}

// runWithRetry centralizes the retry loop for both Execute and ExecuteGroup.
// classify returns a bounded reason for errors that are safe to retry; do
// performs the work. Both callers share the same exponential-backoff-with-
// jitter cadence and the same retry-budget exhaustion behavior. The optional
// timeoutReplayGroup is validated only after the backend (NornicDB or Neo4j)
// returns its exact rollback-complete transaction timeout. statements are the
// statements of the attempted write, used only for retry diagnostics.
func (r *RetryingExecutor) runWithRetry(
	ctx context.Context,
	operationLabel string,
	do func() error,
	classify func(error) string,
	timeoutReplayGroup []Statement,
	statements []Statement,
) error {
	maxRetries := r.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 3
	}
	baseDelay := r.BaseDelay
	if baseDelay <= 0 {
		baseDelay = 50 * time.Millisecond
	}

	var lastErr error
	var lastReason string
	for attempt := 0; attempt <= maxRetries; attempt++ {
		lastErr = do()
		if lastErr == nil {
			return nil
		}
		if requeue := lockClientStoppedRequeue(operationLabel, lastErr); requeue != nil {
			return requeue
		}
		if isTransactionTimedOut(lastErr) ||
			hasTransactionTimeoutInUnknownOutcome(lastErr) {
			if !hasUnknownTransactionOutcome(lastErr) &&
				len(timeoutReplayGroup) > 0 && isCanonicalRunsOnReplaySafeGroup(timeoutReplayGroup) {
				return &neo4jRetryableError{inner: lastErr, code: transactionTimeoutCode(lastErr)}
			}
			return lastErr
		}
		retryReason := classify(lastErr)
		lastReason = retryReason
		if retryReason == "" {
			if isMalformedNeo4jConnectivityError(lastErr) {
				return errMalformedNeo4jConnectivity
			}
			return lastErr
		}
		if attempt == maxRetries {
			break
		}

		if r.Instruments != nil && r.Instruments.Neo4jDeadlockRetries != nil {
			r.Instruments.Neo4jDeadlockRetries.Add(ctx, 1,
				metric.WithAttributes(
					telemetry.AttrWritePhase(operationLabel),
					telemetry.AttrReason(retryReason),
				))
		}

		if retryReason == graphWriteRetryReasonParserIntervalRace {
			logNeo4jParserIntervalRaceRetry(ctx, operationLabel, attempt+1, lastErr, statements)
		}

		delay := baseDelay * time.Duration(1<<uint(attempt))
		jitter := time.Duration(float64(delay) * (0.5 + rand.Float64())) // #nosec G404 -- non-security jitter for exponential backoff retry delay
		slog.Warn(
			"neo4j transient error, retrying",
			"attempt", attempt+1,
			"max_retries", maxRetries,
			"delay", jitter.String(),
			"operation", operationLabel,
			"error", lastErr.Error(),
		)

		select {
		case <-ctx.Done():
			return fmt.Errorf("retry cancelled: %w", ctx.Err())
		case <-time.After(jitter):
		}
	}

	if lastReason == graphWriteRetryReasonParserIntervalRace {
		// The race clears on replay, so a SyntaxError that survives the whole
		// budget is treated as a real statement error: surface it as itself,
		// terminal, with no Retryable or FailureClass (#8190).
		return fmt.Errorf("neo4j syntax error persisted after %d retries: %w", maxRetries, lastErr)
	}
	return &neo4jRetryableError{
		inner: fmt.Errorf("neo4j transient error after %d retries: %w", maxRetries, lastErr),
		code:  "TransientError",
	}
}

// groupOperationLabel returns a stable label for a phase-group write that
// the retry-counter metric can record. Uses the first statement's Operation
// when present; falls back to "group" for empty groups.
func groupOperationLabel(stmts []Statement) string {
	if len(stmts) == 0 {
		return "group"
	}
	if op := strings.TrimSpace(string(stmts[0].Operation)); op != "" {
		return op
	}
	return "group"
}

// isTransientNeo4jError returns true for Neo4j errors that are safe to retry:
// deadlocks, lock acquisition timeouts, and other transient failures.
func isTransientNeo4jError(err error) bool {
	return classifyTransientNeo4jError(err) != ""
}

// classifyTransientNeo4jError returns one bounded retry-reason value for
// immediate graph-write failures that are safe to replay. A driver's
// CommitFailedDeadError is deliberately excluded: it is wrapped as a
// ConnectivityError, but its commit outcome is unknown and the Neo4j driver
// itself classifies it as non-retryable.
func classifyTransientNeo4jError(err error) string {
	if err == nil {
		return ""
	}
	var connectivityErr *neo4jdriver.ConnectivityError
	if errors.As(err, &connectivityErr) {
		if isRetryableNeo4jConnectivityError(connectivityErr) {
			return graphWriteRetryReasonConnectivity
		}
		return ""
	}
	if isNornicDBRestartTransactionStartFailure(err) {
		return graphWriteRetryReasonConnectivity
	}
	// NornicDB reports relationship snapshot conflicts with a transient code.
	// Classify the narrow conflict shape before the generic TransientError
	// fallback so retry telemetry preserves the actionable reason.
	if isNornicDBWriteConflict(err) {
		return graphWriteRetryReasonWriteConflict
	}
	msg := err.Error()
	if strings.Contains(msg, "TransientError") ||
		strings.Contains(msg, "DeadlockDetected") ||
		strings.Contains(msg, "LockClient") ||
		strings.Contains(msg, "lock acquisition") {
		return graphWriteRetryReasonTransient
	}
	return ""
}

func isRetryableNeo4jConnectivityError(connectivityErr *neo4jdriver.ConnectivityError) bool {
	if connectivityErr.Inner == nil {
		return false
	}
	if !neo4jdriver.IsRetryable(connectivityErr) {
		return false
	}
	// CommitFailedDeadError is private to the driver. Keep the public error
	// shape as a defensive compatibility guard in addition to IsRetryable so
	// older driver versions cannot turn an unknown commit outcome into replay.
	return !strings.HasPrefix(connectivityErr.Inner.Error(), "Connection lost during commit:")
}

func isNeo4jConnectivityError(err error) bool {
	var connectivityErr *neo4jdriver.ConnectivityError
	return errors.As(err, &connectivityErr)
}

// isRetryableGraphWriteError classifies bounded graph-write retries using both
// driver-level transient signals and statement-aware NornicDB commit conflicts.
func isRetryableGraphWriteError(err error, stmt Statement) bool {
	return classifyRetryableGraphWriteError(err, stmt) != ""
}

func classifyRetryableGraphWriteError(err error, stmt Statement) string {
	if reason := classifyTransientNeo4jError(err); reason != "" {
		return reason
	}
	if isNeo4jConnectivityError(err) {
		return ""
	}
	if reason := classifyNeo4jParserIntervalRace(err, []Statement{stmt}); reason != "" {
		return reason
	}
	if isNornicDBMergeRelationshipSnapshotConflict(err, stmt.Cypher) {
		return graphWriteRetryReasonWriteConflict
	}
	if err != nil && isNornicDBMergeUniqueConflict(err, stmt.Cypher) {
		return graphWriteRetryReasonUniqueConflict
	}
	return ""
}

// classifyRetryableGraphWriteGroupError classifies a phase-group write failure
// as retryable when EVERY statement in the group converges on re-execution
// (see AllStatementsAreReplaySafe) AND the underlying error matches a NornicDB
// relationship snapshot or commit-time UNIQUE conflict pattern. Groups holding
// a statement that does NOT converge — CREATE, an accumulating SET — are NOT
// retried, because re-executing one can double-apply effects.
//
// Immediate driver-level transient errors (deadlocks, lock timeouts) remain
// retryable regardless of statement shape because session.ExecuteWrite re-runs
// the entire transaction body from scratch. TransactionExecutionLimit is the
// exception: it means session.ExecuteWrite already exhausted that inner retry
// budget, so repeating it here would multiply the failure window. The Neo4j
// parser interval race (#8190) is also shape-independent for the same reason:
// it fails at parse time inside that transaction (see
// detectNeo4jParserIntervalRace).
// ClassifyRetryableGraphWriteGroupError is the exported form of the
// group-retry classifier. Leaf writer packages (semantic/entity) call it to
// pin that their real retract+upsert statements classify retryable; the
// doc comment on the implementation below is the contract.
func ClassifyRetryableGraphWriteGroupError(err error, stmts []Statement) string {
	return classifyRetryableGraphWriteGroupError(err, stmts)
}

// GraphWriteRetryReasonUniqueConflict is the exported form of the
// unique-conflict retry reason. Leaf writer packages (semantic/entity)
// assert against it so a rename stays compiler-checked.
const GraphWriteRetryReasonUniqueConflict = graphWriteRetryReasonUniqueConflict

func classifyRetryableGraphWriteGroupError(err error, stmts []Statement) string {
	var exhausted *neo4jdriver.TransactionExecutionLimit
	if errors.As(err, &exhausted) {
		return ""
	}
	if reason := classifyTransientNeo4jError(err); reason != "" {
		return reason
	}
	if isNeo4jConnectivityError(err) {
		return ""
	}
	if err == nil {
		return ""
	}
	if reason := classifyNeo4jParserIntervalRace(err, stmts); reason != "" {
		return reason
	}
	if !AllStatementsAreReplaySafe(stmts) && !isCanonicalRunsOnReplaySafeGroup(stmts) {
		return ""
	}
	if isNornicDBRelationshipSnapshotConflict(err) {
		return graphWriteRetryReasonWriteConflict
	}
	if isNornicDBCommitTimeUniqueConflictError(err) {
		return graphWriteRetryReasonUniqueConflict
	}
	return ""
}

// isNornicDBMergeRelationshipSnapshotConflict recognizes the pinned
// NornicDB relationship-update snapshot race only for an idempotent MERGE
// statement. The backend reports the race as a Statement.SyntaxError even
// though a fresh transaction can safely match and update the winning edge.
func isNornicDBMergeRelationshipSnapshotConflict(err error, cypher string) bool {
	if !strings.Contains(strings.ToUpper(cypher), "MERGE") {
		return false
	}
	return isNornicDBRelationshipSnapshotConflict(err)
}

// isNornicDBRelationshipSnapshotConflict matches the typed wire errors emitted
// when NornicDB's relationship lookup cannot act on an endpoint the current
// transaction snapshot resolved: the update-side conflict, where a
// concurrently committed edge is no longer updatable, and the create-side
// failure, where a just-resolved endpoint is no longer readable (seen while a
// backend restart tore the store down mid-write). Both surface under
// nornicDBStatementSyntaxErrorCode, which a genuinely malformed query also
// uses, so the message carries the discrimination and every caller gates on a
// MERGE-shaped single statement or a group whose every statement passes
// AllStatementsAreReplaySafe before acting on the result.
//
// Replay is safe on the create-side shape for its own reasons, not only by
// analogy: a MERGE-shaped statement converges on re-execution, and an endpoint
// that genuinely does not exist fails again and dead-letters once the retry
// budget is spent — the same terminal outcome as classifying it terminal up
// front, reached only after recovery was actually attempted.
func isNornicDBRelationshipSnapshotConflict(err error) bool {
	if err == nil {
		return false
	}
	var neo4jErr *neo4jdriver.Neo4jError
	if !errors.As(err, &neo4jErr) {
		return false
	}
	if neo4jErr.Code != nornicDBStatementSyntaxErrorCode {
		return false
	}
	return strings.Contains(neo4jErr.Msg, nornicDBRelationshipSnapshotConflictMessage) ||
		isNornicDBRelationshipCreateMissingEndpoint(neo4jErr.Msg)
}

// isNornicDBRelationshipCreateMissingEndpoint matches only start/end node
// variants with a non-empty identifier bracketed by the exact wire fragments.
func isNornicDBRelationshipCreateMissingEndpoint(msg string) bool {
	rest, found := strings.CutPrefix(msg, nornicDBRelationshipCreateMissingEndpointPrefix)
	if !found {
		return false
	}
	switch {
	case strings.HasPrefix(rest, "start node "):
		rest = strings.TrimPrefix(rest, "start node ")
	case strings.HasPrefix(rest, "end node "):
		rest = strings.TrimPrefix(rest, "end node ")
	default:
		return false
	}
	endpoint, found := strings.CutSuffix(rest, nornicDBRelationshipCreateMissingEndpointSuffix)
	return found && strings.TrimSpace(endpoint) != ""
}

// isNornicDBMergeUniqueConflict treats commit-time unique conflicts from
// MERGE-shaped upserts as retryable because a concurrent writer may have
// created the intended node between match and commit. The cypher guard
// ensures we only retry when the originating statement is itself
// idempotent on re-execution.
func isNornicDBMergeUniqueConflict(err error, cypher string) bool {
	if !strings.Contains(strings.ToUpper(cypher), "MERGE") {
		return false
	}
	return isNornicDBCommitTimeUniqueConflictError(err)
}

// isNornicDBCommitTimeUniqueConflictError classifies typed Neo4j errors by
// their transaction-commit failure code when the driver exposes one. It also
// recognizes NornicDB's narrow Statement.SyntaxError compatibility shape when
// the body proves the failure occurred at commit on a UNIQUE constraint. The
// caller still requires MERGE-shaped Cypher before replay. Historical string
// wrapping remains supported for older NornicDB surfaces.
func isNornicDBCommitTimeUniqueConflictError(err error) bool {
	if err == nil {
		return false
	}

	var neo4jErr *neo4jdriver.Neo4jError
	if errors.As(err, &neo4jErr) && strings.TrimSpace(neo4jErr.Code) != "" {
		switch neo4jErr.Code {
		case nornicDBTransactionCommitFailedCode, nornicDBTransactionOutdatedCode:
			return isNornicDBUniqueConflictBody(neo4jErr.Msg)
		case nornicDBStatementSyntaxErrorCode:
			// NornicDB can surface a concurrent MERGE loser under the generic
			// SyntaxError code even though parsing succeeded and the failure
			// occurred at commit. Keep this exception narrower than the code:
			// require both the commit-failure prefix observed on the wire and
			// the exact UNIQUE-conflict body before the caller's MERGE guard may
			// replay the statement. The #6922 short-form Platform exception
			// lives beside isNornicDBUniqueConflictBody in retryable_error.go.
			return strings.Contains(neo4jErr.Msg, "commit failed: constraint violation") &&
				(isNornicDBUniqueConflictBody(neo4jErr.Msg) ||
					isNornicDBShortFormPlatformIDUniqueConflict(neo4jErr.Msg))
		default:
			return false
		}
	}

	return isNornicDBCommitTimeUniqueConflict(err.Error())
}
