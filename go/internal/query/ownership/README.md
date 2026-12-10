# ownership query package

Serves `POST /api/v0/ownership/resolve`: bounded batch resolution of 1..100
cloud/OCI resource or repository selectors to their owning Git repositories
and CODEOWNERS defaults/overrides (issue #12463).

## Ownership and boundaries

- `capabilities.go` — declares `Capability` (`ownership.resource.resolve`) and
  its authoritative-graph `Support()` row (registered in
  `go/internal/query/contract/capability_matrix_ext.go`).
- `types.go` — request/response DTOs, closed status/confidence/match_basis
  constants, and the optional `ServiceCatalogBatchReader` port.
- `cypher.go` — bounded batched Cypher builders anchored on indexed properties
  (`CloudResource.{uid,arn,resource_id,name}`, `OciRegistryRepository.uid`,
  `Repository.id`, `CodeownerTeam.ref`) with zero `UNWIND` variable reuse.
- `handler.go` — HTTP route mounting, profile gate, strict JSON and 1..100
  bounds validation, empty-grant zero-backend-read fast path, and 5-leg batch
  orchestration (`<= 5` backend queries per 100-item batch).
- `resolve.go` — strict 6-tier precedence ladder, fail-closed grant filtering
  before ambiguity and hydration, zero-existence-oracle redaction, and bounded
  candidate sorting (`<= 10`).
- `decode.go` — anchor lookup key normalization, graph row decoding with
  immediate scoped grant filtering, and `repo_slug` derivation helpers.
- `hydrate.go` — batched `DECLARES_CODEOWNER` hydration via
  `codeowners.SummarizeRules` (with 10,000-edge overflow sentinel) and batched
  Postgres service-catalog correlation lookup.
- `handler_tracing.go` — package-local handler span helper emitting
  `query.ownership_resolve`.

## Dependencies

- `go/internal/query/querycontract` — graph, content, service-catalog, truth
  envelope, and scoped repository access filter contracts.
- `go/internal/query/codeowners` — shared `SummarizeRules`, `PathOverrideRow`,
  `OwnershipRow`, and `EffectiveRepositoryOwner` contracts.
- `go/internal/query/selector` — canonical repository ID detection and catalog
  matching.
- `go/internal/query/tracing` — handler span creation and graph/server error
  mapping (`tracing.WriteGraphReadError`, `tracing.WriteServerFailure`).
- `go/internal/graph/edgetype` — canonical `edgetype.DerivedOwnedBy` edge type.

## Telemetry

- Handler span `query.ownership_resolve` (`telemetry.SpanQueryOwnershipResolve`)
  with `http.route = "POST /api/v0/ownership/resolve"`,
  `eshu.capability = "ownership.resource.resolve"`, and low-cardinality batch
  outcome counts (`eshu.ownership.requested`, `eshu.ownership.resolved`,
  `eshu.ownership.ambiguous`, `eshu.ownership.unresolved`).
- Span event `ownership.codeowners_edge_cap_truncated` when Leg 4 hits the
  10,000-edge hydration ceiling.
- Query latency and error signals are observed via the standard HTTP/OTel
  query surface metrics (`eshu_dp_graph_query_*`, `eshu_dp_mcp_tool_calls_*`).
