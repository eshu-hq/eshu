# rulepack

Executes validated `correlation-pack/v1` packs as reducer domains with one
generic handler.

## Flow

```mermaid
flowchart LR
  M[manifest.yaml + pack.yaml] --> C[Compile]
  C --> R[RegisterDomains]
  R --> G[registry loop]
  G --> H[Handler]
  H -->|ReadinessLookup| H
  H -->|FactReader snapshot| E[evaluator]
  E --> A[core admission]
  A --> W[generic node/edge/property writers]
```

## Manifest entry

| Field | Meaning |
| --- | --- |
| `file` | Pack path relative to the manifest directory (no `..`, no symlink). |
| `digest` | Pinned canonical sha256 (`pack.Digest`). Required for external packs. |
| `domain` | Reducer domain, `[a-z][a-z0-9_]{2,63}`. External packs cannot collide with built-in domains; first-party embedded packs may bind to declared built-in domains. |
| `worker_lane` | One of the four canonical lanes. |
| `readiness_keyspace`, `readiness_phase` | Both or neither. The keyspace must be a declared `phase.Keyspace`; the phase must be `canonical_nodes_committed`, the only phase the coarse waiting-phase deferral wakes on. |
| `readiness_entity_key_prefixes` | Optional list of entity-key prefixes for dual-key readiness gates (for example `["ec2_instance_node_materialization:", "aws_resource_materialization:"]`). |
| `provenance_prefix` | Required when the pack emits `node_properties`; must pass `generic.ValidateProvenancePrefix`. |
| `evidence_source` | Defaults to `reducer/rule-pack/<name>`. |
| `grants` | `node_labels` are the only labels a node output may create; `labels` are labels edges and `node_properties` may reference but never create; `edge_types` are the edge types it may write. |
| `edges` | Endpoint labels and identity keys (`source_key`/`source_keys`, `target_key`/`target_keys`) per granted edge type, plus optional `preserve_foreign_target_owner: true` (requires `target_label` in `grants.node_labels`) to fence edge creation/update on target node ownership. |
| `property_types` | Optional map of graph property name to native Neo4j type (`string`, `bool`, `int`, `string_list`); validated against declared outputs at compile time and parsed fail-closed at write time. |
| `publish_keyspace`, `publish_phase` | Both or neither. After a successful graph write the handler publishes this canonical-nodes phase so a downstream domain can gate on it. |
| `retract_nodes` | Defaults to true. Set false for shared identity nodes (`CidrBlock`, `PrefixList`, `SecurityGroupRule`) so one scope cannot delete a node another scope still references. |
| `delta_retraction` | Optional repository-scoped delta retraction config (`repo_path_fenced` with `repo_property`/`path_property`, or `candidate_paths_whole_repo` with `candidate_paths`) driven by same-snapshot `repository` facts. |
| `adopt_legacy_owner` | Optional boolean (embedded packs only; rejected fail-closed for external packs) enabling same-`evidence_source` legacy Tier-1 adoption (`rule_pack IS NULL`) on node, edge, and node_properties writes and retracts. Set it only on a pack that succeeds a retired writer with the same `evidence_source`; all 11 bundled AWS packs and both code-metadata packs opt in. |
| `adopt_unowned_stub_labels` | Optional label list (embedded packs only, requires `adopt_legacy_owner: true`, restricted to granted labels in the closed retired bare-MERGE stub allow-list: `CodeownerTeam`) enabling bare-`NULL`/`NULL` stub adoption on match. |
| `require_edge_endpoints` | Optional boolean requiring edge writes to use `CountedEdgeWriter` and defer with `NodesNotReadyError` (`rule_pack_nodes_not_ready`) if any submitted edge fails to match its endpoints. |

## Invariants

- Fail closed on schema, digest, grant, lane, and phase errors.
- Every evaluator decision goes through core admission first. Pack-only states
  map `conflict` to `ambiguous`, `superseded` to `stale`, `provisional` to
  `rejected`; the exact pack state stays in `DomainState`.
- An intent collision is terminal and typed (`IntentCollisionError`).
- Readiness misses use `readiness.RulePackNodesNotReadyFailureClass` with
  `domain` and `missing_phase` attributes, never a per-domain class.
