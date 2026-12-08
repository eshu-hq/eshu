# Cloud AWS IAM Broad/Wildcard Grant Writer

Projects wildcard, service-full, admin, resource-wildcard, and negated-selector
IAM permissions into `:IAMWildcardScope` nodes and `CAN_PERFORM_BROAD` edges
under `reducer/iam-broad-grant`.

## Exported surface

- `WildcardScopeWriter` (`NewWildcardScopeWriter`) — batched Cypher writer for `:IAMWildcardScope` nodes
  and `CAN_PERFORM_BROAD` edges with generation-scoped and scope-wide retraction.
- `WildcardScopeUpsertCypher`, `RetractIAMBroadGrantEdgesCypher`, `RetractIAMBroadGrantsCypher`,
  `RetractScopeIAMBroadGrantEdgesCypher`, `RetractScopeIAMBroadGrantsCypher` — production Cypher
  templates referenced by the `#6228` retract registry.

## Consumers

- `go/cmd/reducer` constructs `WildcardScopeWriter` for `IAMCanPerformMaterializationHandler`.
- `go/internal/storage/cypher/edge/materialized` registers `iam_broad_grant`
  (`retractKindEvidenceNodeDetach`).

## Invariants

- `MATCH (p:CloudResource {uid: row.principal_uid})` precedes `MERGE (scope:IAMWildcardScope ...)` so unscanned principals never create orphan `:IAMWildcardScope` nodes.
- `:IAMWildcardScope` `uid` includes `scope_id`, and `RetractIAMBroadGrants` dispatches both `RetractIAMBroadGrantEdgesCypher` (`coalesce(rel.generation_id, '') <> $generation_id`) and `RetractIAMBroadGrantsCypher` (`coalesce(n.generation_id, '') <> $generation_id`) sequentially so partial revocations on shared `:IAMWildcardScope` nodes never orphan stale `:CAN_PERFORM_BROAD` edges, while cross-generation write-then-retract keeps current-generation rows intact and never cascades across scopes.
- `RetractScopeIAMBroadGrants` dispatches `RetractScopeIAMBroadGrantEdgesCypher` and `RetractScopeIAMBroadGrantsCypher` without a `generation_id` filter before same-generation refresh rewrites.
- `RetractIAMBroadGrants` and `RetractScopeIAMBroadGrants` dispatch sequentially via `Executor.Execute` (`dispatchRetract`), never `ExecuteGroup`.
- `WildcardScopeUpsertCypher` keeps `CAN_PERFORM_BROAD` `MERGE` keyed solely on `(p, scope)` and never persists IAM condition values (key names only).
