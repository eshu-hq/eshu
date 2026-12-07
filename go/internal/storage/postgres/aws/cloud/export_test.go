// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

const (
	// CandidateSiblingScopesQuerySQL exposes the shipped sibling scope SQL for live EXPLAIN tests.
	CandidateSiblingScopesQuerySQL = candidateSiblingScopesQuery
	// BatchedSiblingTargetFactsQuerySQL exposes the shipped sibling target SQL for live EXPLAIN tests.
	BatchedSiblingTargetFactsQuerySQL = batchedSiblingTargetFactsQuery
	// ECSTfstateLookupSQL exposes the shipped ECS tfstate SQL for live EXPLAIN tests.
	ECSTfstateLookupSQL = ecsTfstateLookupSQL
	// GlobalExposureTargetFactsQuerySQL exposes the shipped aws-global target SQL for live EXPLAIN tests.
	GlobalExposureTargetFactsQuerySQL = globalExposureTargetFactsQuery
	// ActiveCloudflareScopesQuerySQL exposes the shipped active Cloudflare scope SQL for live EXPLAIN tests.
	ActiveCloudflareScopesQuerySQL = activeCloudflareScopesQuery
	// CloudflareWAFRulesetsQuerySQL exposes the shipped Cloudflare WAF ruleset SQL for live EXPLAIN tests.
	CloudflareWAFRulesetsQuerySQL = cloudflareWAFRulesetsQuery

	// DefaultGlobalExposureTargetLimit exposes the default aws-global target limit for live tests.
	DefaultGlobalExposureTargetLimit = defaultGlobalExposureTargetLimit
	// DefaultCloudflareScopeLimit exposes the default active Cloudflare scope limit for live tests.
	DefaultCloudflareScopeLimit = defaultCloudflareScopeLimit
	// DefaultCloudflareWAFRulesetLimit exposes the default Cloudflare WAF ruleset limit for live tests.
	DefaultCloudflareWAFRulesetLimit = defaultCloudflareWAFRulesetLimit
	// DefaultCloudflareWAFCacheTTL exposes the default Cloudflare WAF cache TTL for live tests.
	DefaultCloudflareWAFCacheTTL = defaultCloudflareWAFCacheTTL
)
