// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package generic provides schema-driven Neo4j node, edge, and node-property
// writers backed by the storage/cypher Executor seam.
//
// Every Cypher token interpolated by GenericNodeWriter, GenericEdgeWriter, and
// GenericNodePropertyWriter is validated fail-closed before any statement is
// built: node labels against graph.IsRegisteredLabel, identity keys against
// exact uniqueness/node-key groups in graph.IdentityKeyGroupsForLabel, edge
// types against edgetype.IsRegistered, and property identifiers against the
// static Cypher identifier allowlist.
//
// All writes standardize provenance and epistemic metadata (scope_id,
// generation_id, evidence_source, truth_level, source_fact_id, rule_pack,
// rule_pack_version) with explicit nil values for absent optional fields,
// strip nested maps (including Postgres attributes maps) that Neo4j cannot
// store as node or edge properties, and integrate search.Dialect for Neo4j
// infra search key maintenance. GenericNodePropertyWriter requires a non-empty
// ProvenancePrefix on every write and retract spec (and forbids targeting
// unprefixed primary provenance properties) so property updates and REMOVE
// retractions never overwrite or erase the underlying node's primary ownership
// metadata.
//
// Upsert batches dispatch through GroupExecutor.ExecuteGroup when supported
// (falling back to sequential Execute), while every retract dispatches
// sequentially through Execute (never ExecuteGroup) with scope-fenced DELETE,
// DETACH DELETE, or REMOVE predicates so foreign-scope and foreign-writer
// state is never modified.
package generic
