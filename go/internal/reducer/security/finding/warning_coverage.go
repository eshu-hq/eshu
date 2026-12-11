// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"github.com/eshu-hq/eshu-sdk/factschema"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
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

// decodeCoverageWarnings returns, per finding service, the aws_warning that
// names it. A warning covers its service whatever its warning_kind,
// error_class, or effect: the collector attempted the service in this
// generation, so the service's records in the generation are its whole answer.
// Records it did commit, including rows the host carried forward, stay in the
// active set. Tombstones are skipped. So is a warning whose raw service_kind
// names no finding service, or, on a service-sliced scope, another slice's
// service, before the strict decode: it is not this pass's input, so it can
// neither fail the work item nor count as input_invalid. An
// undecodable finding-service warning, or one whose account_id is not the
// scope's account, is quarantined and covers nothing, matching how findings are
// decoded. Several warnings for one service keep the lexically smallest detail,
// so the result never depends on fact order.
func decodeCoverageWarnings(
	scopeID string,
	envelopes []facts.Envelope,
) (map[string]coverageWarning, []factdecode.QuarantinedFact, error) {
	scopeAcct, _, rawSlice, _ := cloudjoin.ParseAWSScopeID(scopeID)
	serviceSlice := normalizeScopeServiceSlice(rawSlice)
	covered := make(map[string]coverageWarning)
	var quarantined []factdecode.QuarantinedFact
	for _, env := range envelopes {
		if env.FactKind != cloud.AWSWarningFactKind || env.IsTombstone {
			continue
		}
		rawService, _ := env.Payload["service_kind"].(string)
		service, ok := secfinding.WarningCoverageService(rawService)
		if !ok || !secfinding.WarningCoversSlice(service, serviceSlice) {
			continue
		}
		warning, err := schemadecode.DecodeAWSWarning(env)
		if err != nil {
			q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, nil, fatal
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
		// service is still the finding service it names.
		detail := coverageWarning{warningKind: warning.WarningKind, errorClass: derefPtr(warning.ErrorClass)}
		if existing, seen := covered[service]; !seen || detail.less(existing) {
			covered[service] = detail
		}
	}
	return covered, quarantined, nil
}
