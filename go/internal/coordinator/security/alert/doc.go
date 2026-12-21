// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package alert plans workflow rows for configured provider security
// alert targets.
//
// WorkPlanner validates one enabled, claim-capable collector instance and
// returns deterministic workflow rows without resolving credentials or calling
// a provider. A repository target is one work item. An org target is one work
// item per shard of its partition (shard.Partition, #9019): the base scope_id
// when it holds at most 100 same-org repositories, otherwise
// "<base>#shard-<bits>" scopes of at most 100 each.
//
// Every active security-alert scope of the instance (or of a configured org
// target) that is no longer in the planned set across all enabled instances
// (target removal, repository rename, org-to-shard split, or shard merge) and
// whose active generation is not already a retirement gets one retirement work
// item, marked by shard.RetirementAcceptanceUnitID (#9019, #9071). When the
// retired target configuration is gone, the work item falls back to provider
// "retired" (retiredTargetProvider). Candidates come from ShardScopeReader; an org
// target requires one, any read error fails the plan, and at most
// MaxRetirementCandidates retire per scan. PlannedScopeIDs returns the scope
// ids one raw config will plan so the coordinator can compute the cross-instance
// union passed in PlanRequest.AllPlannedScopeIDs. Setting
// PlanRequest.SkipRetirements keeps normal collections running while skipping
// retirements when a sibling instance config is invalid. The parent coordinator package
// owns scheduling order, durable admission, persistence, retries, and telemetry.
package alert
