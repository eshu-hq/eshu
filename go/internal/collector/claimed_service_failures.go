// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/scope"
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

type retryAfterFailure interface {
	RetryAfterDelay() time.Duration
}

// maxClaimRetryDelay caps one attempt's invisibility at an hour. An
// uncapped provider Retry-After lets 10 attempts span days while looking
// busy (eshu-hq/eshu#10791); the cap bounds the worst case, winning over the
// poll-interval floor when the poll interval itself exceeds an hour
// (visibility can only move earlier, never later).
const maxClaimRetryDelay = time.Hour

// ClaimRetryDelayForAttempt computes the retry visibility delay for one
// retryable claim attempt. On attempt 1 (or non-positive attempt) the floor is
// pollInterval; on subsequent attempts the floor doubles per prior attempt
// (pollInterval * 2^(attempt-1)), saturating safely at maxClaimRetryDelay
// without overflow, and yields to a larger provider-requested delay up to the
// same cap. Exponential backoff keeps multi-scope bursts (such as derived
// terraform_state or multi-repo ci_cd_run activations) from burning through
// MaxAttempts at 1-second poll intervals during transient host or upstream
// faults. Exported so components that report next_retry_at (such as the
// extension host's vulnerability source-state recorder) stay in lockstep.
func ClaimRetryDelayForAttempt(pollInterval, requested time.Duration, attempt int) time.Duration {
	backoff := max(pollInterval, 0)
	if backoff > maxClaimRetryDelay {
		backoff = maxClaimRetryDelay
	}
	for step := 1; step < attempt && backoff > 0 && backoff < maxClaimRetryDelay; step++ {
		if backoff > maxClaimRetryDelay/2 {
			backoff = maxClaimRetryDelay
			break
		}
		backoff *= 2
	}
	return min(max(backoff, requested), maxClaimRetryDelay)
}

// ClaimAttemptBudgetExhausted reports whether a retryable failure on item is
// escalated to terminal under a retry budget of maxAttempts: true once the
// work item's AttemptCount has reached a positive budget. maxAttempts <= 0
// disables the guard. ClaimedService and the extension host's source-state
// recorder (#9420) share it so a row and its claim agree on terminality.
func ClaimAttemptBudgetExhausted(maxAttempts int, item workflow.WorkItem) bool {
	return maxAttempts > 0 && item.AttemptCount >= maxAttempts
}

func (s ClaimedService) retryableVisibleAt(item workflow.WorkItem, err error) time.Time {
	var requested time.Duration
	var retryAfter retryAfterFailure
	if errors.As(err, &retryAfter) {
		requested = retryAfter.RetryAfterDelay()
	}
	return s.now().Add(ClaimRetryDelayForAttempt(s.PollInterval, requested, item.AttemptCount))
}

func (s ClaimedService) recordGenerationDeadLetter(
	ctx context.Context,
	collected CollectedGeneration,
	failureClass string,
	cause error,
) error {
	if s.DeadLetters == nil {
		return cause
	}

	record := GenerationDeadLetter{
		Scope:            collected.Scope,
		Generation:       collected.Generation,
		FailureClass:     failureClass,
		FailureMessage:   cause.Error(),
		PayloadReference: generationDeadLetterPayloadReference(collected.Scope, collected.Generation),
		DeadLetteredAt:   time.Now().UTC(),
	}
	if err := s.DeadLetters.RecordGenerationDeadLetter(ctx, record); err != nil {
		return errors.Join(cause, fmt.Errorf("record generation dead-letter: %w", err))
	}
	return cause
}

