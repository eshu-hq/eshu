// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"strings"
)

// wafRuleSummaryWire mirrors the JSON shape the Cloudflare reducer stamps
// onto the CloudResource node as rule_summaries_json (#12491). Pointer
// fields distinguish absent optional metadata from observed empty strings.
type wafRuleSummaryWire struct {
	RuleID                string  `json:"rule_id"`
	Ref                   *string `json:"ref,omitempty"`
	Action                string  `json:"action"`
	Enabled               bool    `json:"enabled"`
	Description           *string `json:"description,omitempty"`
	Category              *string `json:"category,omitempty"`
	ExpressionFingerprint *string `json:"expression_fingerprint,omitempty"`
}

// decodeWAFRuleSummariesJSON parses the reducer-stamped rule_summaries_json
// node property. It fails closed: empty input returns nil and malformed
// JSON returns no summaries rather than a partial rule list.
func decodeWAFRuleSummariesJSON(raw string) []CloudflareWAFRuleSummary {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var wire []wafRuleSummaryWire
	if err := json.Unmarshal([]byte(trimmed), &wire); err != nil {
		return []CloudflareWAFRuleSummary{}
	}
	out := make([]CloudflareWAFRuleSummary, 0, len(wire))
	for _, w := range wire {
		out = append(out, CloudflareWAFRuleSummary{
			RuleID:                strings.TrimSpace(w.RuleID),
			Ref:                   strings.TrimSpace(derefString(w.Ref)),
			Action:                strings.TrimSpace(w.Action),
			Enabled:               w.Enabled,
			Description:           strings.TrimSpace(derefString(w.Description)),
			Category:              strings.TrimSpace(derefString(w.Category)),
			ExpressionFingerprint: strings.TrimSpace(derefString(w.ExpressionFingerprint)),
		})
	}
	return out
}

// decodeWAFActionCountsJSON parses the reducer-stamped action_counts_json
// node property, failing closed to an empty map on malformed JSON.
func decodeWAFActionCountsJSON(raw string) map[string]int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var counts map[string]int
	if err := json.Unmarshal([]byte(trimmed), &counts); err != nil {
		return map[string]int{}
	}
	return counts
}

// decodeCloudflareResourceRefRow decodes one inventory row. WAF detail is
// hydrated only from properties on the node this scoped query already
// admitted, so rule summaries can never cross the caller's scope grant.
func decodeCloudflareResourceRefRow(row map[string]any) CloudflareResourceRef {
	return CloudflareResourceRef{
		UID:                stringValue(row["uid"]),
		ResourceID:         stringValue(row["resource_id"]),
		ResourceType:       stringValue(row["resource_type"]),
		Name:               stringValue(row["name"]),
		AccountID:          stringValue(row["account_id"]),
		State:              stringValue(row["state"]),
		SourceFactID:       stringValue(row["source_fact_id"]),
		ZoneID:             stringValue(row["zone_id"]),
		ZoneName:           stringValue(row["zone_name"]),
		ZoneUID:            stringValue(row["zone_uid"]),
		Phase:              stringValue(row["phase"]),
		Kind:               stringValue(row["kind"]),
		RuleCount:          intPtrValue(row["rule_count"]),
		EnabledRuleCount:   intPtrValue(row["enabled_rule_count"]),
		ActionCounts:       decodeWAFActionCountsJSON(stringValue(row["action_counts_json"])),
		ManagedRulesetRefs: stringSliceValue(row["managed_ruleset_refs"]),
		RuleSummaries:      decodeWAFRuleSummariesJSON(stringValue(row["rule_summaries_json"])),
	}
}

// derefString returns the pointed-to string, or "" when nil.
func derefString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

// intPtrValue converts a nullable graph integer to *int, preserving the
// distinction between "not observed" (nil) and an observed zero.
func intPtrValue(raw any) *int {
	if raw == nil {
		return nil
	}
	switch raw.(type) {
	case int, int64, int32, float64, float32:
		v := intValue(raw)
		return &v
	default:
		return nil
	}
}
