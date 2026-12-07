// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// WAFRuleset is the schema-version-1 payload for the "cloudflare_waf_ruleset"
// fact kind. It models account-level or zone-level WAF ruleset metadata, action
// summaries, and managed ruleset references without ever storing raw filter
// expressions.
type WAFRuleset struct {
	// AccountID is the Cloudflare account identifier that owns this ruleset.
	AccountID string `json:"account_id"`
	// RulesetID is the Cloudflare ruleset identifier.
	RulesetID string `json:"ruleset_id"`
	// Name is the ruleset display name.
	Name string `json:"name"`
	// Kind is the Cloudflare ruleset kind (for example "zone", "managed", "custom").
	Kind string `json:"kind"`
	// Phase is the Cloudflare execution phase (for example "http_request_firewall_custom").
	Phase string `json:"phase"`

	// ZoneID is the optional zone identifier for zone-scoped rulesets.
	ZoneID *string `json:"zone_id,omitempty"`
	// ZoneName is the optional canonical domain name for zone-scoped rulesets.
	ZoneName *string `json:"zone_name,omitempty"`
	// Version is the optional Cloudflare ruleset version string.
	Version *string `json:"version,omitempty"`
	// Enabled reports whether the ruleset is active when the API reports a
	// ruleset-level toggle.
	Enabled *bool `json:"enabled,omitempty"`
	// RuleCount is the total number of rules in the ruleset.
	RuleCount *int32 `json:"rule_count,omitempty"`
	// EnabledRuleCount is the number of enabled rules in the ruleset.
	EnabledRuleCount *int32 `json:"enabled_rule_count,omitempty"`
	// ActionCounts summarizes rule counts keyed by Cloudflare rule action
	// (for example "block", "managed_challenge", "log").
	ActionCounts map[string]int32 `json:"action_counts,omitempty"`
	// ManagedRulesetRefs lists referenced managed ruleset identifiers executed
	// by rules in this ruleset.
	ManagedRulesetRefs []string `json:"managed_ruleset_refs,omitempty"`
	// RuleSummaries lists bounded per-rule metadata without raw expressions.
	RuleSummaries []WAFRuleSummary `json:"rule_summaries,omitempty"`
	// CorrelationAnchors lists normalized external identifiers used to link
	// this ruleset to zones, services, or policy definitions.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}

// WAFRuleSummary holds metadata for a single rule within a Cloudflare WAF
// ruleset. Raw rule expressions are intentionally excluded; only an opaque
// ExpressionFingerprint is retained for drift detection.
type WAFRuleSummary struct {
	// RuleID is the Cloudflare rule identifier within the ruleset.
	RuleID string `json:"rule_id"`
	// Action is the Cloudflare rule action (for example "block", "execute").
	Action string `json:"action"`
	// Enabled reports whether this rule is active.
	Enabled bool `json:"enabled"`

	// Ref is the optional stable rule reference string.
	Ref *string `json:"ref,omitempty"`
	// Category is the optional rule category or managed group label.
	Category *string `json:"category,omitempty"`
	// Description is the optional human-readable rule description.
	Description *string `json:"description,omitempty"`
	// ExpressionFingerprint is an opaque hash of the rule's filter expression;
	// the raw expression itself is never emitted.
	ExpressionFingerprint *string `json:"expression_fingerprint,omitempty"`
}
