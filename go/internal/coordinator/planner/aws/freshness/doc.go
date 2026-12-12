// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package freshness plans targeted AWS collector workflow rows from
// claimed AWS freshness triggers without contacting AWS.
//
// WorkPlanner validates one enabled, claim-capable AWS collector instance and
// its coalesced trigger batch, coalesces the triggers into unique
// (account_id, region, service_kind) targets sorted by freshness key, rejects
// any target the instance's configured target scopes do not authorize, and
// returns one deterministic webhook-triggered run plus one claimable work item
// per target.
//
// ParseTargetScopes and TargetAuthorized are exported for root coordinator
// code that shares this decision: service_aws_freshness.go routes a claimed
// trigger to the instance allowed to collect it, and the scheduled
// AWS planner (scheduled) plans from the same target_scopes
// array.
//
// ParseComponentTargetScopes and MatchComponentTarget (#12470) serve the
// root's component route for collector-aws-cloud activations. The parser reads
// target_scopes from an activation's config block in the strict host shape
// (a non-empty list of objects with a 12 digit account_id and non-empty
// allowed_regions and allowed_services lists), trims and lowercases values,
// keeps unknown service names, and wraps ErrInvalidComponentTargetScopes for
// any other shape. MatchComponentTarget matches account and service, accepts
// the region from allowed_regions or awsfreshness.GlobalRegion, and returns the
// narrowest matching entry's allowed_services count as the root's first
// tie-break.
//
// CheckServiceSlice (#12543) serves the parent's startup validation: a host
// scope slice that secfinding.DedicatedServiceSlice dedicates to one service
// may not allow another, and it returns *ServiceSliceError when it does. A
// dedicated slice without a readable target_scopes fails too, wrapping
// ErrInvalidComponentTargetScopes.
//
// The parent coordinator owns scheduling order, the plan-key clock,
// trigger claim leases, durable open-target admission, retries, and telemetry;
// this package resolves no credentials and makes no AWS API call.
package freshness
