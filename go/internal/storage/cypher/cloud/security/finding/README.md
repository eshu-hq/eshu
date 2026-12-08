# Cloud Security Finding Cypher Writer

Upserts and retracts `:CloudSecurityFinding` nodes and `AFFECTS` edges in Neo4j /
NornicDB (`graph_writer.go`, `merge.go`) for `DomainCloudSecurityFindingMaterialization`.

## Contracts

- **Deterministic UID & Cross-Source Coalescing**: `:CloudSecurityFinding`
  nodes are `MERGE`d on `{uid: row.uid}` with `f.id = row.uid`. Each contributing
  `(scope_id, source_service)` pair is recorded in `source_contributions_json`
  and merged in priority order (`guardduty` > `inspector2` > `config` >
  `health` > `securityhub`), preserving highest-fidelity detail, earliest
  `first_seen_at`, latest `last_seen_at`, max severity, and unioned `AFFECTS`
  resource anchors.
- **No Placeholder Resource Fabrication**: `:AFFECTS` edges `MATCH` existing
  `CloudSecurityFinding {uid}` and `CloudResource {uid}` nodes before `MERGE`.
- **Per-Source Lifecycle Retraction**: `RetractSourceRecords` deletes stale
  `AFFECTS` edges and removes only the target `(scope_id, source_service)`'s
  prior-generation contributions. When another active source service still owns
  the same coalesced finding, the node is downgraded to the surviving sources
  rather than deleted; otherwise the sole-creator `DETACH DELETE` runs
  sequentially outside grouped transactions.

## Telemetry

Emits Cypher execution via the injected `storage/cypher.Executor` and reads via
`PostureExistenceReader` with retryable Neo4j error wrapping.
