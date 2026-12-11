// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// errNoCollectibleGeneration reports a claim that produced no generation
// to commit (NextClaimed ok=false). It is the terminal cause when such a
// claim arrives with its attempt budget already exhausted (#10791).
var errNoCollectibleGeneration = errors.New("collector returned no collectible generation")

// budgetExhaustedCause pins the persisted failure class for budget-exhausted
// terminal rows. classifiedFailureClass resolves via errors.As, which matches
// the outermost FailureClass first, so a classified provider cause keeps its
// own class for diagnosis in the chain while the row records
// attempt_budget_exhausted (eshu-hq/eshu#10791 review P1). The message and the
// wrapped chain pass through untouched.
type budgetExhaustedCause struct{ cause error }

func (e budgetExhaustedCause) Error() string        { return e.cause.Error() }
func (e budgetExhaustedCause) Unwrap() error        { return e.cause }
func (e budgetExhaustedCause) FailureClass() string { return FailureClassAttemptBudgetExhausted }

// underlyingFailureClass returns the classified failure class carried inside a
// budgetExhaustedCause wrapper (for example "launch_failure" or "rate_limited"),
// or "" when the wrapped cause carried no class of its own.
func underlyingFailureClass(err error) string {
	var exhausted budgetExhaustedCause
	if errors.As(err, &exhausted) {
		return classifiedFailureClass(exhausted.Unwrap(), "")
	}
	return ""
}

// failRetryable persists a retryable claim failure. operation is the
// claim-stage token recorded in the operation column (for example
// "collect_failure"). A rejected FailClaimRetryable write never drops the
// original cause: a fencing rejection (workflow.ErrClaimRejected) means
// another generation owns the claim, so the stale item is dropped and the
// poll loop continues via errRetryableClaimRecorded; any other write failure
// joins both causes and aborts loudly with no continue sentinel.
func (s ClaimedService) failRetryable(
	ctx context.Context,
	mutation workflow.ClaimMutation,
	item workflow.WorkItem,
	operation string,
	err error,
) error {
	// Track B1 (eshu-hq/eshu#10791): the budget check lives here so every
	// retryable path — dispatch lease, collect, commit — terminals an
	// exhausted item instead of requeueing it into another stale retry.
	if s.attemptBudgetExhausted(item) {
		return s.failTerminalWithSpan(ctx, nil, mutation, item, operation, FailureClassAttemptBudgetExhausted, budgetExhaustedCause{s.budgetExhaustedError(ctx, item, err)})
	}
	failureClass := classifiedFailureClass(err, operation)
	failed := withFailure(mutation, operation, failureClass, false, err)
	failed.ObservedAt = s.now()
	if failed.VisibleAt.IsZero() {
		failed.VisibleAt = s.retryableVisibleAt(item, err)
	}
	if failErr := s.ControlStore.FailClaimRetryable(ctx, failed); failErr != nil {
		if errors.Is(failErr, workflow.ErrClaimRejected) {
			// Fenced away: another generation owns the claim, so there is
			// nothing left to fail. Drop the stale item and keep polling;
			// recording a retry we do not own would lie about the store.
			// The dispatch cause stays in the error chain for diagnosis, and
			// the warn log above keeps the recurrence visible.
			if s.Logger != nil {
				s.Logger.WarnContext(ctx, "retryable-fail fenced away, dropping stale claim",
					"collector_kind", string(s.CollectorKind),
					"source_system", item.SourceSystem,
					"failure_class", failureClass,
				)
			}
			return errors.Join(errRetryableClaimRecorded, fmt.Errorf("%s: %w", failureClass, err))
		}
		return errors.Join(err, fmt.Errorf("retryable-fail claimed %s work item: %w", s.claimedKindLabel(), failErr))
	}
	s.recordClaimRetry(ctx, item, failureClass)
	s.recordProviderThrottle(ctx, item, failureClass, err)
	return errors.Join(errRetryableClaimRecorded, fmt.Errorf("%s: %w", failureClass, err))
}

// failTerminal persists a terminal claim failure. operation is the
// claim-stage token recorded in the operation column (for example
// "collect_failure"); classFallback seeds the class column only when the
// error chain carries no class of its own. The two stay separate so a class
// constant never leaks into the operation taxonomy.
func (s ClaimedService) failTerminal(
	ctx context.Context,
	mutation workflow.ClaimMutation,
	item workflow.WorkItem,
	operation string,
	classFallback string,
	err error,
) error {
	return s.failTerminalWithSpan(ctx, nil, mutation, item, operation, classFallback, err)
}

func (s ClaimedService) failTerminalWithSpan(
	ctx context.Context,
	runSpan trace.Span,
	mutation workflow.ClaimMutation,
	item workflow.WorkItem,
	operation string,
	classFallback string,
	err error,
) error {
	failureClass := classifiedFailureClass(err, classFallback)
	failed := withFailure(mutation, operation, failureClass, true, err)
	failed.ObservedAt = s.now()
	if failErr := s.ControlStore.FailClaimTerminal(ctx, failed); failErr != nil {
		return fmt.Errorf("terminal-fail claimed %s work item: %w", s.claimedKindLabel(), failErr)
	}
	if failureClass == FailureClassAttemptBudgetExhausted {
		s.recordAttemptBudgetExhaustedDiagnostics(ctx, runSpan, item, failed, err)
	}
	return errors.Join(errTerminalClaimRecorded, fmt.Errorf("%s: %w", failureClass, err))
}

// recordAttemptBudgetExhaustedDiagnostics surfaces bounded cause telemetry when
// an attempt budget runs out so operators can see why a collector degraded
// without exposing scope IDs, claim IDs, URLs, or credentials.
func (s ClaimedService) recordAttemptBudgetExhaustedDiagnostics(
	ctx context.Context,
	runSpan trace.Span,
	item workflow.WorkItem,
	failed workflow.ClaimMutation,
	err error,
) {
	underlyingClass := underlyingFailureClass(err)
	underlyingReason := failureReasonOf(err)
	spanAttrs := []attribute.KeyValue{
		attribute.String("failure_class", failed.FailureClass),
		attribute.String("failure_operation", failed.FailureOperation),
		attribute.Int("attempt", item.AttemptCount),
		attribute.Int("max_attempts", s.MaxAttempts),
	}
	if underlyingClass != "" {
		spanAttrs = append(spanAttrs, attribute.String("underlying_failure_class", underlyingClass))
	}
	if underlyingReason != "" {
		spanAttrs = append(spanAttrs, attribute.String("underlying_failure_reason", underlyingReason))
	}
	if active := trace.SpanFromContext(ctx); active.IsRecording() {
		active.SetAttributes(spanAttrs...)
	}
	if runSpan != nil && runSpan.IsRecording() && runSpan != trace.SpanFromContext(ctx) {
		runSpan.SetAttributes(spanAttrs...)
	}
	if s.Logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 8)
	attrs = append(attrs,
		slog.String("collector_kind", string(s.CollectorKind)),
		slog.String("source_system", item.SourceSystem),
		slog.String("failure_class", failed.FailureClass),
		slog.String("failure_operation", failed.FailureOperation),
		slog.Int("attempt", item.AttemptCount),
		slog.Int("max_attempts", s.MaxAttempts),
	)
	if underlyingClass != "" {
		attrs = append(attrs, slog.String("underlying_failure_class", underlyingClass))
	}
	if underlyingReason != "" {
		attrs = append(attrs, slog.String("underlying_failure_reason", underlyingReason))
	}
	s.Logger.LogAttrs(ctx, slog.LevelWarn, "claim attempt budget exhausted", attrs...)
}
