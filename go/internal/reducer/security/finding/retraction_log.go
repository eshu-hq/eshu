// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/reducer/aws/endpoint/join"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Coverage reasons say why a source service's findings or the posture set were
// retracted.
const (
	coverageReasonFacts           = "facts"
	coverageReasonControlPlane    = "control_plane"
	coverageReasonWarning         = "warning"
	coverageReasonServiceAttempt  = "service_attempt"
	coverageReasonSlice           = "slice"
	coverageReasonEmptyGeneration = "empty_generation"
	coverageReasonAbsent          = "absent"
	// coverageReasonPostureTruncated applies to postures only.
	coverageReasonPostureTruncated = "posture_truncated"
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
	if _, ok := c.succeededAttempts[key]; ok {
		return coverageReasonServiceAttempt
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
// trustedadvisor control-plane fact, then a covering TA warning. Its only
// caller logs under hasTAWarning, so slice, empty-generation, and absent
// reasons are unreachable here.
func (c batchServiceCoverage) taCoverageReason() string {
	if c.hasTAChecks || c.hasTAResources {
		return coverageReasonFacts
	}
	if c.controlPlane.hasService("trustedadvisor") {
		return coverageReasonControlPlane
	}
	return coverageReasonWarning
}

// postureRetractionReason names the strongest evidence that replaced the
// posture set. Only Inspector2 emits posture rows, so any posture fact is
// "facts". Inspector2 findings say nothing about postures, so they never count
// here. A cut posture read normally ranks below the slice, but it ranks above
// the slice when the generation has quarantined facts and no decoded
// evidence: the slice alone would not have replaced the set then, so the
// slice reason is skipped and the cut is the reason that did.
func (c batchServiceCoverage) postureRetractionReason() string {
	if c.hasPostures {
		return coverageReasonFacts
	}
	if c.controlPlane.hasService("inspector2") {
		return coverageReasonControlPlane
	}
	if _, ok := c.warningServices["inspector2"]; ok {
		return coverageReasonWarning
	}
	if _, ok := c.succeededAttempts["inspector2"]; ok {
		return coverageReasonServiceAttempt
	}
	_, blocked := c.nonSucceededAttempts["inspector2"]
	if c.serviceSlice == "inspector2" && !c.quarantinedWithoutDecodedEvidence() && !blocked {
		return coverageReasonSlice
	}
	if _, ok := c.postureCuts["inspector2"]; ok {
		return coverageReasonPostureTruncated
	}
	if c.emptyGeneration {
		return coverageReasonEmptyGeneration
	}
	return coverageReasonAbsent
}

// logRetractedPostures records one posture retraction: why the pass replaced
// the posture set, how many postures stayed active, and, when a warning covered
// inspector2, which warning. The record does not say any posture was deleted.
func logRetractedPostures(
	ctx context.Context,
	intent reducercontract.Intent,
	coverage batchServiceCoverage,
	activePostures int,
) {
	reason := coverage.postureRetractionReason()
	attrs := []any{
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(reducercontract.DomainCloudSecurityFindingMaterialization)),
		slog.String("source_service", "inspector2"),
		slog.String("coverage_reason", reason),
		slog.Int("active_postures", activePostures),
	}
	if reason == coverageReasonWarning {
		warning := coverage.warningServices["inspector2"]
		attrs = append(attrs,
			slog.String("warning_kind", warning.warningKind),
			slog.String("error_class", warning.errorClass),
		)
	}
	slog.InfoContext(ctx, "cloud vulnerability postures retracted", attrs...)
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

// logDelegatedFindingsAdmitted records one summary entry after graph writes
// succeed when an AWS-shaped pass materializes ACTIVE cloud_security_finding
// rows belonging to accounts other than the scope's own account. Counts only:
// per-account detail lives in finding contributions.
func logDelegatedFindingsAdmitted(
	ctx context.Context,
	intent reducercontract.Intent,
	rows []secfinding.Row,
) {
	scopeAcct, _, _, scopeIsAWS := join.ParseAWSScopeID(intent.ScopeID)
	if !scopeIsAWS {
		return
	}
	var memberAccounts map[string]struct{}
	delegatedFindings := 0
	for _, row := range rows {
		acct := strings.TrimSpace(row.AccountID)
		if acct != "" && acct != scopeAcct {
			if memberAccounts == nil {
				memberAccounts = make(map[string]struct{})
			}
			memberAccounts[acct] = struct{}{}
			delegatedFindings++
		}
	}
	if delegatedFindings == 0 {
		return
	}
	slog.InfoContext(
		ctx, "delegated cloud security findings admitted",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		log.Domain(string(reducercontract.DomainCloudSecurityFindingMaterialization)),
		slog.Int("delegated_member_accounts", len(memberAccounts)),
		slog.Int("delegated_findings", delegatedFindings),
	)
}

// setSpanAttributes names, on the pass's span, the services covered by an
// aws_warning, the services whose posture read was cut short, and the finding
// services covered by a succeeded aws_service_attempt.
func (c batchServiceCoverage) setSpanAttributes(ctx context.Context) {
	span := trace.SpanFromContext(ctx)
	if services := c.warningServiceNames(); len(services) > 0 {
		span.SetAttributes(attribute.StringSlice("warning_observed_services", services))
	}
	if services := c.postureCutNames(); len(services) > 0 {
		span.SetAttributes(attribute.StringSlice("posture_truncated_services", services))
	}
	if services := c.succeededAttemptNames(); len(services) > 0 {
		span.SetAttributes(attribute.StringSlice("attempt_observed_services", services))
	}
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

// collectServicesToRetract lists the finding services whose graph records
// one generation must retract (moved from materialization.go for the file cap).
func collectServicesToRetract(
	ctx context.Context,
	writer GraphWriter,
	scopeID string,
	accountIDs []string,
	coverage batchServiceCoverage,
) ([]string, error) {
	seen := make(map[string]struct{}, len(coverage.observedFindingServices)+1)
	for svc := range coverage.observedFindingServices {
		seen[svc] = struct{}{}
	}
	if isFindingServiceSlice(coverage.serviceSlice) {
		seen[coverage.serviceSlice] = struct{}{}
		// The finding store prunes the legacy token on this slice too, so a
		// writer that cannot list it must still retract it.
		if serviceMatchesSlice("inspector", coverage.serviceSlice) {
			seen["inspector"] = struct{}{}
		}
		if lister, ok := writer.(ScopeSourceServiceLister); ok {
			existing, err := lister.ListScopeSourceServices(ctx, []string{scopeID}, accountIDs)
			if err != nil {
				return nil, err
			}
			for _, svc := range existing {
				svcNorm := strings.ToLower(strings.TrimSpace(svc))
				if serviceMatchesSlice(svcNorm, coverage.serviceSlice) {
					seen[svcNorm] = struct{}{}
				}
			}
		}
		return sortedStringKeys(seen), nil
	}
	if coverage.serviceSlice == "" {
		if lister, ok := writer.(ScopeSourceServiceLister); ok {
			existing, err := lister.ListScopeSourceServices(ctx, []string{scopeID}, accountIDs)
			if err != nil {
				return nil, err
			}
			for _, svc := range existing {
				svcNorm := strings.ToLower(strings.TrimSpace(svc))
				if svcNorm != "" {
					seen[svcNorm] = struct{}{}
				}
			}
		}
	}
	return sortedStringKeys(seen), nil
}
