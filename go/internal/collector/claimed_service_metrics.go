// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector/sdk"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const (
	claimThrottleOutcomeRetryAfterHonored = "retry_after_honored"
	claimThrottleOutcomePollBackoff       = "poll_backoff"
	claimLeaseLostOutcomeFenced           = "fenced"
	claimLeaseLostOutcomeHeartbeatError   = "heartbeat_error"
)

func (s ClaimedService) recordWorkflowClaimWait(ctx context.Context, item workflow.WorkItem) {
	if s.Instruments == nil {
		return
	}
	reference := item.VisibleAt
	if reference.IsZero() {
		reference = item.CreatedAt
	}
	if reference.IsZero() {
		return
	}
	wait := s.now().Sub(reference.UTC()).Seconds()
	if wait < 0 {
		wait = 0
	}
	attrs := metric.WithAttributes(
		telemetry.AttrSourceSystem(item.SourceSystem),
		telemetry.AttrCollectorKind(string(item.CollectorKind)),
		telemetry.AttrClaimPriority(item.ClaimPriority),
	)
	if s.Instruments.WorkflowClaimWaitDuration != nil {
		s.Instruments.WorkflowClaimWaitDuration.Record(ctx, wait, attrs)
	}
	if s.Instruments.WorkflowFairClaimsTotal != nil {
		s.Instruments.WorkflowFairClaimsTotal.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrCollectorKind(string(item.CollectorKind)),
			telemetry.AttrClaimPriority(item.ClaimPriority),
		))
	}
	if s.CollectorKind == scope.CollectorTerraformState && s.Instruments.TerraformStateClaimWaitDuration != nil {
		s.Instruments.TerraformStateClaimWaitDuration.Record(ctx, wait, attrs)
	}
}

// recordClaimRunDuration records the wall time of one claimed-service
// processing cycle (processClaimed) in seconds, labeled by collector_kind,
// source_system, and a bounded outcome token. It must be called on every
// return path — callers use a deferred wrapper (recordClaimRunDurationDeferred)
// so no cycle is silently dropped.
//
// Concurrency safety: metric.Float64Histogram.Record is safe for concurrent
// callers per the OTEL Go SDK specification. The startedAt and outcome values
// are call-local (stack frame), so N concurrent workers never share mutable
// state through this function.
func (s ClaimedService) recordClaimRunDuration(
	ctx context.Context,
	item workflow.WorkItem,
	startedAt time.Time,
	outcome string,
) {
	if s.Instruments == nil || s.Instruments.WorkflowClaimRunDuration == nil {
		return
	}
	elapsed := s.now().Sub(startedAt).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	s.Instruments.WorkflowClaimRunDuration.Record(ctx, elapsed, metric.WithAttributes(
		telemetry.AttrCollectorKind(string(s.CollectorKind)),
		telemetry.AttrSourceSystem(item.SourceSystem),
		telemetry.AttrOutcome(outcome),
	))
}

// recordClaimFactsEmitted records the number of facts emitted in a successful
// claimed-service run, labeled by collector_kind and source_system.
// CollectedGeneration.FactCount() returns the exact streamed count here because
// the metric is recorded only on the success path (after the Facts channel has
// been drained), and the count is accumulated as facts stream, so no extra scan
// or IO is introduced to obtain it.
//
// Only called on the success path (after commitCollected returns nil). Unchanged,
// released, and failed runs contribute zero facts and are not counted here —
// they are visible via the outcome label on WorkflowClaimRunDuration.
//
// Concurrency safety: metric.Int64Counter.Add is safe for concurrent callers.
func (s ClaimedService) recordClaimFactsEmitted(
	ctx context.Context,
	item workflow.WorkItem,
	collected CollectedGeneration,
) {
	if s.Instruments == nil || s.Instruments.WorkflowClaimFactsEmitted == nil {
		return
	}
	count := int64(collected.FactCount())
	if count <= 0 {
		return
	}
	s.Instruments.WorkflowClaimFactsEmitted.Add(ctx, count, metric.WithAttributes(
		telemetry.AttrCollectorKind(string(s.CollectorKind)),
		telemetry.AttrSourceSystem(item.SourceSystem),
	))
}

