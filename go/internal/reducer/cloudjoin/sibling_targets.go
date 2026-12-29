// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudjoin

import (
	"strings"

	cloudjoincontract "github.com/eshu-hq/eshu/go/internal/contract/cloud/join"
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
// materialization to one (account_id, region) pair.
type SiblingTargetRequest = cloudjoincontract.SiblingTargetRequest

// SiblingTargetScope describes the active-generation and node-commit readiness
// of one candidate sibling AWS scope in the requested (account_id, region).
type SiblingTargetScope = cloudjoincontract.SiblingTargetScope

// SiblingTargetSnapshot returns candidate sibling scope states together with
// matching aws_resource facts loaded from each committed active generation.
type SiblingTargetSnapshot = cloudjoincontract.SiblingTargetSnapshot[facts.Envelope]

// SiblingTargetLoader loads matching target aws_resource facts from active
// sibling scopes sharing the same (account_id, region).
type SiblingTargetLoader = cloudjoincontract.SiblingTargetLoader[facts.Envelope]

// SiblingScopeLister lists candidate sibling AWS scope readiness states for one
// (account_id, region) without reading target facts.
type SiblingScopeLister = cloudjoincontract.SiblingScopeLister

// GlobalExposureTargetResult returns committed aws-global CloudFront and WAFv2
// envelopes along with whether the bounded store read truncated at its limit.
type GlobalExposureTargetResult = cloudjoincontract.GlobalExposureTargetResult[facts.Envelope]

// CloudflareWAFRulesetResult returns active cloudflare_waf_ruleset envelopes
// along with whether the bounded scope or ruleset read truncated at its limit.
type CloudflareWAFRulesetResult = cloudjoincontract.CloudflareWAFRulesetResult[facts.Envelope]

// GlobalExposureTargetLoader loads committed aws-global CloudFront and WAFv2
// facts for the requested AWS account.
type GlobalExposureTargetLoader = cloudjoincontract.GlobalExposureTargetLoader[facts.Envelope]

// CloudflareWAFLoader loads active cloudflare_waf_ruleset facts.
type CloudflareWAFLoader = cloudjoincontract.CloudflareWAFLoader[facts.Envelope]