- Reader errors (`*reader.RowLimitExceededError`, `*reader.DeltaBaseRefusedError`)
  keep their types through `%w`.
- Outputs of kind `finding` are admission-only and are never written.
- The intent's own scope is always read at the intent's generation for every
  input kind. `cross_scope` kinds add only other scopes' active rows, and the
  evaluator (`EvaluateForScope`) keeps `same_scope` inputs to the intent's scope.
- Node and edge writes set `PreserveForeignOwner`: a matched node or edge
  another writer owns keeps its properties and provenance, so scope- and
  repo-fenced retracts never delete it. Edges whose manifest binding sets
  `preserve_foreign_target_owner: true` additionally fence `MERGE` execution
  on target node ownership (`PreserveForeignTargetOwner`) so no edge is created
  or stamped onto a foreign-owned or bare-NULL target node while
  `require_edge_endpoints` still defers only on missing endpoints. Only embedded
  first-party packs that explicitly set
  `adopt_legacy_owner: true` set `AdoptLegacyUnpackedOwner` so pre-migration
  Tier-1 nodes and edges carrying the same `evidence_source` and
  `rule_pack IS NULL` upgrade cleanly; bare-`NULL`/`NULL` stub adoption
  (`AdoptUnownedStubOwner`) additionally requires an explicit
  `adopt_unowned_stub_labels` entry (closed allow-list: `CodeownerTeam`).
  Without the opt-in every generic writer fence is strict, so unopted embedded
  packs, foreign writers, and external packs never adopt or delete
  `rule_pack IS NULL` rows.
  Node retracts set `OrphanOnly` (`AND NOT EXISTS { (n)--() }
  DELETE n`), so retracting one scope after deleting its own edges never
  cascade-deletes surviving relationships from another scope or writer on a
  shared node.
- Identity keys are never listed as `node_properties` properties, on write or
  on retract.
- Write/retract ordering: retracts run `edge -> node_properties -> node`, and
  writes run `node -> node_properties -> edge`, so target nodes exist before
  edges reference them and edges are removed before node retracts.
- First-generation retract skip: attempt 1 of a scope's first generation
  (`PriorGenerationCheck` reports no older generation) skips the prior-output
  retract, unless any edge output declares `edge_identity_keys`. A keyed
  `MERGE` cannot match an unkeyed edge the same owner wrote before the keys
  existed, so a keyed pack always retracts first; otherwise an upgrade or a
  first-generation replay leaves the legacy edge beside the keyed one. The
  `skip_retract` field on the completion log shows which path ran.
- Source facts map `source_confidence` to a truth level (`inferred` is partial,
  unknown or blank is fallback), so weak evidence clamps output truth.
- `RegisterDomains` is all or nothing and returns an `undo` for tests.

## Telemetry

`eshu_dp_rule_pack_outputs_total{domain,outcome,resolution_mode}`,
`eshu_dp_rule_pack_skipped_total{domain,skip_reason}`,
`eshu_dp_rule_pack_stage_duration_seconds{domain,stage}`, span
`reducer.rule_pack`, and one `rule pack completed` log carrying the evaluator
`Stats`. A node row whose node another writer owns is not written
(`PreserveForeignOwner`); it counts as
`outputs_total{outcome="suppressed_foreign_owner",resolution_mode="node"}`,
appears as `suppressed_foreign_owner` in the completion log, and logs one WARN
per batch. A `node_properties` row whose target node does not exist matches
nothing; it counts as
`outputs_total{outcome="unmatched_target",resolution_mode="node_properties"}`,
appears as `unmatched_targets` in the completion log, and logs one WARN per
batch. `node` and `node_properties` report the rows Neo4j matched and wrote;
`edge` reports the submitted edge rows; `suppressed_foreign_owner` and
`unmatched_target` report skipped rows; `retracted` counts retract operations
(one per output definition per generation), not rows.
`Result.CanonicalWrites` counts written rows only.

## Configuration

`ESHU_RULE_PACK_DIR` opts in an operator pack directory (see
`go/internal/app/reducer`). `specs/schemas/rule-pack-manifest.v1.schema.json`
documents the `rule-pack-manifest/v1` shape in lockstep with
`manifest_schema_test.go`, and `templates/rule-pack/` provides a validated
starter pack and manifest checked by `template_starter_test.go`.
