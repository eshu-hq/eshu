// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package security serves graph-backed security posture query endpoints.
//
// It currently provides GET /api/v0/security/toxic-combinations
// (capability "security.toxic_combinations.list"), reading pre-materialized
// :ToxicCombinationFinding nodes from Neo4j strictly via indexed anchors
// (scope_id for scoped tokens, account_id when filtering by account, or the
// closed severity enum otherwise) with zero Postgres or SQL store coupling.
package security
