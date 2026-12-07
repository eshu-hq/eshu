// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// EdgeRule is the schema-version-1 payload for the "cloudflare_edge_rule" fact
// kind. It covers Cloudflare origin rules, page rules, and transform rules
// using routing metadata, modified header names, and expression fingerprints
// only—never raw expressions or secret header values.
type EdgeRule struct {
	// AccountID is the Cloudflare account identifier that owns the parent zone.
	AccountID string `json:"account_id"`
	// ZoneID is the Cloudflare zone identifier where this rule applies.
	ZoneID string `json:"zone_id"`
	// RuleID is the Cloudflare rule identifier.
	RuleID string `json:"rule_id"`
	// RuleFamily identifies the edge rule class (for example "origin_rule",
	// "page_rule", "transform_rule").
	RuleFamily string `json:"rule_family"`
	// Enabled reports whether the rule is active.
	Enabled bool `json:"enabled"`

	// ZoneName is the optional parent zone's canonical domain name.
	ZoneName *string `json:"zone_name,omitempty"`
	// RulesetID is the optional enclosing Cloudflare ruleset identifier.
	RulesetID *string `json:"ruleset_id,omitempty"`
	// Phase is the optional Cloudflare execution phase for ruleset-backed rules.
	Phase *string `json:"phase,omitempty"`
	// Description is the optional operator description of the rule.
	Description *string `json:"description,omitempty"`
	// Action is the optional rule action (for example "route", "rewrite", "redirect").
	Action *string `json:"action,omitempty"`
	// Priority is the optional rule evaluation priority.
	Priority *int32 `json:"priority,omitempty"`
	// TargetHostnames lists normalized hostnames matched or targeted by the rule.
	TargetHostnames []string `json:"target_hostnames,omitempty"`
	// OriginHostOverride is the optional origin hostname override configured by
	// an origin rule.
	OriginHostOverride *string `json:"origin_host_override,omitempty"`
	// OriginPortOverride is the optional origin TCP port override configured by
	// an origin rule.
	OriginPortOverride *int32 `json:"origin_port_override,omitempty"`
	// ModifiedHeaderNames lists HTTP header names added, rewritten, or removed
	// by a transform rule; header values are never emitted.
	ModifiedHeaderNames []string `json:"modified_header_names,omitempty"`
	// ExpressionFingerprint is an opaque hash of the rule's match expression;
	// the raw expression itself is never emitted.
	ExpressionFingerprint *string `json:"expression_fingerprint,omitempty"`
	// CorrelationAnchors lists normalized external identifiers used to link
	// this edge rule to downstream origins, services, or hostnames.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}
