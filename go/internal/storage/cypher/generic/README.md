# Generic Cypher Writers

## Purpose

`generic` provides schema-driven Neo4j node, edge, and node-property writers
backed by the `storage/cypher` `Executor` seam. Instead of writing bespoke
single-purpose Cypher writer structs for each reducer domain or declarative
`correlation-pack/v1` rule pack, callers supply a validated spec and rows to
`GenericNodeWriter`, `GenericEdgeWriter`, or `GenericNodePropertyWriter`.

## Ownership boundary

This package owns schema-validated Cypher statement assembly, standardized
provenance and `truth_level` stamping, nested map stripping, `search.Dialect`
integration, and upsert/retract dispatch for generic graph writes.

It does not own:
- node label or identity-key registries (`internal/graph`),
- edge-type registries (`internal/graph/edgetype`),
- backend drivers, connection pools, or retry policy (`internal/storage/cypher`),
- rule-pack evaluation or admission (`internal/correlation`, `internal/reducer`).

## Internal structure

```text
generic/
  doc.go             — package godoc contract
  provenance.go      — TruthLevel, Provenance, nested map stripping, explicit-nil stamping
  validate.go        — fail-closed label, edge-type, identity-key, and property validators
  dispatch.go        — GroupExecutor upsert dispatch and sequential Execute retract dispatch
  node_writer.go         — GenericNodeWriter (batched UNWIND/MERGE/SET, identity/scope DETACH DELETE)
  node_writer_retract.go — repo-anchored and repo+path-fenced GenericNodeWriter retracts
  edge_writer.go         — GenericEdgeWriter (two-MATCH MERGE with optional relationship identity keys and foreign-owner/target-owner fences)
  edge_writer_counted.go — WriteEdgesCounted reporting matched endpoint row counts
  edge_writer_retract.go — scope-fenced, anchored source-ID, repo-anchored, and target repo+path-fenced GenericEdgeWriter retracts
  cloud_edge_writer.go   — CloudEdgeWriter (parameterized GenericEdgeWriter wrapper for dynamic AWS_/GCP_/AZURE_ CloudResource edges)
  property_writer.go     — GenericNodePropertyWriter (never-create property SET, prefixed provenance, scope-fenced REMOVE)
  legacy.go              — rule_pack retract fence builder: strict by default, opt-in legacy (rule_pack IS NULL) adoption
```

## Exported surface

- `TruthLevel` (`TruthLevelExact`, `TruthLevelDerived`, `TruthLevelHeuristic`) and `Provenance`.
- `ValidateLabel`, `ValidateEdgeType`, `ValidateIdentityKeys`, `ValidatePropertyName`, `ValidateRowToken`.
- `GenericNodeWriter` (`NewGenericNodeWriter`, `NewGenericNodeWriterWithDialect`, `WriteNodes`, `WriteNodesCounted` (reports rows written; with `PreserveForeignOwner` a foreign-owned node is not counted; `AdoptLegacyUnpackedOwner` permits opted-in embedded packs to adopt same-source legacy unpacked Tier-1 nodes, and `AdoptUnownedStubOwner` additionally permits adopting bare-NULL legacy stubs without overriding foreign writers; fails closed with `ErrCountedWriteUnsupported` without a counted-write executor), `RetractNodes`, `RetractNodesByScope`, `RetractNodesByRepoIDs`, `RetractNodesByRepoPaths`).
- `GenericEdgeWriter` (`NewGenericEdgeWriter`, `WriteEdges` (supports parallel edges via `RelationshipIdentityKeys`), `WriteEdgesCounted` (reports matched-endpoint edge writes so callers can fail closed when endpoints are not yet materialized), `RetractEdges`, `RetractEdgesBySourceIDs`, `RetractEdgesByPairs` (exact source/target pair, scope- and owner-fenced, composite identities), `RetractEdgesByRepoIDs`, `RetractEdgesByTargetRepoPaths`).
- `CloudEdgeWriter` (`NewCloudEdgeWriter`, `Write`, `Retract`, `RetractByUIDs`, `ValidatePrefixedCloudRelationshipType`, shared upsert/retract Cypher templates) — parameterized wrapper over `GenericEdgeWriter` used by the AWS, GCP, and Azure CloudResource relationship writers.
- `GenericNodePropertyWriter` (`NewGenericNodePropertyWriter`, `NewGenericNodePropertyWriterWithDialect`, `NewGenericNodePropertyWriterWithExistenceReader`, `WriteNodeProperties`, `RetractNodeProperties`, `RetractNodePropertiesByIDs`).

See `doc.go` for the godoc contract.

## Dependencies

- `internal/graph` — `IsRegisteredLabel`, `IdentityKeyGroupsForLabel`
- `internal/graph/edgetype` — `IsRegistered`
- `internal/storage/cypher` — `Executor`, `GroupExecutor`, `PostureExistenceReader`, `Statement`, `BuildBatchedStatements`, `ChunkStrings`, `ValidateStaticGraphToken`, `WrapRetryableNeo4jError`
- `internal/storage/cypher/infra/search` — `Dialect`, `MustDialect`, `Statement`, `Fields`

## Telemetry

