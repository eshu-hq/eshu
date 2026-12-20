// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package security serves security posture and cross-domain CVE correlation
// query endpoints.
//
// It provides GET /api/v0/security/toxic-combinations
// (capability "security.toxic_combinations.list") reading pre-materialized
// :ToxicCombinationFinding nodes, GET /api/v0/security/findings
// (capability "security.findings.list") and GET /api/v0/security/findings/summary
// (capability "security.findings.summary") reading normalized
// :CloudSecurityFinding nodes and their :AFFECTS links to :CloudResource nodes
// via strictly indexed anchors (including ±15h-widened indexed time-range
// bounds with Cypher CASE-guarded exact-instant datetime() pushdown and promoted
// actor identity properties; synthetic is_sample=true findings are excluded by
// default with include_samples=true opt-in on list/summary and unconditional
// exclusion on posture and remediation endpoints via buildFindingPredicates) while inspecting active-generation AWS
// aws_warning facts (warning-backed unread / claim-budget-exhausted,
// cap-truncated, not-subscribed, and scope/warning-cap-truncated gaps;
// DISABLED Inspector v2 accounts or zero-detector GuardDuty regions that emit
// no warning do not trigger coverage.not_subscribed, and count-aggregation
// metadata warnings such as ListFindingAggregations are excluded) scoped by
// source_service and caller grants to emit truth.omissions and downgrade fresh
// truth to stale (with missing_collector_completion when scopes were unread),
// GET /api/v0/security/findings/coverage (capability "security.findings.coverage")
// exposing the bounded, grant-scoped per-account, per-region AWS scan coverage
// matrix derived from active-generation aws_service_attempt and aws_warning
// facts across guardduty, securityhub, inspector2, and config, GET /api/v0/security/cve/{cve_id}/correlation
// (capability "security.cve.correlation") correlating advisory, code impact,
// provider alerts, OCI/SBOM records, active cloud findings, and toxic hosts,
// GET /api/v0/security/posture (capability "security.posture.summary")
// composing executive DevSecOps posture across code, cloud, secrets, collector
// readiness, and correlation coverage under one read budget
// (ESHU_QUERY_SECURITY_POSTURE_TIMEOUT via ResolvePostureTimeout; each leg
// outcome is counted by eshu_dp_query_security_posture_leg_outcomes_total), and
// GET /api/v0/security/remediation/top-actions
// (capability "security.remediation.top_actions") deterministically ranking
// cross-domain remediation actions over abstract read-only graph, supply-chain,
// content, and status ports, GET /api/v0/security/remediation/resources
// (capability "security.remediation.resources") rolling up per-resource finding
// counts, ownership, Terraform state addresses, toxic risk scores, and
// collector cap status, GET /api/v0/security/network/security-groups
// (capability "security.network.security_groups") reporting AWS EC2 security
// group ingress/egress posture, ENI attachments, and risk flags,
// GET /api/v0/cloud/security-groups/rules (same capability) listing structured
// security-group rules with public-exposure classification and redacted
// private CIDRs, and
// GET /api/v0/security/edge/cloudflare (capability "security.edge.cloudflare")
// reporting Cloudflare DNS, Zone, WAF Ruleset, and Access app origin-bypass
// posture with downstream toxic host counts, and
// GET /api/v0/security/cloudtrail/activity (capability
// "security.cloudtrail.activity.list", delegated to query/security/cloudtrail)
// serving active-generation bounded CloudTrail activity summaries with
// NOT_OBSERVED reason reporting (permission_denied vs uncollected).
package security
