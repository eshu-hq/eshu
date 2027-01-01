# Runtime Declaration Graph Writes

The `runtime_declaration_projection` reducer domain (#8816) writes one
`RuntimeDeclaration` node per declared runtime version and links it from its
repository: `Repository-[:DECLARES_RUNTIME]->RuntimeDeclaration`. This page
records the schema those writes depend on, the current write and retract
shapes, and the plans measured for the pre-migration writer in #8816.

## Schema

| Statement | Backend | Purpose |
| --- | --- | --- |
| `runtime_declaration_identity`: unique `(repo_id, relative_path, line_number, runtime, order_index)` | Neo4j | The MERGE key. One node per token on a pin-file line. |
| `runtime_declaration_runtime_major`: range index on `(runtime, version_major)` | Neo4j | The version-threshold read, such as Node below 20 (#8817). NornicDB also runs the statement but registers a composite index under its first property only, so there it backs the `runtime` equality alone; this page claims only the Neo4j plan. |
| `nornicdb_runtime_declaration_repo_id_lookup` on `repo_id` | NornicDB | NornicDB drops composite constraints, so the MERGE needs a single-property lookup. |

`RuntimeDeclaration` and `DECLARES_RUNTIME` are written through the bundled
`runtime_declaration_projection` rule pack (`rulepack.Handler` +
`cypher/generic` node and edge writers). Both node and edge writes preserve
foreign-owned keys (`PreserveForeignOwner` / `PreserveForeignTargetOwner`), and
node retracts are `OrphanOnly` (`NOT EXISTS { (n)--() } DELETE n`) after fenced
edge retraction so surviving relationships from other scopes or writers are
never cascade-deleted.

## Write and retract shapes

The bundled pack sets `adopt_legacy_owner: true`, so every write and retract
below runs with legacy adoption on. Upsert and retract adopt pre-migration
rows with different predicates.

- Upsert:
  1. `GenericNodeWriter.WriteNodesCounted`: `UNWIND $rows`, `MERGE` each
     `RuntimeDeclaration` on its five-part key with `ON CREATE SET` and an
     ownership-fenced `ON MATCH SET`. The fence is
     `ownedNodeAdoptLegacyPredicate` (`node_writer.go`): the node is owned when
     `evidence_source` matches and either `rule_pack` matches or the node has
     `rule_pack IS NULL` and the row carries a non-empty `rule_pack`. A node
     owned by another writer or pack keeps its properties.
  2. `GenericEdgeWriter.WriteEdgesCounted`: `UNWIND $rows`, `MATCH` the
     existing `Repository` by `id`, `MATCH` the `RuntimeDeclaration` by its
     five-part key, and `MERGE` the `DECLARES_RUNTIME` edge inside a
     target-ownership-fenced `FOREACH`. The edge fence is the same adoption
     shape (`ownedEdgePredicate` with adoption on, `edge_writer.go`). A
     missing `Repository` endpoint fails closed with a retryable deferral;
     skipped foreign-owned targets are counted and do not defer.
- Retract: every retract statement fences on `evidence_source` and adopts with
  the single conjunct `coalesce(<alias>.rule_pack, $rule_pack) = $rule_pack`
  (`rulePackAdoptPredicate`, `legacy.go`). It is never an `OR`, so retract
  `WHERE` blocks stay conjunctive. `Handler.retract` (`rulepack/apply.go`)
  retracts edges before nodes, and every node retract is `OrphanOnly: true`
  (`DELETE n` only when `NOT EXISTS { (n)--() }`).
- Repository-scoped path (`repo_path_fenced`): when the snapshot carries
  repository facts, `useDelta` is true and `retractDeltaOutput` runs. For
  edges it calls `RetractEdgesByRepoIDs` for repositories on a full
  generation, then `RetractEdgesByTargetRepoPaths` for the changed and deleted
  `relative_path` values of delta repositories. For nodes it calls
  `RetractNodesByRepoIDs`, then `RetractNodesByRepoPaths`, both with
  `OrphanOnly: true`. A `.nvmrc` change in one repository cannot delete
  another repository's declarations or the same repository's other files.
- Scope-level path: only when `useDelta` is false, `retractScopeOutput` calls
  `RetractEdges` and then `RetractNodesByScope` (`OrphanOnly: true`), fenced by
  `(scope_id, evidence_source, rule_pack)`.

## Historical measured plans (pre-migration, #8816)

These plans were measured in #8816 against the dedicated runtime-declaration
writer that this pack replaced. They are a baseline for the same statement
shapes, not a measurement of the `cypher/generic` writers. Claiming these
numbers for the generic writers needs a new `PROFILE` run.

| Statement | Operators | DB hits | Time |
| --- | --- | ---: | --- |
| `node` below 20, ordered by the key, `LIMIT 50` | `NodeIndexSeek` on `runtime_declaration_runtime_major`, `Top` | 50,061 | 1 + 29 ms warm (570 + 220 ms cold) |
| Production upsert, 500 rows (half new keys) | `MergeUniqueNode`, `LockingMerge`, `Expand(Into)` | 19,408 first run, 14,416 replay | 106 ms, then 48 ms |
| Whole-repository retract, 1 repository | `NodeUniqueIndexSeek(Locking)` on `Repository.id`, `Expand(All)` | 52 | under 1 ms |
| Whole-repository retract, 50 repositories | same | 2,620 | under 1 ms |
| Delta retract, 50 repositories with 2 paths each | `Unwind`, `NodeUniqueIndexSeek(Locking)`, `Expand(All)` | 2,224 | under 1 ms |

In those #8816 plans no statement contained `NodeByLabelScan` or
`AllNodesScan`, read cost grew with the number of matching declarations rather
than the label size, the upsert replay created no node, and the delta retract
removed only the listed paths.
