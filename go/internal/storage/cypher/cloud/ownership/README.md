# Cloud Resource Ownership Cypher Writer

## Purpose

`storage/cypher/cloud/ownership` persists and retracts derived
`:DERIVED_OWNED_BY` edges produced by
`DomainCloudResourceOwnershipCorrelation` (`go/internal/reducer/cloud/ownership`,
issue #12462).

## Graph Contract

- **Edge type:** `DERIVED_OWNED_BY` (`edgetype.DerivedOwnedBy`)
- **Endpoints:**
  - `(:CloudResource {uid})-[:DERIVED_OWNED_BY {scope_id, evidence_source}]->(:Repository {id})`
  - `(:OciRegistryRepository {uid})-[:DERIVED_OWNED_BY {scope_id, evidence_source}]->(:Repository {id})`
- **Identity properties:** `{scope_id, evidence_source}` with default
  `EvidenceSource = "reducer/cloud-resource-ownership"`.
- **Stamped properties:** `source_confidence = "derived"`,
  `provenance_tier = "derived_ownership"`, `match_basis`, `match_key`,
  `confidence`, `evidence_kinds`, `resource_type`, `scope_id`, `generation_id`,
  `evidence_source`, and `evidence_refs` (optional sorted source locations,
  for example `<workflow_path>:<line>` for `workflow_lambda_deploy_target`;
  null for graph-path tiers, #12978).

## Write & Retract Guarantees

- **No node fabrication:** Both endpoints are `MATCH`ed on unique indexed keys
  (`CloudResource.uid`, `OciRegistryRepository.uid`, `Repository.id`).
- **Pre-write endpoint existence check:** When a `PostureExistenceReader` is
  wired, `WriteDerivedOwnershipEdges` runs bounded `UNWIND` probes before
  upserting and returns exact per-`(resource_type, match_basis)` counts in
  `DerivedOwnershipWriteResult` (`AdmittedByKey` / `MissingByKey`) so rows
  targeting missing endpoints never inflate `admitted`.
- **Sequential autocommit retract:** `RetractDerivedOwnershipEdges` runs both
  `CloudResource` and `OciRegistryRepository` delete statements sequentially
  via `executor.Execute` (never `ExecuteGroup`) and reports the deleted edge
  count.
