# ownership query package

Serves `POST /api/v0/ownership/resolve`: bounded batch resolution of 1..100
cloud/OCI resource or repository selectors to their owning Git repositories
and CODEOWNERS defaults/overrides (issue #12463).

## Request window

The body takes `resources` (1..100 non-empty selectors), plus optional
`limit` (1..100, default 100) and `offset` (>= 0, default 0). The handler
validates the full `resources` array first, then resolves and returns only
`resources[offset:offset+limit]` in input order, on both the graph path and the
empty-grant path. `count`, `resolved_count`, `ambiguous_count`, and
`unresolved_count` describe the returned page. `pagination` is exact offset
mode against the full selector count; `next_args.offset` is `offset + returned`
and is omitted on the last page and on a past-the-end (`offset >= len`) page,
which is empty and runs no backend read. Explicit `limit` 0 or > 100 and
`offset` < 0 return 400. A call with neither field behaves as limit 100,
offset 0 and returns the same body as before windowing existed.

The per-batch row caps (`anchorTotalLimit`, `provenanceRowLimit`) apply to the
sliced batch, so a page can see fewer truncated rows than the same selectors
inside a larger one-shot batch.

## Multi-resource selectors

When one selector anchors more than one distinct physical resource (same bare
name in several accounts), `resolveSelector` returns `status: "ambiguous"`,
`reason: "ambiguous_resource_selector"` before collapsing claims by repository,
even if all resources share one owner or some have none. `candidates` holds one
entry per resource and winning-tier owner, sorted by label/UID and capped at
`MaxCandidates`. Scoped callers count only resources with a granted owner; a
single visible resource resolves as before, so no existence oracle is added.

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
  bounds validation, the limit/offset page window, empty-grant zero-backend-read fast path, and 5-leg batch
  orchestration (`<= 5` backend queries per 100-item batch, plus at most 2
  more when Leg 1b runs).
- `tfstate_fallback.go` — Leg 1b Terraform-state ARN fallback (#12977): one
  bounded batched active-state ARN index lookup plus one batched
  backend-ownership resolution for unanchored ARN selectors, merged as
  tier-16 `terraform_state_arn` claims with scoped grant filtering before
  ambiguity, preserving the zero-oracle invariant. One ARN yields one
  physical anchor (`terraform-state-arn:<arn>`) so same-repo multi-state
  claims collapse to resolved and cross-repo ones report
  `ambiguous_repository_ownership`.
- `resolve.go` — strict 6-tier precedence ladder, fail-closed grant filtering
  before ambiguity and hydration, zero-existence-oracle redaction, and bounded
  candidate sorting (`<= 10`).
- `resolve_multiresource.go` — multi-resource selector visibility counting and
  per-resource `ambiguous_resource_selector` candidate assembly.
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
- `go/internal/reducer/cloud/tfstate` — shared active-state ARN lookup port
  (`StateARNLookup`) reused by the Leg 1b fallback.
- `go/internal/relationships/tfstatebackend` — backend-ownership resolver
  shared with the graph writer, reused by the Leg 1b fallback.

## Telemetry

- Handler span `query.ownership_resolve` (`telemetry.SpanQueryOwnershipResolve`)
  with `http.route = "POST /api/v0/ownership/resolve"`,
  `eshu.capability = "ownership.resource.resolve"`, and low-cardinality batch
  outcome counts for the returned page (`eshu.ownership.requested`,
  `eshu.ownership.resolved`, `eshu.ownership.ambiguous`,
  `eshu.ownership.unresolved`) and the page window (`eshu.ownership.limit`,
  `eshu.ownership.offset`, `eshu.ownership.selectors_total`).
- Span event `ownership.codeowners_edge_cap_truncated` when Leg 4 hits the
  10,000-edge hydration ceiling.
- Query latency and error signals are observed via the standard HTTP/OTel
  query surface metrics (`eshu_dp_graph_query_*`, `eshu_dp_mcp_tool_calls_*`).
