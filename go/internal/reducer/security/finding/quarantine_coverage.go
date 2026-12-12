// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"encoding/json"
	"math"
	"strconv"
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

// quarantineAccountID normalizes string and exact integral numeric account_id
// values to trimmed decimal text; missing, null, blank, non-integral, or
// non-scalar values return "" (unreadable).
func quarantineAccountID(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		s := strings.TrimSpace(v.String())
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return strconv.FormatInt(n, 10)
		}
		if u, err := strconv.ParseUint(s, 10, 64); err == nil {
			return strconv.FormatUint(u, 10)
		}
		return ""
	case float64:
		const maxExactFloat64Int = 1 << 53
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v <= -maxExactFloat64Int || v >= maxExactFloat64Int {
			return ""
		}
		return strconv.FormatInt(int64(v), 10)
	case float32:
		const maxExactFloat32Int = 1 << 24
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f || f <= -maxExactFloat32Int || f >= maxExactFloat32Int {
			return ""
		}
		return strconv.FormatInt(int64(f), 10)
	case int:
		return strconv.FormatInt(int64(v), 10)
	case int8:
		return strconv.FormatInt(int64(v), 10)
	case int16:
		return strconv.FormatInt(int64(v), 10)
	case int32:
		return strconv.FormatInt(int64(v), 10)
	case int64:
		return strconv.FormatInt(v, 10)
	case uint:
		return strconv.FormatUint(uint64(v), 10)
	case uint8:
		return strconv.FormatUint(uint64(v), 10)
	case uint16:
		return strconv.FormatUint(uint64(v), 10)
	case uint32:
		return strconv.FormatUint(uint64(v), 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	default:
		return ""
	}
}
