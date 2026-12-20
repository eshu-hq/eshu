// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package finding implements the Cypher node/edge writers and lifecycle
// retracters for normalized :CloudSecurityFinding,
// :ResourceVulnerabilityPosture, and :TrustedAdvisorCheck graph nodes,
// verified :AFFECTS correlation edges to existing :CloudResource and
// :ContainerImage nodes, and GuardDuty detector archived count metadata.
//
// Cross-source deduplication coalesces multiple finding feeds (such as GuardDuty
// direct and Security Hub ASFF, or delegated-admin and member-account scopes
// under eshu-hq/eshu#13074) onto a single deterministic :CloudSecurityFinding
// node while preserving per-(scope_id, source_service) contributions in
// source_contributions_json and contributing scopes in scope_ids so
// superseding-generation retraction isolates each (scope_id, source_service)
// without deleting findings still active in another feed or scope.
//
// Tenant and retraction invariants:
//   - Candidate discovery probes f.scope_id IN $scope_ids,
//     f.account_id IN $account_ids, and contributing-scope membership
//     any(s IN coalesce(f.scope_ids, []) WHERE s IN $scope_ids), so a delegated
//     admin scope retracts member-account contributions (including vanished
//     members) without deleting any other scope's contribution or a node that
//     retains one.
//   - :AFFECTS edges strictly MATCH existing :CloudResource or :ContainerImage
//     nodes resolved within the finding's own account and AWS scope partition
//     (resource.account_id == finding.account_id); member accounts without
//     activation materialize edge-less and never fabricate placeholder nodes.
//   - Production callers wire a non-nil PostureExistenceReader so coalesced
//     cross-scope nodes downgrade rather than taking the no-reader DETACH
//     DELETE fallback. In no-reader mode, RetractFindingsCypher and
//     RetractScopeFindingsCypher stay primary-scope-only (f.scope_id IN
//     $scope_ids) so fallback fails safe stale rather than deleting a coalesced
//     node primary-owned by another scope, while RetractAffectsEdgesCypher
//     widens f with any(s IN coalesce(f.scope_ids, []) WHERE s IN $scope_ids)
//     and preserves the rel.scope_id IN $scope_ids edge ownership guard.
//   - The Postgres FindingStore read model (storage/postgres/cloudposture) keys
//     on (scope_id, provider, source_service, dedup_key) with account_id as a
//     plain column and prunes strictly by scope_id, so admin-scope rows carry
//     member account_ids under the admin scope without reaching member-scope
//     rows on prune.
package finding
