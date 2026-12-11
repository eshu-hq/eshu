// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"log/slog"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Coverage reasons say why a source service's findings were retracted.
const (
	coverageReasonFacts           = "facts"
	coverageReasonControlPlane    = "control_plane"
	coverageReasonWarning         = "warning"
	coverageReasonSlice           = "slice"
	coverageReasonEmptyGeneration = "empty_generation"
	coverageReasonAbsent          = "absent"
)

// retractionReason names the strongest evidence that covered service in this
// generation: finding or posture facts, then a control-plane resource, then an
// aws_warning, then the scope's service slice. A service with none of those was
// listed from the graph: empty_generation when the generation has no evidence
// at all, absent when it has evidence but names nothing for the service.
func (c batchServiceCoverage) retractionReason(service string) string {
	if _, ok := c.factServices[service]; ok {
		return coverageReasonFacts
	}
	if c.controlPlane.hasService(service) {
		return coverageReasonControlPlane
	}
	if _, ok := c.warningServices[service]; ok {
		return coverageReasonWarning
	}
	if serviceMatchesSlice(service, c.serviceSlice) {
		return coverageReasonSlice
	}
	if c.emptyGeneration {
		return coverageReasonEmptyGeneration
	}
	return coverageReasonAbsent
}

// logRetractedSourceService records one retracted source service: why it was
// covered, how many of its findings stayed active, and, when a warning covered
// it, which warning.
func logRetractedSourceService(
	ctx context.Context,
	intent reducercontract.Intent,
	coverage batchServiceCoverage,
	service string,
	activeFindings int,
) {
	reason := coverage.retractionReason(service)
	attrs := []any{
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(reducercontract.DomainCloudSecurityFindingMaterialization)),
		slog.String("source_service", service),
		slog.String("coverage_reason", reason),
		slog.Int("active_findings", activeFindings),
	}
	if reason == coverageReasonWarning {
		warning := coverage.warningServices[service]
		attrs = append(attrs,
			slog.String("warning_kind", warning.warningKind),
			slog.String("error_class", warning.errorClass),
		)
	}
	slog.InfoContext(ctx, "cloud security finding source retracted", attrs...)
}
