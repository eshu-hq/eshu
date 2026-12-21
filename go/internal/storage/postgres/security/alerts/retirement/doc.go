// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package retirement reads the security-alert scopes the coordinator's
// planner must retire (#9019, #9071).
//
// A security-alert scope that is no longer planned — because its target was
// deleted or renamed, an org target split into shards, or two shards merged —
// keeps its last active generation, which every alert read joins.
// Reader.RetirementCandidates returns those active security_alert scopes
// belonging to instanceID (payload->>'instance_id' = $1) or to any listed org
// base scope (parent_scope_id = ANY($2) or scope_id = ANY($2)), outside the
// planned set ($3), excluding scopes whose active generation already carries
// shard.RetirementFreshnessHint ($4) or whose org read state has
// repositories_total = 0. The planner turns each into a retirement work item
// fulfilled host-side with an empty TrustedDeletion generation carrying
// shard.RetirementFreshnessHint and a zero-repository read state.
//
// CandidatesQuery is the exact statement, backed by the partial index
// ingestion_scopes_security_alert_active_idx (migration 544) for instance
// lookups and ingestion_scopes_parent_idx plus ingestion_scopes_pkey for base
// scope lookups. A query or row error is returned, never answered with an
// empty list. The package imports shared value types only, never the parent
// postgres package.
package retirement
