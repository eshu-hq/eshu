// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// Typed host-side launch failure sentinels wrapped with %w so callers and
// telemetry can classify causes structurally via errors.Is without parsing
// error strings.
var (
	// ErrDispatchLeaseExpired marks a claim refused before launch because its
	// dispatch-granted lease was already expired.
	ErrDispatchLeaseExpired = errors.New("claim dispatch lease already expired")
	// ErrExecutionTimeout marks a satellite run canceled because it exceeded
	// the host's configured MaxExecutionDuration ceiling (#12854).
	ErrExecutionTimeout = errors.New("extension execution timeout exceeded")
	// ErrStdoutLimitExceeded marks a satellite result whose stdout exceeded the
	// configured byte cap.
	ErrStdoutLimitExceeded = errors.New("extension stdout limit exceeded")
	// ErrScopeQueryResolve marks a failure while resolving claim scope queries.
	ErrScopeQueryResolve = errors.New("resolve scope queries for claim")
	// ErrDerivedTargetResolve marks a failure while resolving a derived target.
	ErrDerivedTargetResolve = errors.New("resolve derived target for claim")
	// ErrScopeCursorRead marks a failure while reading a scope's durable cursor
	// from ScopeCursorStore before satellite launch.
	ErrScopeCursorRead = errors.New("read scope cursor for claim")
	// ErrRunnerConfig marks an invalid host runner configuration (missing command
	// or unpinned OCI artifact reference).
	ErrRunnerConfig = errors.New("extension runner configuration invalid")
	// ErrEncodeRequest marks a failure while marshaling the JSON request for stdin.
	ErrEncodeRequest = errors.New("encode extension request")
	// ErrDecodeResult marks a failure while decoding the satellite JSON stdout.
	ErrDecodeResult = errors.New("decode extension result")
	// ErrProcessLaunch marks a local process-runner execution or spawn failure.
	ErrProcessLaunch = errors.New("extension process failed")
	// ErrOCILaunch marks an OCI-runner execution or spawn failure.
	ErrOCILaunch = errors.New("extension oci adapter failed")
	// ErrCommitPolicy marks an unexpected host commit-policy failure.
	ErrCommitPolicy = errors.New("extension commit policy failed")
)

// Bounded closed host failure reason tokens logged on "component extension result"
// and mapped into FailureOperation tokens for launch_failure claims. Every value
// is a short lowercase snake_case identifier carrying no scope, instance, URL,
// or raw satellite stderr text.
const (
	HostFailureReasonExpiredDispatchLease = "expired_dispatch_lease"
	HostFailureReasonExecutionTimeout     = "execution_timeout"
	HostFailureReasonClaimLeaseLost       = "claim_lease_lost"
	HostFailureReasonContextDeadline      = "context_deadline_exceeded"
	HostFailureReasonContextCanceled      = "context_canceled"
	HostFailureReasonProcessExit          = "process_exit_error"
	HostFailureReasonProcessSpawn         = "process_spawn_error"
	HostFailureReasonOCIAdapter           = "oci_adapter_error"
	HostFailureReasonStdoutLimitExceeded  = "stdout_limit_exceeded"
	HostFailureReasonEmptyStdout          = "empty_stdout"
	HostFailureReasonDecodeResult         = "decode_result_failed"
	HostFailureReasonEncodeRequest        = "encode_request_failed"
	HostFailureReasonRunnerConfig         = "runner_config_invalid"
	HostFailureReasonScopeQueryResolve    = "scope_query_resolve_failed"
	HostFailureReasonDerivedTargetResolve = "derived_target_resolve_failed"
	HostFailureReasonScopeCursorRead      = "scope_cursor_read_failed"
	// #nosec G101 -- bounded failure reason identifier, not a credential.
	HostFailureReasonTokenMint         = "token_mint_failed"
	HostFailureReasonCommitPolicy      = "commit_policy_failed"
	HostFailureReasonStatusRecord      = "status_record_failed"
	HostFailureReasonSourceStateRecord = "source_state_record_failed"
	HostFailureReasonInvalidClaim      = "invalid_claim"
	HostFailureReasonInvalidResult     = "invalid_result"
	HostFailureReasonIdentityMismatch  = "identity_mismatch"
	HostFailureReasonFactQuotaExceeded = "fact_quota_exceeded"
	HostFailureReasonUnknown           = "host_error"
)

