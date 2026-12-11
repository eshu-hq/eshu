// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package finding implements the Cypher node/edge writers and lifecycle
// retracters for normalized :CloudSecurityFinding,
// :ResourceVulnerabilityPosture, and :TrustedAdvisorCheck graph nodes,
// verified :AFFECTS correlation edges to existing :CloudResource and
// :ContainerImage nodes, and GuardDuty detector archived count metadata.
//
// Cross-source deduplication coalesces multiple finding feeds (such as GuardDuty
// direct and Security Hub ASFF) onto a single deterministic :CloudSecurityFinding
// node while preserving per-(scope_id, source_service) contributions in
// source_contributions_json so superseding-generation retraction isolates each
// source service without deleting findings still active in another feed.
package finding
