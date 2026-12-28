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
	neo4jStatementSyntaxErrorCode = "Neo.ClientError.Statement.SyntaxError"

	graphWriteRetryReasonConnectivity = "connectivity_error"
	graphWriteRetryReasonTransient    = "transient_error"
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
// when the typed code or fallback message classifies as a the graph backend commit-time
// UNIQUE conflict on a MERGE-shaped group.
// An exact the graph backend client transaction timeout on a recognized atomic RUNS_ON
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
// default on the graph backend, 300s on Neo4j since #7471) -- so a backend sustaining
// TransientError could hold the partition lease for roughly two minutes on
// the graph backend (twenty on Neo4j) before the fail-safe DELETE even starts, to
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
// timeoutReplayGroup is validated only after the backend (Neo4j)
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
	return ""
}

// ClassifyRetryableGraphWriteGroupError classifies a phase-group write failure
// as retryable for immediate driver-level transient errors (deadlocks, lock
// timeouts), which remain retryable regardless of statement shape because
// session.ExecuteWrite re-runs the entire transaction body from scratch.
// TransactionExecutionLimit is the exception: it means session.ExecuteWrite
// already exhausted that inner retry budget, so repeating it here would
// multiply the failure window. The Neo4j parser interval race (#8190) is also
// shape-independent for the same reason: it fails at parse time inside that
// transaction (see detectNeo4jParserIntervalRace).
// ClassifyRetryableGraphWriteGroupError is the exported form of the
// group-retry classifier. Leaf writer packages (semantic/entity) call it to
// pin that their real retract+upsert statements classify retryable; the
// doc comment on the implementation below is the contract.
func ClassifyRetryableGraphWriteGroupError(err error, stmts []Statement) string {
	return classifyRetryableGraphWriteGroupError(err, stmts)
}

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

	return ""
}