// recordClaimDispatchLease records the granted lease seconds remaining when a
// claimed-service run dispatches its satellite (eshu-hq/eshu#9205), labeled by
// collector_kind and source_system. The granted value is the dispatch
// heartbeat's ObservedAt plus the mutation lease duration: the exact DB lease
// the store just wrote. When the incoming snapshot lease was already past,
// the satellite would have failed closed on it, so that detection logs at
// warn with the stale skew in seconds for 3 AM diagnosis.
//
// Concurrency safety: metric.Float64Histogram.Record is safe for concurrent
// callers; all inputs are call-local.
func (s ClaimedService) recordClaimDispatchLease(
	ctx context.Context,
	item workflow.WorkItem,
	granted time.Time,
) {
	now := s.now()
	if stale := now.Sub(item.LeaseExpiresAt).Seconds(); stale > 0 && s.Logger != nil {
		s.Logger.WarnContext(ctx, "claim dispatch re-stamped stale lease",
			"collector_kind", string(s.CollectorKind),
			"source_system", item.SourceSystem,
			"stale_skew_seconds", stale,
		)
	}
	if s.Instruments == nil || s.Instruments.WorkflowClaimDispatchLeaseRemaining == nil {
		return
	}
	remaining := granted.Sub(now).Seconds()
	if remaining < 0 {
		remaining = 0
	}
	s.Instruments.WorkflowClaimDispatchLeaseRemaining.Record(ctx, remaining, metric.WithAttributes(
		telemetry.AttrCollectorKind(string(s.CollectorKind)),
		telemetry.AttrSourceSystem(item.SourceSystem),
	))
}

// recordAttemptBudgetExhausted records one retryable claim escalated to terminal
// because the work item exhausted its bounded retry budget, labeled by
// collector_kind and source_system.
func (s ClaimedService) recordAttemptBudgetExhausted(ctx context.Context, item workflow.WorkItem) {
	if s.Instruments == nil || s.Instruments.WorkflowClaimAttemptBudgetExhausted == nil {
		return
	}
	s.Instruments.WorkflowClaimAttemptBudgetExhausted.Add(ctx, 1, metric.WithAttributes(
		telemetry.AttrCollectorKind(string(s.CollectorKind)),
		telemetry.AttrSourceSystem(item.SourceSystem),
	))
}

// recordClaimRetry records one retryable claim re-queue for the collector
// family, labeled by collector_kind, source_system, and failure_class. It uses
// only bounded labels so an operator can attribute retry pressure to a family
// and cause without high-cardinality provider targets, accounts, URLs, or
// instance identity.
func (s ClaimedService) recordClaimRetry(ctx context.Context, item workflow.WorkItem, failureClass string) {
	if s.Instruments == nil || s.Instruments.WorkflowClaimRetries == nil {
		return
	}
	s.Instruments.WorkflowClaimRetries.Add(ctx, 1, metric.WithAttributes(
		telemetry.AttrCollectorKind(string(s.CollectorKind)),
		telemetry.AttrSourceSystem(item.SourceSystem),
		telemetry.AttrFailureClass(failureClass),
	))
}

// recordProviderThrottle records one provider-backpressure outcome for the
// collector family when a retryable failure is provider rate-limiting or
// carries a provider Retry-After delay. The outcome distinguishes a honored
// provider Retry-After from a default poll backoff so an operator can tell
// provider-driven pacing from local backoff.
func (s ClaimedService) recordProviderThrottle(ctx context.Context, item workflow.WorkItem, failureClass string, err error) {
	if s.Instruments == nil || s.Instruments.WorkflowClaimProviderThrottles == nil {
		return
	}
	if !isProviderThrottle(failureClass, err) {
		return
	}
	s.Instruments.WorkflowClaimProviderThrottles.Add(ctx, 1, metric.WithAttributes(
		telemetry.AttrCollectorKind(string(s.CollectorKind)),
		telemetry.AttrSourceSystem(item.SourceSystem),
		telemetry.AttrOutcome(s.providerThrottleOutcome(err)),
	))
}

