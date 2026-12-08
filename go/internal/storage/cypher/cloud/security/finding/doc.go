// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package finding implements the Cypher node/edge writer and lifecycle
// retracter for normalized :CloudSecurityFinding graph nodes and verified
// (:CloudSecurityFinding)-[:AFFECTS]->(:CloudResource) correlation edges.
//
// Cross-source deduplication coalesces multiple finding feeds (such as GuardDuty
// direct and Security Hub ASFF) onto a single deterministic :CloudSecurityFinding
// node while preserving per-(scope_id, source_service) contributions in
// source_contributions_json so superseding-generation retraction isolates each
// source service without deleting findings still active in another feed.
package finding
