# Cloud AWS Indirect Exposure Writer

Projects indirect public exposure paths (`EXPOSED_VIA` edges, disjoint
`indirect_exposure_*` node properties, and standardized `exposure_tier` /
`open_internet_ports` properties on existing `CloudResource` nodes) under
`reducer/indirect-exposure`.

## Exported surface

- `IndirectExposureWriter` (`NewIndirectExposureWriter`) — batched Cypher writer for `EXPOSED_VIA` edges and
  disjoint `indirect_exposure_*` `CloudResource` node properties.
- `IndirectExposureEdgeUpsertCypher`, `RetractIndirectExposureEdgesCypher`,
  `RetractScopeIndirectExposureEdgesCypher`, `IndirectExposureNodeUpsertCypher`,
  `RetractIndirectExposureNodesCypher`, `RetractScopeIndirectExposureNodesCypher` —
  production Cypher templates referenced by the `#6228` retract registry.

## Consumers

- `go/cmd/reducer` constructs `IndirectExposureWriter` and wraps node property writes with
  `graphowner.IndirectExposureLockedWriter`.
- `go/internal/storage/cypher/edge/materialized` registers `indirect_exposure`.

## Invariants

- `WriteIndirectExposureNodes` filters rows through `sourcecypher.FilterRowsToExistingCloudResourceUIDs` and requires a non-nil `PostureExistenceReader` so absent `:CloudResource` nodes are never created.
- Node properties remain strictly inside the `indirect_exposure_*` / `indirectly_exposed` / `indirect_exposure_tier` / `indirect_open_internet_ports` component namespace and never mutate `ec2_internet_exposure_*` or `ec2_direct_*`. On both upsert and retract, Cypher synthesizes canonical `exposure_tier` (highest rank between `ec2_direct_exposure_tier` and `indirect_exposure_tier`) and deduplicated sorted `open_internet_ports` (or `null` when both component tiers are `null`).
- `RetractIndirectExposureEdges` and `RetractIndirectExposureNodes` filter `coalesce(..., '') <> $generation_id` for cross-generation write-then-retract; `RetractScopeIndirectExposureEdges` and `RetractScopeIndirectExposureNodes` sweep the entire `(scope_id, evidence_source)` slice before same-generation refresh rewrites. Both dispatch sequentially via `Executor.Execute` (`dispatchRetract`), never `ExecuteGroup`.
- `IndirectExposureEdgeUpsertCypher` keeps `EXPOSED_VIA` `MERGE` keyed solely on endpoint nodes (`MATCH (backend)... MATCH (entry)... MERGE (backend)-[rel:EXPOSED_VIA]->(entry)`).