func (s ClaimedService) completeGenerationDeadLetterReplay(
	ctx context.Context,
	collected CollectedGeneration,
) error {
	completer, ok := s.DeadLetters.(GenerationDeadLetterReplayCompleter)
	if !ok {
		return nil
	}
	completionCtx, cancel := context.WithTimeout(
		context.WithoutCancel(ctx),
		generationDeadLetterReplayCompletionTimeout,
	)
	defer cancel()
	err := completer.CompleteGenerationDeadLetterReplay(completionCtx, GenerationDeadLetterReplayCompletion{
		Scope:       collected.Scope,
		Generation:  collected.Generation,
		CompletedAt: time.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("complete generation replay: %w", err)
	}
	return nil
}

// validateClaimedGeneration verifies that the source-produced generation
// matches the claimed work item's identity (scope, source system, collector
// kind, generation id) before it is committed. The terraform-state collector
// resolves its generation identity at commit time, so it validates the
// generation against its scope and requires a non-blank freshness hint instead
// of comparing generation ids directly.
func validateClaimedGeneration(item workflow.WorkItem, collected CollectedGeneration) error {
	if collected.Scope.ScopeID != item.ScopeID {
		return fmt.Errorf("claimed scope_id %q produced scope_id %q", item.ScopeID, collected.Scope.ScopeID)
	}
	if collected.Scope.SourceSystem != item.SourceSystem {
		return fmt.Errorf("claimed source_system %q produced source_system %q", item.SourceSystem, collected.Scope.SourceSystem)
	}
	if collected.Scope.CollectorKind != item.CollectorKind {
		return fmt.Errorf("claimed collector_kind %q produced collector_kind %q", item.CollectorKind, collected.Scope.CollectorKind)
	}
	if item.CollectorKind == scope.CollectorTerraformState {
		if err := collected.Generation.ValidateForScope(collected.Scope); err != nil {
			return fmt.Errorf("validate claimed terraform state generation: %w", err)
		}
		if strings.TrimSpace(collected.Generation.FreshnessHint) == "" {
			return fmt.Errorf("claimed terraform state generation freshness hint must not be blank")
		}
		return nil
	}
	if collected.Generation.GenerationID != item.GenerationID {
		return fmt.Errorf("claimed generation_id %q produced generation_id %q", item.GenerationID, collected.Generation.GenerationID)
	}
	if collected.Generation.GenerationID != item.SourceRunID {
		return fmt.Errorf("claimed source_run_id %q produced generation_id %q", item.SourceRunID, collected.Generation.GenerationID)
	}
	return nil
}

// withFailure stamps a failure class and message plus the bounded structured
// classification (operation, status code, terminal flag) onto a claim
// mutation so the control store records why the claim failed in queryable
// form. operation is the claim-stage fallback (for example "collect_failure"
// or "identity_mismatch"); an error-carried operation token wins when
// present. failureClass is the already-resolved class. terminal is the route
// truth (true for FailClaimTerminal callers); the error's own terminal flag
// is OR-ed in so the persisted flag never understates a terminal cause.
// Only bounded values persist: the sanitized operation token, the numeric
// status, the class, and the message from err.Error, which stays bounded for
// provider failures. No URL, response body, or credential is added here.
func withFailure(
	mutation workflow.ClaimMutation,
	operation string,
	failureClass string,
	terminal bool,
	err error,
) workflow.ClaimMutation {
	mutation.FailureClass = failureClass
	if err != nil {
		mutation.FailureMessage = err.Error()
	}
	mutation.FailureOperation = failureOperationOf(err, operation)
	mutation.FailureStatusCode = failureStatusCodeOf(err)
	mutation.FailureTerminal = terminal || isTerminalFailure(err)
	return mutation
}

// classifiedFailure is implemented by errors that carry their own bounded
// failure class, letting a collector override the runner's default class.
type classifiedFailure interface {
	FailureClass() string
}

// terminalFailure is implemented by errors that must route to FailClaimTerminal
// rather than being retried.
type terminalFailure interface {
	TerminalFailure() bool
}

// failureOperation is implemented by errors that carry their own bounded
// provider operation token. It is matched structurally so the collector
// package does not import the SDK that defines the concrete failure type.
type failureOperation interface {
	FailureOperation() string
}

// failureReason is implemented by errors that carry their own bounded host or
// launch failure reason token. Matched structurally so collector never imports
// extensionhost.
type failureReason interface {
	FailureReason() string
}

// failureStatusCode is implemented by errors that carry their own bounded
// provider HTTP status code. It is matched structurally for the same reason.
type failureStatusCode interface {
	FailureStatusCode() int
}

// maxFailureOperationLength bounds a claim-stage operation before it is
// persisted, mirroring the SDK token bound.
const maxFailureOperationLength = 64

// classifiedFailureClass returns the error's own failure class when it
// implements classifiedFailure with a non-blank value, otherwise the fallback.
func classifiedFailureClass(err error, fallback string) string {
	var classified classifiedFailure
	if errors.As(err, &classified) {
		if value := strings.TrimSpace(classified.FailureClass()); value != "" {
			return value
		}
	}
	return fallback
}

// isTerminalFailure reports whether err (or a wrapped cause) requests terminal
// failure handling.
func isTerminalFailure(err error) bool {
	var terminal terminalFailure
	return errors.As(err, &terminal) && terminal.TerminalFailure()
}

// failureOperationOf returns the error's own bounded operation token when it
// implements failureOperation with a non-blank value, otherwise the
// sanitized claim-stage fallback. The result is always safe for status rows:
// a sanitized [a-z0-9_] token of bounded length.
func failureOperationOf(err error, fallback string) string {
	var carried failureOperation
	if errors.As(err, &carried) {
		if value := sanitizeFailureOperation(carried.FailureOperation()); value != "" {
			return value
		}
	}
	return sanitizeFailureOperation(fallback)
}

// failureReasonOf returns the error's bounded failure reason token when it
// implements failureReason, or "" when unset.
func failureReasonOf(err error) string {
	var carried failureReason
	if errors.As(err, &carried) {
		return sanitizeFailureOperation(carried.FailureReason())
	}
	return ""
}

// failureStatusCodeOf returns the error's bounded HTTP status code when it
// implements failureStatusCode, otherwise 0 for unknown. Only 100-599
// survives; anything else is reported as unknown.
func failureStatusCodeOf(err error) int {
	var carried failureStatusCode
	if errors.As(err, &carried) {
		if status := carried.FailureStatusCode(); status >= 100 && status <= 599 {
			return status
		}
	}
	return 0
}

// sanitizeFailureOperation reduces an operation token to lowercase [a-z0-9_]
// of bounded length so claim-stage fallbacks obey the same redaction bound
// as error-carried tokens: no URLs, response bodies, or credentials. Blank
// input stays blank (unrecorded); non-blank input with no surviving token
// becomes "unknown_operation".
func sanitizeFailureOperation(operation string) string {
	trimmed := strings.TrimSpace(operation)
	if trimmed == "" {
		return ""
	}
	lowered := strings.ToLower(trimmed)
	var builder strings.Builder
	builder.Grow(len(lowered))
	for _, r := range lowered {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			builder.WriteRune(r)
		} else {
			builder.WriteByte('_')
		}
	}
	token := strings.Trim(builder.String(), "_")
	if token == "" {
		return "unknown_operation"
	}
	if len(token) > maxFailureOperationLength {
		token = strings.Trim(token[:maxFailureOperationLength], "_")
		if token == "" {
			return "unknown_operation"
		}
	}
	return token
}

// drainHeartbeatError non-blockingly reads a pending heartbeat-loop error, if
// any, so the caller can surface a background heartbeat failure before
// completing the claim.
func drainHeartbeatError(errc <-chan error) error {
	select {
	case err := <-errc:
		return err
	default:
		return nil
	}
}
