// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

// quarantinedInspector2Evidence reports whether the pass quarantined Inspector2
// evidence of this scope's account: a posture fact (only Inspector2 emits
// them), an aws_inspector2_account control-plane resource, or an aws_warning,
// aws_service_attempt, or finding naming inspector2 or "inspector". Such a pass
// cannot say inspector2 is absent, so malformed input never wipes postures
// (eshu-hq/eshu#12531, eshu-hq/eshu#12524). A fact naming another account
// (string or integral JSON number) is not evidence for this scope. One with no
// readable account_id cannot be attributed elsewhere and was loaded for this
// scope, so it counts.
func quarantinedInspector2Evidence(
	scopeID string,
	envelopes []facts.Envelope,
	quarantined []factdecode.QuarantinedFact,
) bool {
	anyEvidence, _ := quarantinedInspector2Signals(scopeID, envelopes, quarantined)
	return anyEvidence
}

// quarantinedInspector2PostureEvidence is the posture subset of
// quarantinedInspector2Evidence: a posture fact or an aws_inspector2_account
// control-plane resource. It gates a cut posture read, because a quarantined
// posture row means the cut's row set is not known complete.
func quarantinedInspector2PostureEvidence(
	scopeID string,
	envelopes []facts.Envelope,
	quarantined []factdecode.QuarantinedFact,
) bool {
	_, postureEvidence := quarantinedInspector2Signals(scopeID, envelopes, quarantined)
	return postureEvidence
}

func quarantinedInspector2Signals(
	scopeID string,
	envelopes []facts.Envelope,
	quarantined []factdecode.QuarantinedFact,
) (anyEvidence, postureEvidence bool) {
	if len(quarantined) == 0 {
		return false, false
	}
	ids := make(map[string]struct{}, len(quarantined))
	for _, q := range quarantined {
		ids[q.FactID] = struct{}{}
	}
	scopeAcct, _, _, _ := cloudjoin.ParseAWSScopeID(scopeID)
	for _, env := range envelopes {
		if _, ok := ids[env.FactID]; !ok {
			continue
		}
		account := quarantineAccountID(env.Payload["account_id"])
		if account != "" && !secfinding.WarningAccountMatches(account, scopeAcct) {
			continue
		}
		var serviceKey string
		switch env.FactKind {
		case cloud.ResourceVulnerabilityPostureFactKind:
			return true, true
		case cloud.AWSResourceFactKind:
			rawType, _ := env.Payload["resource_type"].(string)
			if strings.EqualFold(strings.TrimSpace(rawType), "aws_inspector2_account") {
				return true, true
			}
			continue
		case cloud.AWSWarningFactKind, cloud.AWSServiceAttemptFactKind:
			serviceKey = "service_kind"
		case cloud.SecurityFindingFactKind:
			serviceKey = "source_service"
		default:
			continue
		}
		raw, _ := env.Payload[serviceKey].(string)
		if service, ok := secfinding.WarningCoverageService(raw); ok && service == "inspector2" {
			anyEvidence = true
		}
	}
	return anyEvidence, false
}

const maxAWSAccountID = 999999999999

// quarantineAccountID normalizes string and positive 12-digit-bounded integral
// numeric account_id values to 12-digit zero-padded decimal text (preserving
// leading-zero AWS accounts). Missing, null, blank, zero, negative, >12-digit,
// non-digit, non-integral, or non-scalar values return "" (unreadable).
func quarantineAccountID(raw any) string {
	switch v := raw.(type) {
	case string:
		return formatDecimalAccountID(v)
	case json.Number:
		return formatDecimalAccountID(v.String())
	case float64:
		if v >= 1 && v <= maxAWSAccountID && math.Trunc(v) == v {
			return fmt.Sprintf("%012d", uint64(v))
		}
		return ""
	case int:
		if v <= 0 {
			return ""
		}
		return formatNumericAccountID(uint64(v))
	case int64:
		if v <= 0 {
			return ""
		}
		return formatNumericAccountID(uint64(v))
	case uint:
		return formatNumericAccountID(uint64(v))
	case uint64:
		return formatNumericAccountID(v)
	default:
		return ""
	}
}

func formatNumericAccountID(n uint64) string {
	if n == 0 || n > maxAWSAccountID {
		return ""
	}
	return fmt.Sprintf("%012d", n)
}

func formatDecimalAccountID(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) > 12 {
		return ""
	}
	var n uint64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return ""
		}
		n = n*10 + uint64(s[i]-'0')
	}
	return formatNumericAccountID(n)
}

func (c batchServiceCoverage) quarantinedWithoutDecodedEvidence() bool {
	return c.hasQuarantined && !c.hasDecodedEvidence
}

// shouldPersistPostures reports whether the pass replaces the scope's posture
// set. A cut posture read replaces it too (its rows plus the host's carried
// rows are the set), as does a pass that retracts inspector2 as absent. A
// quarantined-only generation leaves postures untouched, and so does a cut
// beside quarantined Inspector2 posture/control-plane evidence when no decoded
// Inspector2 posture, control-plane resource, or non-truncation warning sits
// beside it (eshu-hq/eshu#12524).
func (c batchServiceCoverage) shouldPersistPostures() bool {
	_, warned := c.warningServices["inspector2"]
	_, cut := c.postureCuts["inspector2"]
	_, attempted := c.succeededAttempts["inspector2"]
	if c.hasPostures || c.controlPlane.hasService("inspector2") || warned || attempted {
		return true
	}
	if cut {
		return !c.quarantinedInspector2Posture
	}
	if c.quarantinedWithoutDecodedEvidence() {
		return false
	}
	if c.serviceSlice == "inspector2" {
		_, blocked := c.nonSucceededAttempts["inspector2"]
		return !blocked
	}
	return c.inspector2Absent()
}

// inspector2Absent reports whether a multi-service pass retracts findings while
// the generation names nothing for inspector2, so the scope keeps no postures
// (eshu-hq/eshu#12531). Postures can exist without any inspector2 finding, so
// this does not depend on the finding sources the graph lists. A generation
// that names inspector2 through findings only is not absent, and neither is one
// whose inspector2 evidence was quarantined.
func (c batchServiceCoverage) inspector2Absent() bool {
	if c.serviceSlice != "" || c.quarantinedInspector2 || !c.shouldRetractFindings() {
		return false
	}
	_, observed := c.observedFindingServices["inspector2"]
	_, legacy := c.observedFindingServices["inspector"]
	return !observed && !legacy
}
