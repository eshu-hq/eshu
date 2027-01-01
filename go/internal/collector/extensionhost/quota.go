// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// FactQuotaExceededError reports a generation that would emit more facts
// than spec.quotas.maxFactsPerGeneration allows. Callers match it with
// errors.As; the host wraps it with %w and commits zero facts.
type FactQuotaExceededError struct {
	Limit    int
	Observed int
}

func (e *FactQuotaExceededError) Error() string {
	if e == nil {
		return "fact quota exceeded"
	}
	return fmt.Sprintf("fact quota exceeded: observed %d facts, limit %d", e.Observed, e.Limit)
}

func (s *Source) factQuotaLimit() (int, bool) {
	return s.manifest.Spec.Quotas.Resolve(s.quotaOverride).FactsPerGenerationLimit()
}

func (s *Source) enforceFactQuota(ctx context.Context, collectorKind scope.CollectorKind, observed int) error {
	limit, ok := s.factQuotaLimit()
	if !ok || observed <= limit {
		return nil
	}
	err := &FactQuotaExceededError{Limit: limit, Observed: observed}
	s.recordFactQuotaAbort(ctx, collectorKind, err)
	return extensionFailure{
		class:    FailureClassInvalidResult,
		reason:   HostFailureReasonFactQuotaExceeded,
		terminal: true,
		cause:    fmt.Errorf("%w", err),
	}
}

func (s *Source) enforceResultFactQuota(ctx context.Context, item workflow.WorkItem, result sdkcollector.Result) error {
	return s.enforceFactQuota(ctx, item.CollectorKind, len(result.Facts))
}

func (s *Source) recordFactQuotaAbort(ctx context.Context, collectorKind scope.CollectorKind, quotaErr *FactQuotaExceededError) {
	kind := unknownCollectorKind
	if _, ok := s.collectorKinds[collectorKind]; ok {
		kind = string(collectorKind)
	}
	slog.WarnContext(ctx, "component extension fact quota exceeded",
		"collector_kind", kind,
		"quota_limit", quotaErr.Limit,
		"quota_observed", quotaErr.Observed,
	)
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		span.AddEvent("extensionhost.fact_quota_exceeded", trace.WithAttributes(
			attribute.Int("quota_limit", quotaErr.Limit),
			attribute.Int("quota_observed", quotaErr.Observed),
		))
	}
	if s.instruments != nil && s.instruments.ComponentExtensionFactQuotaAborts != nil {
		s.instruments.ComponentExtensionFactQuotaAborts.Add(ctx, 1, metric.WithAttributes(
			attribute.String("collector_kind", kind),
		))
	}
}
