// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// coverageWarning is the aws_warning detail the retraction log reports for a
// finding service a warning covers.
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
// forward, stay in the active set. The exception is an
// inspector2 warning with effect posture-truncated (eshu-hq/eshu#12540): the
// posture read emits no finding, so it says nothing about findings and covers
// no finding service. The same effect on another service's warning is an
// ordinary loader failure that covers its service.
// Tombstones are skipped. So is a warning whose raw service_kind
// names no covered service, or, on a dedicated-service slice, another service,
// before the strict decode: it is not this pass's input, so it can neither fail
// the work item nor count as input_invalid. An
// undecodable covered-service warning, or one whose account_id is not the
// scope's account, is quarantined and covers nothing, matching how findings are
// decoded. Several warnings for one service keep the lexically smallest detail,
// so the result never depends on fact order.
// skippedBySlice counts, per finding service, the live warnings the slice left
// out.
func decodeCoverageWarnings(
	scopeID string,
	envelopes []facts.Envelope,
) (
	covered map[string]coverageWarning,
	postureCuts map[string]struct{},
	skippedBySlice map[string]int64,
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
				return nil, nil, nil, nil, fatal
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
		detail := coverageWarning{warningKind: warning.WarningKind, errorClass: derefPtr(warning.ErrorClass)}
		if existing, seen := covered[service]; !seen || detail.less(existing) {
			covered[service] = detail
		}
	}
	return covered, postureCuts, skippedBySlice, quarantined, nil
}

// recordSliceSkippedWarnings counts the finding-service warnings the scope's
// slice kept out of this pass.
func recordSliceSkippedWarnings(ctx context.Context, instruments *telemetry.Instruments, skippedBySlice map[string]int64) {
	if instruments == nil || instruments.CloudSecurityFindingSliceSkippedWarnings == nil {
		return
	}
	for service, count := range skippedBySlice {
		instruments.CloudSecurityFindingSliceSkippedWarnings.Add(ctx, count, metric.WithAttributes(telemetry.AttrService(service)))
	}
}
