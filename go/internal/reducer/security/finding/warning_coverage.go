// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// coverageWarning is the aws_warning detail the retraction log reports for a
// covered service (a finding service or trustedadvisor) a warning covers.
type coverageWarning struct {
	warningKind string
	errorClass  string
}

func (w coverageWarning) less(other coverageWarning) bool {
	if w.warningKind != other.warningKind {
		return w.warningKind < other.warningKind
	}
	return w.errorClass < other.errorClass
}

// decodeCoverageWarnings returns, per covered service (a finding service or
// trustedadvisor), the aws_warning that names it, and the services whose
// vulnerability posture read was cut short. A warning covers its service
// whatever its warning_kind or error_class: the collector attempted the
// service in this generation, so the service's records in the generation are
// its whole answer. Records it did commit, including rows the host carried
// forward, stay in the active set. The exceptions are an
// inspector2 warning with effect posture-truncated (eshu-hq/eshu#12540): the
// posture read emits no finding, so it says nothing about findings and covers
// no finding service. The same effect on another service's warning is an
// ordinary loader failure that covers its service. A transient
// trustedadvisor warning is the other exception (eshu-hq/eshu#12523): it
// covers nothing and comes back in transientTA instead, classified before
// any per-service collapsing so it can never shadow a covering TA warning.
// Tombstones are skipped. So is a warning whose raw service_kind
// names no covered service, or, on a dedicated-service slice, another service,
// before the strict decode: it is not this pass's input, so it can neither fail
// the work item nor count as input_invalid. An
// undecodable covered-service warning, or one whose account_id is not the
// scope's account, is quarantined and covers nothing, matching how findings are
// decoded. Several warnings for one service keep the lexically smallest detail,
// so the result never depends on fact order.
// skippedBySlice counts, per covered service, the live warnings the slice left
// out.
func decodeCoverageWarnings(
	scopeID string,
	envelopes []facts.Envelope,
) (
	covered map[string]coverageWarning,
	postureCuts map[string]struct{},
	skippedBySlice map[string]int64,
	transientTA []coverageWarning,
	quarantined []factdecode.QuarantinedFact,
	err error,
) {
	scopeAcct, _, rawSlice, _ := cloudjoin.ParseAWSScopeID(scopeID)
	serviceSlice := normalizeScopeServiceSlice(rawSlice)
	covered = make(map[string]coverageWarning)
	postureCuts = make(map[string]struct{})
	skippedBySlice = make(map[string]int64)
	for _, env := range envelopes {
		if env.FactKind != cloud.AWSWarningFactKind || env.IsTombstone {
			continue
		}
		rawService, _ := env.Payload["service_kind"].(string)
		service, ok := secfinding.WarningCoverageService(rawService)
		if !ok {
			continue
		}
		if !secfinding.WarningCoversSlice(service, serviceSlice) {
			skippedBySlice[service]++
			continue
		}
		warning, err := schemadecode.DecodeAWSWarning(env)
		if err != nil {
			q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, nil, nil, nil, nil, fatal
			}
			if ok {
				quarantined = append(quarantined, q)
			}
			continue
		}
		if !secfinding.WarningAccountMatches(warning.AccountID, scopeAcct) {
			quarantined = append(quarantined, factdecode.QuarantinedFact{
				FactID:         env.FactID,
				FactKind:       env.FactKind,
				Field:          "account_id",
				Classification: factschema.ClassificationInputInvalid,
			})
			continue
		}
		// The decode read the same service_kind key the raw check accepted, so
		// service is still the finding service it names. Only Inspector2 emits
		// posture rows, and the host carries a cut's rows by that service, so a
		// posture-truncated warning naming another service is an ordinary
		// loader failure of that service.
		if effect, _ := warning.Attributes["effect"].(string); effect == cloud.AWSWarningEffectPostureTruncated &&
			service == "inspector2" {
			postureCuts[service] = struct{}{}
			continue
		}
		detail := coverageWarning{warningKind: warning.WarningKind, errorClass: strings.ToLower(strings.TrimSpace(derefPtr(warning.ErrorClass)))}
		// Classify a TA warning before collapsing by service: a transient
		// one (throttled or network_timeout) is not coverage and must never
		// shadow a covering TA warning in the same generation, so only
		// covering warnings reach the smallest-detail collapse below.
		// Single-region sole-loader claims (#12482) carry prior TA facts under
		// the carry age bound (so TA facts cover TA while carried), whereas
		// multi-region/unattributed claims still exclude TA kinds (awscarry
		// K2); keeping this exclusion ensures a transient TA warning alone
		// leaves prior TA rows in place unless another signal in the same
		// generation covers TA.
		if service == "trustedadvisor" && secfinding.IsTransientTrustedAdvisorErrorClass(detail.errorClass) {
			transientTA = append(transientTA, detail)
			continue
		}
		if existing, seen := covered[service]; !seen || detail.less(existing) {
			covered[service] = detail
		}
	}
	return covered, postureCuts, skippedBySlice, transientTA, quarantined, nil
}

// recordSliceSkippedWarnings counts the covered-service warnings the scope's
// slice kept out of this pass.
func recordSliceSkippedWarnings(ctx context.Context, instruments *telemetry.Instruments, skippedBySlice map[string]int64) {
	if instruments == nil || instruments.CloudSecurityFindingSliceSkippedWarnings == nil {
		return
	}
	for service, count := range skippedBySlice {
		instruments.CloudSecurityFindingSliceSkippedWarnings.Add(ctx, count, metric.WithAttributes(telemetry.AttrService(service)))
	}
}

// recordTransientTAWarnings logs and counts each transient Trusted Advisor
// warning excluded from TA coverage, so an operator sees that the warning
// alone did not cover TA: prior TA rows stay in place unless another signal
// in the same generation (TA facts, a control-plane fact, or a covering
// non-transient TA warning) covers TA.
func recordTransientTAWarnings(
	ctx context.Context,
	instruments *telemetry.Instruments,
	scopeID, generationID string,
	transientTA []coverageWarning,
) {
	for _, warning := range transientTA {
		errorClass := strings.ToLower(strings.TrimSpace(warning.errorClass))
		slog.InfoContext(
			ctx, "transient trusted advisor warning excluded from coverage",
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			log.Domain(string(reducercontract.DomainCloudSecurityFindingMaterialization)),
			slog.String("service", "trustedadvisor"),
			slog.String("warning_kind", warning.warningKind),
			slog.String("error_class", errorClass),
		)
		if instruments != nil && instruments.CloudSecurityFindingTransientTAWarningsExcluded != nil {
			instruments.CloudSecurityFindingTransientTAWarningsExcluded.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrService("trustedadvisor"),
				telemetry.AttrErrorClass(errorClass),
			))
		}
	}
}
