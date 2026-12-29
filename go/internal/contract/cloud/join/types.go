// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package join

import "context"

// DefaultECSTfstateLookupCap bounds the active terraform_state_resource scan
// when reading applied ECS service state rows across scopes.
const DefaultECSTfstateLookupCap = 5000

// ECSTfstateClaim is one applied-state claim for an aws_ecs_service read from
// an active terraform_state_resource fact generation.
type ECSTfstateClaim struct {
	ScopeID       string
	Name          string
	Cluster       string
	RepoID        string
	Path          string
	Address       string
	ServiceARN    string
	RepoAmbiguous bool
}

// ECSTfstateResult is a bounded active terraform_state_resource lookup result.
type ECSTfstateResult struct {
	Claims   []ECSTfstateClaim
	Complete bool
}

// ECSTfstateLookup lists active-generation terraform_state_resource claims
// matching the requested aws_ecs_service names.
type ECSTfstateLookup interface {
	ListECSTfstateClaims(ctx context.Context, serviceNames []string) (ECSTfstateResult, error)
}

// SiblingTargetRequest bounds a cross-slice target lookup for AWS relationship
// materialization to one (account_id, region) pair.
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

// SiblingTargetSnapshot returns candidate sibling scope states together with
// matching aws_resource facts loaded from each committed active generation.
type SiblingTargetSnapshot[E any] struct {
	Scopes    []SiblingTargetScope
	Resources map[string][]E
}

// SiblingTargetLoader loads matching target aws_resource facts from active
// sibling scopes sharing the same (account_id, region).
type SiblingTargetLoader[E any] interface {
	LoadSiblingTargets(ctx context.Context, request SiblingTargetRequest) (SiblingTargetSnapshot[E], error)
}

// SiblingScopeLister lists candidate sibling AWS scope readiness states for
// one (account_id, region) without reading target facts.
type SiblingScopeLister interface {
	ListSiblingScopes(ctx context.Context, accountID, region, excludeScopeID string) ([]SiblingTargetScope, error)
}

// GlobalExposureTargetResult returns committed aws-global CloudFront and WAFv2
// envelopes along with whether the bounded store read truncated at its limit.
type GlobalExposureTargetResult[E any] struct {
	Envelopes []E
	Truncated bool
}

// CloudflareWAFRulesetResult returns active cloudflare_waf_ruleset envelopes
// along with whether the bounded scope or ruleset read truncated at its limit.
type CloudflareWAFRulesetResult[E any] struct {
	Envelopes []E
	Truncated bool
}

// GlobalExposureTargetLoader loads committed aws-global CloudFront and WAFv2
// facts for the requested AWS account.
type GlobalExposureTargetLoader[E any] interface {
	LoadGlobalExposureTargets(ctx context.Context, accountID, excludeScopeID string) (GlobalExposureTargetResult[E], error)
}

// CloudflareWAFLoader loads active cloudflare_waf_ruleset facts.
type CloudflareWAFLoader[E any] interface {
	LoadCloudflareWAFRulesets(ctx context.Context) (CloudflareWAFRulesetResult[E], error)
}
