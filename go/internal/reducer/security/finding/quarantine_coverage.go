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
// them), or an aws_warning or finding naming inspector2 or "inspector". Such a
// pass cannot say inspector2 is absent, so malformed input never wipes postures
// (eshu-hq/eshu#12531). A fact naming another account (string or integral JSON
// number) is not evidence for this scope. One with no readable account_id
// cannot be attributed elsewhere and was loaded for this scope, so it counts.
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
		account := quarantineAccountID(env.Payload["account_id"])
		if account != "" && !secfinding.WarningAccountMatches(account, scopeAcct) {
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
