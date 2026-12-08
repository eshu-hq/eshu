// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package broad owns the AWS IAM broad/wildcard grant Cypher writer (WildcardScopeWriter),
// persisting private :IAMWildcardScope evidence nodes and
// (:CloudResource)-[:CAN_PERFORM_BROAD]->(:IAMWildcardScope) edges under
// reducer/iam-broad-grant.
//
// Principal :CloudResource nodes are MATCHed (never fabricated), and
// generation-scoped retraction removes prior-generation :IAMWildcardScope nodes
// (generation_id <> $generation_id) via DETACH DELETE dispatched sequentially
// through Executor.Execute while preserving :CloudResource nodes.
package broad
