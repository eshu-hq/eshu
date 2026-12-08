// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package broad owns the AWS IAM broad/wildcard grant Cypher writer (WildcardScopeWriter),
// persisting private :IAMWildcardScope evidence nodes and
// (:CloudResource)-[:CAN_PERFORM_BROAD]->(:IAMWildcardScope) edges under
// reducer/iam-broad-grant.
//
// Principal :CloudResource nodes are MATCHed (never fabricated). Cross-generation
// retraction removes prior-generation :CAN_PERFORM_BROAD edges (so revoked
// grants sharing a kept :IAMWildcardScope node are never orphaned) and
// prior-generation :IAMWildcardScope nodes (generation_id <> $generation_id) via
// DETACH DELETE dispatched sequentially through Executor.Execute while preserving
// :CloudResource nodes. Scope-wide retraction (RetractScopeIAMBroadGrants) sweeps
// all scoped edges and nodes regardless of generation_id before same-generation
// recommit/wake rewrites.
package broad
