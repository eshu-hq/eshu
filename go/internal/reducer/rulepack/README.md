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
| `edges` | Endpoint labels and identity keys per granted edge type. |
| `property_types` | Optional map of graph property name to native Neo4j type (`string`, `bool`, `int`, `string_list`); validated against declared outputs at compile time and parsed fail-closed at write time. |
| `publish_keyspace`, `publish_phase` | Both or neither. After a successful graph write the handler publishes this canonical-nodes phase so a downstream domain can gate on it. |
| `retract_nodes` | Defaults to true. Set false for shared identity nodes (`CidrBlock`, `PrefixList`, `SecurityGroupRule`) so one scope cannot delete a node another scope still references. |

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
- Node writes set `PreserveForeignOwner`: a matched node another writer owns
  keeps its properties and provenance, so the scope-fenced node retract never
  deletes it. Node retracts set `OrphanOnly` (`AND NOT EXISTS { (n)--() }
  DELETE n`), so retracting one scope after deleting its own edges never
  cascade-deletes surviving relationships from another scope or writer on a
  shared node.
- Identity keys are never listed as `node_properties` properties, on write or
  on retract.
- Write/retract ordering: retracts run `edge -> node_properties -> node`, and
  writes run `node -> node_properties -> edge`, so target nodes exist before
  edges reference them and edges are removed before node retracts.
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
`go/internal/app/reducer`).
