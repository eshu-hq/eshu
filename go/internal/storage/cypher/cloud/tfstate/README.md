# storage/cypher/cloud/tfstate

`tfstate` writes and retracts canonical `(:TerraformStateResource)-[:APPLIED_AS]->(:CloudResource)` graph edges in Neo4j through the `storage/cypher` `Executor` abstraction.

## Key types and contracts

| Symbol | File | Purpose |
| --- | --- | --- |
| `AppliedAsEdgeWriter` | `applied_as_edge_writer.go` | Batched `MATCH-MATCH-MERGE` writer and sequential autocommit retract writer for `APPLIED_AS` edges. |
| `UpsertAppliedAsEdgesCypher` | `applied_as_edge_writer.go` | Static `UNWIND`-batched `MATCH (source:TerraformStateResource {uid: row.source_uid}) MATCH (target:CloudResource {uid: row.target_uid}) MERGE (source)-[rel:APPLIED_AS]->(target)` template. |
| `RetractAppliedAsEdgesCypher` | `applied_as_edge_writer.go` | Scoped `DELETE rel` template filtered by `rel.scope_id IN $scope_ids` and `rel.evidence_source = $evidence_source`. |

## Design invariants

- Endpoint nodes are NEVER fabricated: both `TerraformStateResource` and `CloudResource` are matched by their unique `uid` constraints before `MERGE`.
- `RetractAppliedAsEdges` MUST run via sequential `Execute`, NEVER `ExecuteGroup`, matching Eshu's managed-transaction `DELETE` safety contract.
