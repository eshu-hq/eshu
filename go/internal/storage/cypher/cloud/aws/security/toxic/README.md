# Cloud AWS Security Toxic-Combination Reader & Writer

Reads bounded host risk signals from indexed Neo4j subgraphs (`reader.go`) and
upserts/retracts `:ToxicCombinationFinding` nodes and `INVOLVES_RESOURCE`
edges (`writer.go`) for Phase 3 compound host risk detection.

## Contracts

- **Indexed reads only (`reader.go`)**: every query anchors on unique or
  secondary indexes (`CloudResource.uid`, `SSMHostApplication.instance_id`,
  `SSMHostPlatform.instance_id`, `Repository.id`) in separate single-concern
  batches so multi-branch `OPTIONAL MATCH` Cartesian products never occur.
  Absent `:CloudResource` hosts are never fabricated.
- **Idempotent writes & sole-creator `DETACH DELETE` (`writer.go`)**:
  `ToxicCombinationFinding` nodes are MERGEd solely by `{uid: row.uid}` with
  `f.id = row.uid`, and `INVOLVES_RESOURCE` edges MATCH both endpoints on `uid`
  before MERGE. Generation-scoped and same-generation scope retracts anchor on
  `f.scope_id IN $scope_ids` and `f.evidence_source = $evidence_source`.

## Consumers

- `go/cmd/reducer` constructs `ToxicCombinationWriter`.
- `go/internal/reducer/toxic/combo` evaluates host signals and commits findings.
- `go/internal/storage/cypher/edge/materialized` registers the
  `toxic_combination_finding` family.
