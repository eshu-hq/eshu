# Cloud AWS IAM Broad/Wildcard Grant Writer

Projects wildcard, service-full, admin, resource-wildcard, and negated-selector
IAM permissions into `:IAMWildcardScope` nodes and `CAN_PERFORM_BROAD` edges
under `reducer/iam-broad-grant`.

## Exported surface

- `WildcardScopeWriter` (`NewWildcardScopeWriter`) — batched Cypher writer for `:IAMWildcardScope` nodes
  and `CAN_PERFORM_BROAD` edges with `DETACH DELETE` retraction.
- `WildcardScopeUpsertCypher`, `RetractIAMBroadGrantsCypher` — production Cypher
  templates referenced by the `#6228` retract registry.

## Consumers

- `go/cmd/reducer` constructs `WildcardScopeWriter` for `IAMCanPerformMaterializationHandler`.
- `go/internal/storage/cypher/edge/materialized` registers `iam_broad_grant`
  (`retractKindEvidenceNodeDetach`).

## Invariants

- `MATCH (p:CloudResource {uid: row.principal_uid})` precedes `MERGE (scope:IAMWildcardScope ...)` so unscanned principals never create orphan `:IAMWildcardScope` nodes.
- `:IAMWildcardScope` `uid` includes `scope_id`, and `RetractIAMBroadGrantsCypher` filters `coalesce(n.generation_id, '') <> $generation_id`, so write-then-retract sweeps only prior generations within `(scope_id, evidence_source)` without dropping current-generation nodes or cascading across scopes.
- `RetractIAMBroadGrants` dispatches sequentially via `Executor.Execute` (`dispatchRetract`), never `ExecuteGroup`.
- `WildcardScopeUpsertCypher` keeps `CAN_PERFORM_BROAD` `MERGE` keyed solely on `(p, scope)` and never persists IAM condition values (key names only).
