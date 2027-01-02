// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package generic provides schema-driven Neo4j node, edge, and node-property
// writers backed by the storage/cypher Executor seam.
//
// Every Cypher token interpolated by GenericNodeWriter, GenericEdgeWriter, and
// GenericNodePropertyWriter is validated fail-closed before any statement is
// built: node labels against graph.IsRegisteredLabel, identity keys against
// one complete uniqueness, node-key, or uid-lookup (Rationale) key group from
// graph.IdentityKeyGroupsForLabel, edge types against edgetype.IsRegistered,
// and property identifiers against the static Cypher identifier allowlist.
//
// All writes standardize provenance and epistemic metadata (scope_id,
// generation_id, evidence_source, truth_level, source_fact_id, rule_pack,
// rule_pack_version) with explicit nil values for absent optional fields
// (GenericEdgeWriter binds batch-constant provenance via statement parameters
// and promotes optional fields to per-row parameters automatically when any
// row overrides them; a non-empty batch Provenance.GenerationID always wins
// over a row-level generation_id, so a per-row generation_id override only
// applies when the batch GenerationID is empty), strip nested maps (including Postgres attributes maps)
// that Neo4j cannot store as node or edge properties, and integrate
// search.Dialect for Neo4j infra search key maintenance. GenericNodePropertyWriter
// requires a non-empty ProvenancePrefix on every write and retract spec (and
// forbids targeting unprefixed primary provenance properties) so property
// updates and REMOVE retractions never overwrite or erase the underlying
// node's primary ownership metadata.
//
// Upsert batches dispatch through GroupExecutor.ExecuteGroup when supported
// (falling back to sequential Execute), while every retract dispatches
// sequentially through Execute (never ExecuteGroup) with scope-fenced DELETE,
// DETACH DELETE, or REMOVE predicates so foreign-scope and foreign-writer
// state is never modified.
//
// CloudEdgeWriter wraps GenericEdgeWriter with provider-prefixed dynamic
// CloudResource relationship edge upserts and scope/UID-anchored retracts
// shared by the AWS, GCP, and Azure relationship edge writers.
//
// Retract rule_pack fences are strict (rule_pack = $rule_pack) by default.
// A spec's AdoptLegacyUnpackedOwner flag widens them, and the owned-node
// upsert guard, to also adopt same-evidence_source rows whose rule_pack is
// NULL, using the single conjunct coalesce(rule_pack, $rule_pack) =
// $rule_pack. Only the declared successor of a retired writer with the same
// evidence_source may set it; adoption with a blank RulePack fails closed
// with ErrAdoptRequiresRulePack.
package generic
