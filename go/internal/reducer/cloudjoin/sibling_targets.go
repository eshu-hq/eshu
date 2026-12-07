// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudjoin

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// ParseAWSScopeID splits a 3-part aws:<account>:<region> or 4-part
// aws:<account>:<region>:<slice> scope id. Every present segment must be
// non-empty; 2-part, 5+-part, and non-aws scope ids return ok=false.
func ParseAWSScopeID(scopeID string) (accountID, region, slice string, ok bool) {
	parts := strings.Split(scopeID, ":")
	if (len(parts) != 3 && len(parts) != 4) || parts[0] != "aws" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	if len(parts) == 4 {
		if parts[3] == "" {
			return "", "", "", false
		}
		return parts[1], parts[2], parts[3], true
	}
	return parts[1], parts[2], "", true
}

// SameAWSAccountRegionScope reports whether two canonical 3-part or 4-part AWS
// collector scopes belong to the exact same (account_id, region). Legacy,
// empty, or non-AWS scope identifiers return false so cross-scope admission
// fails closed outside recognized AWS regional scopes.
func SameAWSAccountRegionScope(scopeA, scopeB string) bool {
	acctA, regionA, _, okA := ParseAWSScopeID(scopeA)
	acctB, regionB, _, okB := ParseAWSScopeID(scopeB)
	if !okA || !okB {
		return false
	}
	return acctA == acctB && regionA == regionB
}

// SiblingTargetRequest bounds a cross-slice target lookup for AWS relationship
// materialization to one (account_id, region) pair, excluding the caller's own
// scope and filtering sibling active generations to requested target identity
// keys (ARN, resource_id, or correlation_anchors).
type SiblingTargetRequest struct {
	AccountID      string
	Region         string
	ExcludeScopeID string
	TargetKeys     []string
}

// SiblingTargetScope describes the active-generation and node-commit readiness
// of one candidate sibling AWS scope in the requested (account_id, region).
type SiblingTargetScope struct {
	ScopeID            string
	ActiveGenerationID string
	GenerationActive   bool
	NodesCommitted     bool
	GenerationPending  bool
}

// SiblingTargetSnapshot returns candidate sibling scope states together with the
// matching aws_resource facts loaded from each committed active generation.
type SiblingTargetSnapshot struct {
	Scopes    []SiblingTargetScope
	Resources map[string][]facts.Envelope
}

// SiblingTargetLoader loads matching target aws_resource facts from active
// sibling scopes sharing the same (account_id, region) as the executing intent.
// Implementations MUST isolate reads to the requested account and region and
// return an error rather than an empty snapshot on storage failure.
type SiblingTargetLoader interface {
	LoadSiblingTargets(ctx context.Context, request SiblingTargetRequest) (SiblingTargetSnapshot, error)
}

// SiblingScopeLister lists candidate sibling AWS scope readiness states for one
// (account_id, region) without reading target facts, supporting cheap poll
// checks when an intent already committed a partial generation.
type SiblingScopeLister interface {
	ListSiblingScopes(ctx context.Context, accountID, region, excludeScopeID string) ([]SiblingTargetScope, error)
}

// GlobalExposureTargetResult returns committed aws-global CloudFront and
// WAFv2 envelopes along with whether the bounded store read truncated at its
// row limit.
type GlobalExposureTargetResult struct {
	Envelopes []facts.Envelope
	Truncated bool
}

// CloudflareWAFRulesetResult returns active cloudflare_waf_ruleset envelopes
// along with whether the bounded scope or ruleset read truncated at its limit.
type CloudflareWAFRulesetResult struct {
	Envelopes []facts.Envelope
	Truncated bool
}

// GlobalExposureTargetLoader loads committed aws-global CloudFront and WAFv2
// facts for the requested AWS account so regional ALBs/APIGWs join cross-region
// distributions during Phase 2 indirect exposure evaluation.
type GlobalExposureTargetLoader interface {
	LoadGlobalExposureTargets(ctx context.Context, accountID, excludeScopeID string) (GlobalExposureTargetResult, error)
}

// CloudflareWAFLoader loads active cloudflare_waf_ruleset facts so aliased
// CloudFront distributions evaluate edge Cloudflare WAF posture at runtime.
type CloudflareWAFLoader interface {
	LoadCloudflareWAFRulesets(ctx context.Context) (CloudflareWAFRulesetResult, error)
}
