// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/incident"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// PartialReasonObservabilityReadFailed marks a response whose observability
	// section could not be read; the graph trace in the same response is whole.
	PartialReasonObservabilityReadFailed = "observability_read_failed"
	// PartialReasonIncidentsReadFailed marks a response whose incidents section
	// could not be read; the graph trace in the same response is whole.
	PartialReasonIncidentsReadFailed = "incidents_read_failed"
)

// observabilitySection reads bounded observability assets and OBSERVED_CALLS
// for repoID. A read failure is recorded on span, logged as a structured
// warning, and reported through the returned partial reason; it never fails
// the graph trace.
func observabilitySection(
	ctx context.Context,
	span trace.Span,
	logger *slog.Logger,
	enricher obsassets.ObservabilityEnricher,
	repoID string,
	access querycontract.RepositoryAccessFilter,
) (section obsassets.EnrichmentSection, partialReason string) {
	section, err := enricher.ForRepository(ctx, repoID, obsassets.GrantFromAccess(access))
	span.SetAttributes(
		attribute.String("eshu.observability.status", string(section.Status)),
		attribute.Int("eshu.observability.count", section.Count),
	)
	if err != nil {
		span.RecordError(err)
		if logger != nil {
			logger.WarnContext(ctx, "deployed infrastructure observability enrichment failed",
				telemetry.FailureClassAttr(PartialReasonObservabilityReadFailed),
				"repo_id", repoID,
				"error", err.Error(),
			)
		}
		return section, PartialReasonObservabilityReadFailed
	}
	return section, ""
}

// incidentsSection reads bounded PagerDuty services, escalation policies,
// redacted on-call schedules, and recent incidents for repoID. A read failure
// is recorded on span, logged as a structured warning, and reported through
// the returned partial reason; it never fails the graph trace.
func incidentsSection(
	ctx context.Context,
	span trace.Span,
	logger *slog.Logger,
	enricher incident.FleetEnricher,
	repoID string,
	access querycontract.RepositoryAccessFilter,
) (section incident.FleetEnrichmentSection, partialReason string) {
	section, err := enricher.ForRepository(ctx, repoID, incident.FleetGrantFromAccess(access))
	span.SetAttributes(
		attribute.String("eshu.incidents.status", string(section.Status)),
		attribute.Int("eshu.incidents.count", section.Count),
	)
	if err != nil {
		span.RecordError(err)
		if logger != nil {
			logger.WarnContext(ctx, "deployed infrastructure incidents enrichment failed",
				telemetry.FailureClassAttr(PartialReasonIncidentsReadFailed),
				"repo_id", repoID,
				"error", err.Error(),
			)
		}
		return section, PartialReasonIncidentsReadFailed
	}
	return section, ""
}
