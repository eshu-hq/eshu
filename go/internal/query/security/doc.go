// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package security serves graph-backed security posture query endpoints.
//
// It provides GET /api/v0/security/toxic-combinations
// (capability "security.toxic_combinations.list") reading pre-materialized
// :ToxicCombinationFinding nodes and GET /api/v0/security/findings
// (capability "security.findings.list") reading normalized :CloudSecurityFinding
// nodes and their :AFFECTS links to :CloudResource nodes via strictly indexed
// anchors with zero Postgres or SQL store coupling.
package security
