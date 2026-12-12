// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"log/slog"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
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
// Every lookup also tries the canonical finding service, so a source the graph
// lists under the legacy "inspector" token is covered by inspector2 evidence.
func (c batchServiceCoverage) retractionReason(service string) string {
	key := coverageKey(service)
	_, literalFacts := c.factServices[service]
	_, canonicalFacts := c.factServices[key]
	if literalFacts || canonicalFacts {
		return coverageReasonFacts
	}
	if c.controlPlane.hasService(key) {
		return coverageReasonControlPlane
	}
	if _, ok := c.warningServices[key]; ok {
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

// taCoverageReason names the strongest evidence that covered Trusted
// Advisor checks in this generation, ranking TA facts above a
// trustedadvisor control-plane fact, then a covering TA warning, then the
// trustedadvisor slice, matching retractionReason for finding services.
func (c batchServiceCoverage) taCoverageReason() string {
	if c.hasTAChecks || c.hasTAResources {
		return coverageReasonFacts
	}
	if c.controlPlane.hasService("trustedadvisor") {
		return coverageReasonControlPlane
	}
	if c.hasTAWarning {
		return coverageReasonWarning
	}
	if c.serviceSlice == "trustedadvisor" {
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
		warning := coverage.warningServices[coverageKey(service)]
		attrs = append(attrs,
			slog.String("warning_kind", warning.warningKind),
			slog.String("error_class", warning.errorClass),
		)
	}
	slog.InfoContext(ctx, "cloud security finding source retracted", attrs...)
}

// coverageKey maps a listed source service to the key the control-plane and
// warning coverage sets use: the canonical finding service when it names one
// (the legacy "inspector" token is inspector2), otherwise the service as given.
func coverageKey(service string) string {
	if canonical, ok := secfinding.WarningCoverageService(service); ok {
		return canonical
	}
	return service
}
