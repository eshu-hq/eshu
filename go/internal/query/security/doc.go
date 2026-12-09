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
// via strictly indexed anchors, GET /api/v0/security/cve/{cve_id}/correlation
// (capability "security.cve.correlation") correlating advisory, code impact,
// provider alerts, OCI/SBOM records, active cloud findings, and toxic hosts,
// GET /api/v0/security/posture (capability "security.posture.summary")
// composing executive DevSecOps posture across code, cloud, secrets, collector
// readiness, and correlation coverage, and
// GET /api/v0/security/remediation/top-actions
// (capability "security.remediation.top_actions") deterministically ranking
// cross-domain remediation actions over abstract read-only graph, supply-chain,
// content, and status ports.
package security
