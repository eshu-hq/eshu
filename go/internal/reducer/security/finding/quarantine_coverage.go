// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

// quarantinedInspector2Evidence reports whether the pass quarantined Inspector2
// evidence of this scope's account: a posture fact (only Inspector2 emits
// them), or an aws_warning or finding naming inspector2 or "inspector". Such a
// pass cannot say inspector2 is absent, so malformed input never wipes postures
// (eshu-hq/eshu#12531). A fact naming another account is not evidence for this
// scope. One with no readable account_id cannot be attributed elsewhere and was
// loaded for this scope, so it counts.
func quarantinedInspector2Evidence(
	scopeID string,
	envelopes []facts.Envelope,
	quarantined []factdecode.QuarantinedFact,
) bool {
	if len(quarantined) == 0 {
		return false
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
		account, _ := env.Payload["account_id"].(string)
		if strings.TrimSpace(account) != "" && !secfinding.WarningAccountMatches(account, scopeAcct) {
			continue
		}
		var serviceKey string
		switch env.FactKind {
		case cloud.ResourceVulnerabilityPostureFactKind:
			return true
		case cloud.AWSWarningFactKind:
			serviceKey = "service_kind"
		case cloud.SecurityFindingFactKind:
			serviceKey = "source_service"
		default:
			continue
		}
		raw, _ := env.Payload[serviceKey].(string)
		if service, ok := secfinding.WarningCoverageService(raw); ok && service == "inspector2" {
			return true
		}
	}
	return false
}