// recordClaimLeaseAge records how long the active claim has been held at the
// current heartbeat, labeled by collector_kind and source_system. A lease age
// trending toward the lease TTL is the operator signal that a collector family
// is stalling under load before the lease is reaped.
func (s ClaimedService) recordClaimLeaseAge(ctx context.Context, item workflow.WorkItem, ageSeconds float64) {
	if s.Instruments == nil || s.Instruments.WorkflowClaimLeaseAge == nil {
		return
	}
	if ageSeconds < 0 {
		ageSeconds = 0
	}
	s.Instruments.WorkflowClaimLeaseAge.Record(ctx, ageSeconds, metric.WithAttributes(
		telemetry.AttrCollectorKind(string(s.CollectorKind)),
		telemetry.AttrSourceSystem(item.SourceSystem),
	))
}

// recordClaimLeaseLost records a failed background heartbeat renewal that
// triggered active claim cancellation (#12854). Labels and log attributes stay
// strictly bounded (collector_kind, source_system, outcome, lease_age_seconds,
// fenced) with no scope, claim, owner, or URL values.
func (s ClaimedService) recordClaimLeaseLost(
	ctx context.Context,
	runSpan trace.Span,
	item workflow.WorkItem,
	leaseAgeSeconds float64,
	fenced bool,
) {
	outcome := claimLeaseLostOutcomeHeartbeatError
	if fenced {
		outcome = claimLeaseLostOutcomeFenced
	}
	if s.Instruments != nil && s.Instruments.WorkflowClaimLeaseLost != nil {
		s.Instruments.WorkflowClaimLeaseLost.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrCollectorKind(string(s.CollectorKind)),
			telemetry.AttrSourceSystem(item.SourceSystem),
			telemetry.AttrOutcome(outcome),
		))
	}
	if runSpan != nil && runSpan.IsRecording() {
		runSpan.AddEvent("claim.lease_lost", trace.WithAttributes(
			attribute.Float64("lease_age_seconds", leaseAgeSeconds),
			attribute.Bool("fenced", fenced),
			attribute.String("outcome", outcome),
		))
	}
	if s.Logger != nil {
		s.Logger.WarnContext(ctx, "claim heartbeat failed; canceling active claim",
			"collector_kind", string(s.CollectorKind),
			"source_system", item.SourceSystem,
			"outcome", outcome,
			"fenced", fenced,
			"lease_age_seconds", leaseAgeSeconds,
		)
	}
}

// recordClaimHeartbeatTransientFailure logs a bounded WARN when a non-fenced
// background heartbeat fails while the local lease deadline has not yet
// elapsed, so transient store or network blips remain visible without aborting
// an active claim prematurely (#12854).
func (s ClaimedService) recordClaimHeartbeatTransientFailure(
	ctx context.Context,
	item workflow.WorkItem,
	remainingSeconds float64,
	timedOut bool,
) {
	if s.Logger == nil {
		return
	}
	if remainingSeconds < 0 {
		remainingSeconds = 0
	}
	s.Logger.WarnContext(ctx, "claim heartbeat transient error; retrying before lease expiry",
		"collector_kind", string(s.CollectorKind),
		"source_system", item.SourceSystem,
		"lease_remaining_seconds", remainingSeconds,
		"timed_out", timedOut,
	)
}

// providerThrottleOutcome reports whether a retryable failure's backoff used a
// provider-supplied Retry-After delay or fell back to the local poll interval.
func (s ClaimedService) providerThrottleOutcome(err error) string {
	var retryAfter retryAfterFailure
	if errors.As(err, &retryAfter) && retryAfter.RetryAfterDelay() > s.PollInterval {
		return claimThrottleOutcomeRetryAfterHonored
	}
	return claimThrottleOutcomePollBackoff
}

// isProviderThrottle reports whether a retryable failure represents provider
// backpressure. It must NOT fire for ordinary retryable failures (5xx,
// transport errors, context deadlines): claim-aware SDK collectors wrap those
// in sdk.ProviderFailure, whose RetryAfterDelay() returns 0 when the provider
// gave no Retry-After, so an errors.As check alone would count every generic
// outage as throttling. A failure is throttling only when its class is an
// explicit rate-limited class, or when the provider supplied a positive
// Retry-After delay.
func isProviderThrottle(failureClass string, err error) bool {
	if failureClass == RegistryFailureRateLimited || failureClass == string(sdk.FailureRateLimited) {
		return true
	}
	var retryAfter retryAfterFailure
	return errors.As(err, &retryAfter) && retryAfter.RetryAfterDelay() > 0
}
