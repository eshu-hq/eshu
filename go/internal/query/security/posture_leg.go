// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"errors"
	"log/slog"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Closed posture leg names: the `leg` label on
// eshu_dp_query_security_posture_leg_outcomes_total and the `leg` log key.
const (
	postureLegCodeSupplyChain    = "code_supply_chain"
	postureLegCloudFindings      = "cloud_findings"
	postureLegToxicHosts         = "toxic_hosts"
	postureLegHardcodedSecrets   = "hardcoded_secrets"
	postureLegCollectorReadiness = "collector_readiness"
	postureLegContainerImages    = "container_images"
	postureLegSBOMAttachments    = "sbom_attachments"
	postureLegSecurityAlerts     = "security_alerts"
	postureLegK8sCoverage        = "k8s_coverage"
	postureLegIaCCoverage        = "iac_coverage"
)

// Closed posture leg outcomes: the `outcome` label on
// eshu_dp_query_security_posture_leg_outcomes_total.
const (
	postureLegOutcomeOK            = "ok"
	postureLegOutcomeTimeout       = "timeout"
	postureLegOutcomeCanceled      = "canceled"
	postureLegOutcomeError         = "error"
	postureLegOutcomeNotConfigured = "not_configured"
)

// postureLegDegradedLogMessage is the WARN message every failed, timed-out, or
// canceled posture leg logs.
const postureLegDegradedLogMessage = "security posture leg degraded"

// postureLegErrorMaxRunes bounds the error text carried in the WARN log. It is
// long enough to keep driver prefixes and SQLSTATE codes such as 42501.
const postureLegErrorMaxRunes = 256

// classifyPostureLegError maps a leg's read error to a closed outcome. A
// context error anywhere in the chain wins; when a driver returns an error that
// does not wrap the context error, the leg context's own state decides, because
// the read ended while that context was already done.
func classifyPostureLegError(ctx context.Context, err error) string {
	switch {
	case err == nil:
		return postureLegOutcomeOK
	case errors.Is(err, context.DeadlineExceeded):
		return postureLegOutcomeTimeout
	case errors.Is(err, context.Canceled):
		return postureLegOutcomeCanceled
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return postureLegOutcomeTimeout
	case errors.Is(ctx.Err(), context.Canceled):
		return postureLegOutcomeCanceled
	default:
		return postureLegOutcomeError
	}
}

// postureLegFailureDetail is the truth.omissions detail for a failed leg:
// "<subject> timed out after <budget>", "<subject> request canceled", or
// "<subject> read failed".
func postureLegFailureDetail(subject, outcome string, budget time.Duration) string {
	switch outcome {
	case postureLegOutcomeTimeout:
		return subject + " timed out after " + budget.String()
	case postureLegOutcomeCanceled:
		return subject + " request canceled"
	default:
		return subject + " read failed"
	}
}

func truncatePostureLegError(err error) string {
	text := err.Error()
	if utf8.RuneCountInString(text) <= postureLegErrorMaxRunes {
		return text
	}
	runes := []rune(text)
	return string(runes[:postureLegErrorMaxRunes]) + "..."
}

// finishPostureLeg records one leg's outcome counter and, for a failed leg,
// a structured WARN log and an error event on the request span. It returns
// the closed outcome. Fatal legs call it before failing the request so the
// cause stays visible even when the response is an error.
func (h *Handler) finishPostureLeg(ctx context.Context, leg string, start time.Time, err error) string {
	outcome := classifyPostureLegError(ctx, err)
	recordPostureLegOutcome(ctx, leg, outcome)
	if err == nil {
		return outcome
	}
	trace.SpanFromContext(ctx).RecordError(err, trace.WithAttributes(
		attribute.String("eshu.posture_leg", leg),
		attribute.String("eshu.outcome", outcome),
	))
	if h != nil && h.Logger != nil {
		h.Logger.WarnContext(ctx, postureLegDegradedLogMessage,
			slog.String("leg", leg),
			slog.String(telemetry.LogKeyOutcome, outcome),
			slog.Float64("duration_seconds", time.Since(start).Seconds()),
			slog.String("error", truncatePostureLegError(err)),
		)
	}
	return outcome
}

// failPostureLeg finishes a failed non-fatal leg and adds its omission.
func (h *Handler) failPostureLeg(
	ctx context.Context,
	state *postureCollectorState,
	leg, section, subject string,
	start time.Time,
	err error,
) {
	outcome := h.finishPostureLeg(ctx, leg, start, err)
	state.addOmission(section, postureLegFailureDetail(subject, outcome, state.budget))
}

// skipPostureLeg records a leg whose backing store is not configured.
func skipPostureLeg(ctx context.Context, state *postureCollectorState, leg, section, detail string) {
	recordPostureLegOutcome(ctx, leg, postureLegOutcomeNotConfigured)
	state.addOmission(section, detail)
}
