// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ownership projects and retracts derived DERIVED_OWNED_BY graph
// relationships connecting existing :CloudResource and :OciRegistryRepository
// nodes to existing owning :Repository nodes (#12462).
//
// Writes use MATCH-MATCH-MERGE keyed on {scope_id, evidence_source} so endpoint
// nodes are never fabricated and independent scopes never clobber one another.
// Pre-write bounded UNWIND endpoint checks count absent source or target nodes
// as endpoint_missing rather than false admissions. Retracts always execute
// sequentially through autocommit Executor.Execute calls (never ExecuteGroup).
package ownership