This package registers no metrics, spans, or loggers directly. Every emitted
statement sets `StatementMetadataPhaseKey`, `StatementMetadataEntityLabelKey`,
and `StatementMetadataSummaryKey`, and routes errors through
`WrapRetryableNeo4jError`, so upstream `InstrumentedExecutor` and reducer
telemetry observe generic writes identically to bespoke canonical writers.

## Gotchas / invariants

- **Fail-closed schema validation:** every label must satisfy
  `graph.IsRegisteredLabel`, every identity key set must match one complete
  uniqueness, node-key, or `uid`-lookup (`Rationale`) key group from
  `graph.IdentityKeyGroupsForLabel` (rejecting subsets such as
  `Function{name}` or cross-group mixes such as `Repository{id, path}`), every
  edge type must satisfy `edgetype.IsRegistered`, and every property name must
  match `[A-Za-z_][A-Za-z0-9_]*` (excluding `"attributes"`).
- **Standardized provenance and explicit `nil`:** every write stamps
  `scope_id`, `generation_id`, `evidence_source`, `truth_level`,
  `source_fact_id`, `rule_pack`, and `rule_pack_version`. Empty optional
  fields are written as explicit `nil` so Neo4j `SET` clears stale values
  without missing-key errors. `GenericEdgeWriter` binds batch-constant
  provenance via statement parameters (`$scope_id`, `$generation_id`, etc.)
  and promotes optional fields (`generation_id`, `source_fact_id`,
  `rule_pack`, `rule_pack_version`) to per-row parameters automatically when
  any row overrides them. A non-empty batch `Provenance.GenerationID` always
  wins over a row-level `generation_id`; the per-row override only applies when
  the batch `GenerationID` is empty.
- **No nested maps:** `attributes` and any nested map values are stripped
  before reaching Neo4j without mutating caller input rows.
- **Never fabricate missing endpoints:** `GenericEdgeWriter` uses two `MATCH`
  clauses before `MERGE`; `GenericNodePropertyWriter` uses `MATCH ... SET` (or
  existence-prefiltered `MERGE` when backed by a `PostureExistenceReader`).
- **Mandatory non-empty `ProvenancePrefix` for property writes/retracts:**
  `GenericNodePropertyWriter` rejects empty or whitespace `ProvenancePrefix`
  values and rejects targeting unprefixed primary provenance properties so
  property `SET` and `REMOVE` operations never overwrite or erase the
  underlying node's primary `scope_id` or `evidence_source`.
- **Foreign-owner guard:** `NodeWriteSpec.PreserveForeignOwner` and
  `EdgeWriteSpec.PreserveForeignOwner` switch the upsert to `ON CREATE SET`
  plus an `ON MATCH SET` that assigns each value only when the node's or
  relationship's `evidence_source` and `rule_pack` equal the incoming write's
  (with `AdoptLegacyUnpackedOwner` widening same-source `rule_pack IS NULL`
  legacy adoption). `EdgeWriteSpec.PreserveForeignTargetOwner` additionally
  wraps the edge `MERGE` in a `FOREACH` ownership guard on `target` so edges
  are never created or modified on foreign-owned or bare-NULL target nodes
  while `WriteEdgesCounted` continues to count matched endpoint pairs. A node
  or edge another writer created keeps its properties and provenance, so
  retracts under this writer's evidence source never match or delete it.
- **Strict rule_pack fence, opt-in legacy adoption:** every node, edge, and
  node_properties retract fences on `<alias>.rule_pack = $rule_pack` by
  default. `AdoptLegacyUnpackedOwner` (on `NodeRetractSpec`, `EdgeRetractSpec`,
  `NodeRepoRetractSpec`, `EdgeRepoRetractSpec`, and `NodePropertyRetractSpec`)
  widens the fence to the single conjunct
  `coalesce(<alias>.rule_pack, $rule_pack) = $rule_pack`, still fenced by the
  same `evidence_source`, so a retired same-evidence_source writer's
  `rule_pack IS NULL` rows are cleaned up. `evidence_source` alone does not
  name a single owner (any pack may choose any value), so only a caller that
  is the declared successor of that retired writer may opt in; the rulepack
  Handler sets it only for embedded packs with `adopt_legacy_owner: true`.
  Any adoption flag with a blank `RulePack` fails closed with
  `ErrAdoptRequiresRulePack`. The counted node `RETURN` compares the
  post-`SET` `coalesce(n.rule_pack, '')` strictly, so adopted rows (stamped
  before `RETURN`) count and suppressed legacy rows do not.
- **Sequential retract dispatch:** every retract (`RetractNodes`,
  `RetractNodesByScope`, `RetractEdges`, `RetractEdgesBySourceIDs`,
  `RetractNodeProperties`, `RetractNodePropertiesByIDs`) executes sequentially
  through `Execute`, never `ExecuteGroup`, with scope- and writer-fenced
  predicates so foreign-scope or foreign-writer graph state is never touched.
- **Production dialect wiring:** production code instantiating
  `GenericNodeWriter` or `GenericNodePropertyWriter` must use the
  `*WithDialect` constructors with `search.DialectForBackend`.

## Related docs

- `docs/internal/design/ecosystem-scaling-architecture.md` — ADR-007 Pillar 4
- `go/internal/graph/README.md` — registered label and identity-key allowlists
- `go/internal/storage/cypher/README.md` — shared `Executor` and retry contracts