// Host failure classes. The host also writes FailureClassSourceStateRecord
// (claim_outcome.go) when a completed claim's source-state attempt row cannot
// be recorded; status/collector extensionHostFailureClasses lists every one.
const (
	// FailureClassInvalidClaim marks corrupt or unsupported host claim input.
	FailureClassInvalidClaim = "invalid_claim"
	// FailureClassInvalidResult marks SDK output rejected before fact commit.
	FailureClassInvalidResult = "invalid_result"
	// FailureClassIdentityMismatch marks output for a different claim identity.
	FailureClassIdentityMismatch = "identity_mismatch"
	// FailureClassLaunchFailure marks host-side extension launch failure.
	FailureClassLaunchFailure = "launch_failure"
	// FailureClassStatusRecord marks host failure while recording SDK status.
	FailureClassStatusRecord = "status_record"
)

// MaxRetryAfterDelay caps the provider retry delay an extension can request
// through status.retry_after_seconds on a retryable result. The SDK only
// requires the value to be non-negative, so without a cap one result could
// hide its work item for years (or overflow time.Duration) while the claim
// row still counts the attempt. One hour matches the GitHub App token-mint
// Retry-After cap; a provider that needs longer is retried hourly until its
// attempt budget runs out.
const MaxRetryAfterDelay = time.Hour

var failureClassPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,95}$`)

type extensionFailure struct {
	class    string
	reason   string
	terminal bool
	// retryAfter is the provider-requested delay before the next attempt,
	// already clamped to MaxRetryAfterDelay. Zero means no request.
	retryAfter time.Duration
	// elapsed records the wall-clock execution duration of an aborted launch
	// (execution timeout, lease loss, or cancellation) for structured logging.
	elapsed time.Duration
	cause   error
}

// processLaunchError wraps a ProcessRunner or OCIRunner execution error with
// safe, bounded numeric metadata (exit code and stderr byte counts) while
// preserving the underlying error chain for errors.Is / errors.As.
type processLaunchError struct {
	adapter         string
	exitCode        int
	stderrBytes     int
	stderrTruncated bool
	cause           error
}

func newProcessLaunchError(adapter string, cause error, stderrBytes int, stderrTruncated bool) *processLaunchError {
	var exitCode int
	var exitErr *exec.ExitError
	if errors.As(cause, &exitErr) {
		exitCode = exitErr.ExitCode()
	}
	return &processLaunchError{
		adapter:         adapter,
		exitCode:        exitCode,
		stderrBytes:     stderrBytes,
		stderrTruncated: stderrTruncated,
		cause:           cause,
	}
}

func (e *processLaunchError) Error() string {
	prefix := "extension process failed"
	if e.adapter == "oci" {
		prefix = "extension oci adapter failed"
	}
	return fmt.Sprintf(
		"%s: %v (stderr_bytes=%d stderr_truncated=%t)",
		prefix,
		e.cause,
		e.stderrBytes,
		e.stderrTruncated,
	)
}

func (e *processLaunchError) Unwrap() []error {
	sentinel := ErrProcessLaunch
	if e.adapter == "oci" {
		sentinel = ErrOCILaunch
	}
	return []error{sentinel, e.cause}
}

// stdoutLimitExceededFailure reports a satellite result that does not fit
// one runner call. Oversize is deterministic for identical inputs — retrying
// the same claim reproduces the same bytes — so the verdict is terminal
// instead of burning the attempt budget on retryable launch failures
// (eshu-hq/eshu#9635). The message carries byte counts and remediation
// names only; no payload bytes ever reach it.
func stdoutLimitExceededFailure(limit, observed int64) extensionFailure {
	return extensionFailure{
		class:    FailureClassLaunchFailure,
		reason:   HostFailureReasonStdoutLimitExceeded,
		terminal: true,
		cause: fmt.Errorf(
			"%w: observed_bytes=%d limit_bytes=%d: satellite result does not fit one call; use a v1alpha3 paged satellite, raise stdout_limit_bytes under process (process runner) or oci (OCI runner), or narrow the claim scope (for example fewer allowed_services)",
			ErrStdoutLimitExceeded,
			observed,
			limit,
		),
	}
}

func (e extensionFailure) Error() string {
	if e.cause == nil {
		return "collector extension failure: " + e.class
	}
	return "collector extension failure: " + e.class + ": " + e.cause.Error()
}

func (e extensionFailure) Unwrap() error {
	return e.cause
}

// FailureClass returns the workflow failure class for ClaimedService.
func (e extensionFailure) FailureClass() string {
	return e.class
}

// FailureReason returns the bounded closed reason describing a host-side
// failure cause, safe for structured logs and telemetry.
func (e extensionFailure) FailureReason() string {
	if e.reason != "" {
		return e.reason
	}
	return classifyHostFailureReason(e.class, e.cause)
}

// FailureOperation returns an actionable bounded snake_case operation token for
// host-side launch_failure verdicts so workflow_work_items.last_failure_operation
// and collector status detail surface the underlying launch cause (including
// when attempt_budget_exhausted escalates the claim to terminal) instead of the
// generic collect_failure fallback. Non-launch failures return "" to preserve
// existing claim-stage fallback semantics.
func (e extensionFailure) FailureOperation() string {
	if e.class != FailureClassLaunchFailure {
		return ""
	}
	reason := e.FailureReason()
	if reason == "" || reason == HostFailureReasonUnknown {
		return FailureClassLaunchFailure
	}
	return "launch_" + reason
}

// TerminalFailure reports whether ClaimedService should stop retrying.
func (e extensionFailure) TerminalFailure() bool {
	return e.terminal
}

// classifyHostFailureReason maps a host verdict's class and wrapped cause chain
// onto the closed HostFailureReason* vocabulary without inspecting raw strings.
func classifyHostFailureReason(class string, cause error) string {
	switch class {
	case FailureClassInvalidClaim:
		return HostFailureReasonInvalidClaim
	case FailureClassInvalidResult:
		return HostFailureReasonInvalidResult
	case FailureClassIdentityMismatch:
		return HostFailureReasonIdentityMismatch
	case FailureClassStatusRecord:
		return HostFailureReasonStatusRecord
	case FailureClassSourceStateRecord:
		return HostFailureReasonSourceStateRecord
	}
	switch {
	case errors.Is(cause, ErrDispatchLeaseExpired):
		return HostFailureReasonExpiredDispatchLease
	case errors.Is(cause, ErrStdoutLimitExceeded):
		return HostFailureReasonStdoutLimitExceeded
	case errors.Is(cause, collector.ErrClaimLeaseLost):
		return HostFailureReasonClaimLeaseLost
	case errors.Is(cause, ErrExecutionTimeout):
		return HostFailureReasonExecutionTimeout
	case errors.Is(cause, context.DeadlineExceeded):
		return HostFailureReasonContextDeadline
	case errors.Is(cause, context.Canceled):
		return HostFailureReasonContextCanceled
	case errors.Is(cause, ErrDerivedTargetResolve):
		return HostFailureReasonDerivedTargetResolve
	case errors.Is(cause, ErrScopeQueryResolve):
		return HostFailureReasonScopeQueryResolve
	case errors.Is(cause, ErrScopeCursorRead):
		return HostFailureReasonScopeCursorRead
	case errors.Is(cause, ErrRunnerConfig):
		return HostFailureReasonRunnerConfig
	case errors.Is(cause, ErrEncodeRequest):
		return HostFailureReasonEncodeRequest
	case errors.Is(cause, ErrDecodeResult):
		if errors.Is(cause, io.EOF) {
			return HostFailureReasonEmptyStdout
		}
		return HostFailureReasonDecodeResult
	case errors.Is(cause, ErrCommitPolicy):
		return HostFailureReasonCommitPolicy
	case errors.Is(cause, ErrOCILaunch):
		return HostFailureReasonOCIAdapter
	case errors.Is(cause, ErrProcessLaunch):
		var exitErr *exec.ExitError
		if errors.As(cause, &exitErr) {
			return HostFailureReasonProcessExit
		}
		return HostFailureReasonProcessSpawn
	}
	var exitErr *exec.ExitError
	if errors.As(cause, &exitErr) {
		return HostFailureReasonProcessExit
	}
	var execErr *exec.Error
	var pathErr *os.PathError
	if errors.As(cause, &execErr) || errors.As(cause, &pathErr) {
		return HostFailureReasonProcessSpawn
	}
	return HostFailureReasonUnknown
}

// RetryAfterDelay returns the provider-requested retry delay.
// ClaimedService uses ClaimRetryDelayForAttempt
// (min(max(PollInterval*2^(attempt-1), this), 1h)) as the re-queue delay of a
// retryable claim, and none once the claim's attempt budget is spent (#10791,
// #12476). It is the largest status.retry_after_seconds on the result, clamped
// to MaxRetryAfterDelay, or zero when the result requested none.
func (e extensionFailure) RetryAfterDelay() time.Duration {
	return e.retryAfter
}

// retryAfterFromStatuses returns the largest retry_after_seconds across the
// result's statuses as a duration clamped to MaxRetryAfterDelay. The clamp is
// applied in seconds before the multiply so no int value can overflow
// time.Duration.
func retryAfterFromStatuses(result sdkcollector.Result) time.Duration {
	largest := 0
	for _, status := range result.Statuses {
		largest = max(largest, status.RetryAfterSeconds)
	}
	if largest <= 0 {
		return 0
	}
	if capSeconds := int(MaxRetryAfterDelay / time.Second); largest > capSeconds {
		return MaxRetryAfterDelay
	}
	return time.Duration(largest) * time.Second
}

// maxRejectedPrefixBytes caps the recognizable fragment a bounded rejection
// error may carry. The fragment stays within the failure-class alphabet, so a
// hostile value cannot smuggle control characters, quotes, or newlines into
// logs or stored failure messages through the error.
const maxRejectedPrefixBytes = 16

// describeRejectedValue renders a bounded description of an
// extension-supplied value the host refused: its byte length plus a short
// prefix drawn only from the failure-class alphabet ([a-z0-9._-]). The raw
// value never reaches the error, so an over-long or hostile value cannot flow
// into operator logs or the stored failure message. A short value made
// entirely of alphabet characters may appear verbatim in the prefix, but that
// fragment is itself bounded (at most maxRejectedPrefixBytes bytes from the
// allowed alphabet).
func describeRejectedValue(value string) string {
	var prefix []byte
	for i := 0; i < len(value) && len(prefix) < maxRejectedPrefixBytes; i++ {
		c := value[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-' {
			prefix = append(prefix, c)
		}
	}
	return fmt.Sprintf("%d bytes, prefix %q", len(value), prefix)
}

// ValidateBoundedStatuses rejects collector status entries whose failure_class is not a bounded identifier.
func ValidateBoundedStatuses(result sdkcollector.Result) error {
	for _, status := range result.Statuses {
		failureClass := strings.TrimSpace(status.FailureClass)
		if failureClass == "" {
			continue
		}
		if failureClass != status.FailureClass || !failureClassPattern.MatchString(failureClass) {
			return fmt.Errorf("status.failure_class is not bounded (%s)", describeRejectedValue(status.FailureClass))
		}
	}
	return nil
}

func failureClassFromStatus(result sdkcollector.Result, fallback string) string {
	for _, status := range result.Statuses {
		if status.Class == sdkcollector.StatusFailure {
			if value := strings.TrimSpace(status.FailureClass); value != "" {
				return value
			}
		}
	}
	return fallback
}

// classifyExecutionAbort distinguishes claim lease-loss cancellation, host
// MaxExecutionDuration timeout, legacy/parent context deadline exceeded, and
// external cancellation after a satellite run returns an error (#12854).
// Terminal or non-launch verdicts (such as invalid_result, identity_mismatch,
// or stdout_limit_exceeded) are never overwritten.
func (s *Source) classifyExecutionAbort(
	ctx context.Context,
	runCtx context.Context,
	item workflow.WorkItem,
	elapsed time.Duration,
	err error,
) (extensionFailure, bool) {
	var existing extensionFailure
	if errors.As(err, &existing) && (existing.terminal || existing.class != FailureClassLaunchFailure) {
		return extensionFailure{}, false
	}
	baseErr := err
	if errors.As(err, &existing) && existing.cause != nil {
		baseErr = existing.cause
	}
	if errors.Is(baseErr, collector.ErrClaimLeaseLost) ||
		(errors.Is(baseErr, context.Canceled) && errors.Is(context.Cause(ctx), collector.ErrClaimLeaseLost)) {
		parentCause := context.Cause(ctx)
		if !errors.Is(parentCause, collector.ErrClaimLeaseLost) {
			parentCause = baseErr
		}
		s.recordExecutionAbort(ctx, item, HostFailureReasonClaimLeaseLost, elapsed)
		cause := fmt.Errorf("%w: extension canceled after claim lease loss (elapsed_seconds=%.3f)", parentCause, elapsed.Seconds())
		if baseErr != nil && !errors.Is(parentCause, baseErr) {
			cause = fmt.Errorf("%w: %w", cause, baseErr)
		}
		return extensionFailure{
			class:   FailureClassLaunchFailure,
			reason:  HostFailureReasonClaimLeaseLost,
			elapsed: elapsed,
			cause:   cause,
		}, true
	}
	if errors.Is(baseErr, ErrExecutionTimeout) ||
		(errors.Is(baseErr, context.DeadlineExceeded) && errors.Is(context.Cause(runCtx), ErrExecutionTimeout) && ctx.Err() == nil) {
		s.recordExecutionAbort(ctx, item, HostFailureReasonExecutionTimeout, elapsed)
		return extensionFailure{
			class:   FailureClassLaunchFailure,
			reason:  HostFailureReasonExecutionTimeout,
			elapsed: elapsed,
			cause: fmt.Errorf(
				"%w: %w (elapsed_seconds=%.3f max_execution_seconds=%.3f)",
				ErrExecutionTimeout,
				context.DeadlineExceeded,
				elapsed.Seconds(),
				s.maxExecutionDuration.Seconds(),
			),
		}, true
	}
	if errors.Is(baseErr, context.DeadlineExceeded) {
		s.recordExecutionAbort(ctx, item, HostFailureReasonContextDeadline, elapsed)
		return extensionFailure{
			class:   FailureClassLaunchFailure,
			reason:  HostFailureReasonContextDeadline,
			elapsed: elapsed,
			cause:   baseErr,
		}, true
	}
	if errors.Is(baseErr, context.Canceled) {
		s.recordExecutionAbort(ctx, item, HostFailureReasonContextCanceled, elapsed)
		return extensionFailure{
			class:   FailureClassLaunchFailure,
			reason:  HostFailureReasonContextCanceled,
			elapsed: elapsed,
			cause:   baseErr,
		}, true
	}
	return extensionFailure{}, false
}

func (s *Source) recordExecutionAbort(ctx context.Context, item workflow.WorkItem, reason string, elapsed time.Duration) {
	kind := unknownCollectorKind
	if _, ok := s.collectorKinds[item.CollectorKind]; ok {
		kind = string(item.CollectorKind)
	}
	if s.instruments != nil && s.instruments.ExtensionExecutionAborts != nil {
		s.instruments.ExtensionExecutionAborts.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrCollectorKind(kind),
			telemetry.AttrReason(reason),
		))
	}
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		attrs := []attribute.KeyValue{
			attribute.String("failure_reason", reason),
			attribute.Float64("elapsed_seconds", elapsed.Seconds()),
		}
		if reason == HostFailureReasonExecutionTimeout && s.maxExecutionDuration > 0 {
			attrs = append(attrs, attribute.Float64("max_execution_seconds", s.maxExecutionDuration.Seconds()))
		}
		span.AddEvent("extensionhost.execution_aborted", trace.WithAttributes(attrs...))
	}
}
