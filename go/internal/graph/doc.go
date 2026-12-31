// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package graph defines the source-local graph write contract and the Cypher
// builders used by writers and schema bootstrap.
//
// Writer is the narrow per-scope-generation write interface; Materialization
// and Record are its inputs. The package also owns Cypher statement and
// executor types kept here to avoid an import cycle with storage/cypher,
// canonical entity merge builders, batched UNWIND helpers, and the
// EnsureSchema constraint and index contract for Neo4j. Schema setup owns the
// SourceLocalRecord identity constraint required for source-local MERGE
// performance, keeps parser-matured infrastructure labels indexed before
// canonical writers upsert them, adds digest/tag-ref lookup support for OCI
// registry projection labels, and adds uid lookup support for reducer-owned
// IncidentRoutingEvidence nodes. The uid constraints include WorkItem,
// DocumentationDocument, and DocumentationSection (#12263), and Neo4j drops
// the retired documentation_section_uid index before it creates them.
// SchemaApplicationForBackend exposes the fingerprint and
// explicit compatibility list that graph-writing runtimes check before startup.
// HasUIDUniquenessConstraint exposes the uid-constrained label set to readers,
// so a by-id read can anchor on the uid index only where the schema creates it.
// HasIDUniquenessConstraint does the same for id-keyed labels (Repository,
// Workload, WorkloadInstance), derived from the constraint DDL, so a single
// Neo4j anchor can seek both kinds of key (#7380).
// UIDUniquenessConstrainedLabels and IDUniquenessConstrainedLabels enumerate
// the two sets, sorted, so the Neo4j entity-context anchor can seek every
// constrained label without a hand-kept list (#7212).
// IsRegisteredLabel, IdentityKeyGroupsForLabel, IdentityKeysForLabel, and
// RegisteredLabels expose the complete schema-registered node label allowlist
// and per-label uniqueness/node-key and uid-lookup identity key groups derived
// from uidConstraintLabels, schemaConstraints, and neo4jUIDLookupIndexes (such
// as Rationale) so schema-driven graph writers validate labels and exact
// identity key groups fail-closed. IdentityKeysForLabel returns the sorted
// union of properties participating in any registered identity key group on a
// label; MERGE callers should use IdentityKeyGroupsForLabel for exact
// identity-group matching.
// Schema setup emits bounded progress logs for every DDL statement and treats context
// deadline or cancellation as a fail-fast signal. Generic DDL warnings remain
// non-fatal for permissive callers, while the strict schema helper returns an
// error after any non-context statement failure so deployment bootstrap does not
// mark a partial graph schema as applied.
//
// The schema is also the source of the write-side key-size guard (#7058):
// SchemaIndexKeys derives every node label's and relationship type's indexed
// property keys from the same DDL (SchemaIndexKeysByLabel filters to node
// labels), and GuardIndexKeyWrites uses them to drop any statement row that
// would put more than MaxIndexKeyBytes into one index key, so a single
// oversized source value skips one node instead of failing the atomic write it
// rides in. A new index is covered without touching any writer. The guard reads
// the write shapes Eshu writers emit; UnanalyzedIndexWrites reports any write
// to an indexed node label or relationship type in a shape it cannot read, so
// an unrecognized shape is loud rather than silently unguarded.
//
// Leaf symbols (cypher, entity) in this package alias
// github.com/eshu-hq/eshu-sdk/runtimecontract/graph for core callers
// (eshu-sdk#143 AC3); behavior is owned by the SDK package with zero behavior
// change. schema_infra_search_key.go stays byte-identical to the frozen graph
// schema and is lockstep-tested against the SDK package.
package graph
