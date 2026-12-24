# Codeowners ownership family (`go/internal/query/codeowners`)

## Purpose

Owns the `Handler` HTTP surface: `GET /api/v0/codeowners/ownership`, the
bounded graph-backed read of Phase 3 `DECLARES_CODEOWNER` edges (issue #5419
Phase 4, #12460), pure rule summarization (`SummarizeRules`), and the
`effective_owner` + `default_owners` resolved by
`resolveEffectiveRepositoryOwner`.

| Route | Handler |
|---|---|
| `GET /api/v0/codeowners/ownership` | `ListOwnership` (single-repository paginated `ownership[]` + `effective_owner` + `default_owners`, or bulk `repositories[]` summaries with `repository_ids` / `owner_ref` / fleet keyset paging) |

Single-repository reads accept canonical repository IDs, repository names, or
`org/repo` slugs (via `selector.ResolveExactForAccess`), run one bounded graph
read per page (three disjoint branch reads merged into global `(order_index,
pattern, owner_ref)` order when a keyset cursor is present), and resolve
`effective_owner` and `default_owners` under the same 10s read budget. Bulk
reads (when `repository_id` is omitted) support optional `repository_ids` (max
100), optional `owner_ref` (anchored on the `CodeownerTeam.ref` unique index),
and fleet-wide keyset pagination over `after_repository_id`.

## Ownership boundary

This package owns the handler, the ownership row and effective-owner
values crossing it, the paginated/cursor Cypher builders, the
manifest-vs-codeowners precedence resolver, and the capability-support
constructor the family TestMain registers. The service-catalog correlation
port the resolver reads lives in `querycontract` (shared with the staying
service-catalog handler, catalog enrichment, freshness, and
incident-context reads); the Postgres store *implementation* stays in root
package `query` and satisfies the port through root's compatibility
aliases.

Root package `query` keeps the capability matrix row
(`contract_capability_matrix_ext.go`), the OpenAPI path fragments, the
cross-cutting auth and graph-error sweeps, and the
`CodeownersOwnershipHandler` compatibility alias
(`family_codeowners_shim.go`). Root owns the router and always links into
the production binary, so capability registration and the alias live
there. `cmd/api` and `the MCP satellite` construct the handler as
`query.CodeownersOwnershipHandler` exactly as before.

## Precedence contract

`resolveEffectiveRepositoryOwner` implements the manifest-vs-codeowners
contract (issue #5419 Phase 4, #12460), in order:

1. A service-catalog manifest declaration wins when
   `ListServiceCatalogCorrelations` returns a row for the repository with
   a non-empty `OwnerRef` and an `exact` or `derived` outcome. Other
   outcomes (`ambiguous`, `unresolved`, `stale`, `rejected`) are skipped
   even with a non-empty owner, so a disputed or stale catalog claim never
   outranks a live CODEOWNERS rule.
2. Otherwise the repository's CODEOWNERS rules apply catch-all precedence:
   the highest-`order_index` catch-all rule (`*` or `/*`) beats narrower path
   overrides regardless of rule order, returning all sorted, deduplicated
   co-owners in `default_owners` and the deterministic first owner in
   `effective_owner.owner_ref`. Only when no catch-all rule exists does it
   fall back to the highest-`order_index` non-wildcard rule, resolved by the
   dedicated single-clause descending `LIMIT 1` read (`LastMatchOwnerCypher`,
   never the paginated ascending list).
3. Otherwise the zero-value `EffectiveRepositoryOwner` and empty
   `default_owners` -- not an error.

`SummarizeRules(rows []OwnershipRow) RuleSummary` exports the pure rule
summarization logic (`DefaultCodeowners`, `FallbackOwners`,
`PathOverrideOwners`, `HasCodeowners`, `EffectiveDefaultOwners()`) for reuse
by bulk reads and downstream repository/service context surfaces.

A nil correlation store skips step 1 and a nil graph reader skips step 2,
so a partially wired caller still gets whichever branch it can serve.

## Tenant isolation

Both single-repository and bulk read paths enforce fail-closed scoped grants:
canonical IDs are checked before touching any store, single-repository
non-canonical name/slug selectors resolve through
`selector.ResolveExactForAccess` with the caller's `RepositoryAccessFilter`,
bulk `repository_ids` selectors short-circuit canonical IDs in memory and batch
non-canonical selectors into at most one catalog lookup plus one bounded graph
lookup under `access.GraphPredicate("r")`, and ungranted repositories receive
the bounded empty page (empty `ownership`, empty `default_owners`, no
`next_cursor`, zero `effective_owner`) without leaking existence. In bulk mode,
grantless callers return an empty page without touching Neo4j, `repository_ids`
omits ungranted selectors, and graph queries bind `access.GraphPredicate("repo")`.

## Exported surface

Every export names a caller or downstream contract. In brief: the handler
(`Handler`, via the root `CodeownersOwnershipHandler` alias); the row,
summary, bulk-summary, and effective-owner values (`OwnershipRow`,
`PathOverrideRow`, `RuleSummary`, `RepositoryOwnershipSummary`,
`EffectiveRepositoryOwner`); `SummarizeRules`; the `EffectiveOwnerSource*`
provenance labels; the single-repo and bulk Cypher builders
(`OwnershipCyphers`, `LastMatchOwnerCypher`, `BulkOwnershipReposByOwnerCypher`,
`BulkOwnershipReposCypher`, `BulkOwnershipEdgesForReposCypher`); and the
`OwnershipSupport` capability constructor the family TestMain registers. See
`doc.go` for the godoc-rendered contract.

## Dependencies

Internal packages, all of them leaves that never import root package
`query`:

- `internal/query/querycontract` -- envelopes, capabilities, profiles,
  row-value decoders, repository access filter, content store, graph-error
  mapping, and the shared service-catalog correlation port.
- `internal/query/selector` -- canonical repository selector resolution
  (ID, name, `org/repo` slug, path, remote URL) under scoped access bounds.
- `internal/query/tracing` -- handler span plumbing.
- `internal/query/auth` -- auth context bounds (tests only: the
  scoped-leak double).

Plus `internal/telemetry` (span names). The tracer and span helper are a
family-local copy of root's `handler_tracing.go` (mirroring
`supply/chain/handler_tracing.go`); `handler_tracing_test.go` pins the copy's
emitted span against the tracing package's operator contract so drift fails
loudly.

## Telemetry

The route opens one span named `query.codeowners_ownership`
(`telemetry.SpanQueryCodeownersOwnership`) carrying the `http.route` and
`eshu.capability` attributes; each graph call retains the adapter's
`neo4j.execute` dependency span. When bulk edge hydration exceeds the
10,000-edge cap and trims the response page, the active span also records a
`codeowners.bulk_edge_cap_truncated` event with `eshu.codeowners.edge_cap`,
`eshu.codeowners.page_repos_requested`, `eshu.codeowners.page_repos_returned`,
and `eshu.codeowners.first_repo_overflow` attributes. Span name, capability
string, attribute keys, and the tracer seed (`tracing.HandlerTracer`) are
unchanged by the move.

## Move evidence (#6060 lane A L2)

This package was created by moving eight files out of root package `query`
(`git mv`, no logic changes) plus the shared service-catalog correlation
port's promotion to `querycontract` (root keeps aliases; see the lane
handoff for why a copy was not an option). The two assertions below are
structural rather than promissory -- each names what a reader can check.

## Naming (#6642 Part D)

Rules 2 and 4 of `docs/internal/naming.md` destutter this leaf: file names
no longer repeat the `codeowners` package word, and the three exports that
led with it are renamed to their plain-English form. Behavior, JSON shapes,
Cypher text, and telemetry are unchanged -- only spellings moved.

| Old | New |
| --- | --- |
| `codeowners_ownership.go` | `ownership.go` |
| `codeowners_ownership_cypher.go` | `ownership_cypher.go` |
| `codeowners_ownership_cypher_test.go` | `ownership_cypher_test.go` |
| `codeowners_ownership_precedence.go` | `ownership_precedence.go` |
| `codeowners_ownership_precedence_test.go` | `ownership_precedence_test.go` |
| `codeowners_ownership_rows.go` | `ownership_rows.go` |
| `codeowners_ownership_scoped_leak_test.go` | `ownership_scoped_leak_test.go` |
| `codeowners_ownership_test.go` | `ownership_test.go` |
| `CodeownersOwnershipRow` | `OwnershipRow` |
| `CodeownersOwnershipCyphers` | `OwnershipCyphers` |
| `CodeownersLastMatchOwnerCypher` | `LastMatchOwnerCypher` |

## Gotchas / invariants

- Do not import root package `query`. Root's
  `family_codeowners_shim.go` already imports this package, so the
  reverse import cycles.
- Capabilities are registered in ROOT
  (`contract_capability_matrix_ext.go`), not here -- root owns the router
  and always links into production. This package only declares the
  support constructor the TestMain registers.
- Every read stays bounded across both modes: single-repository reads enforce
  the `limit` clamp (default 50, max 200) plus the `limit+1` truncation probe,
  the 10s graph read budget, and the manifest lookup cap; bulk reads enforce
  the same `limit <= 200` and 10s read budget, cap `repository_ids <= 100`
  (batched selector resolution with a 1,000-row graph cap), probe bulk edge
  hydration with `10,000 + 1` edges and trim overflowing multi-repo pages to
  complete repositories (`truncated: true` + `next_cursor`, or exact
  `LastMatchOwnerCypher` resolution when the first repository alone exceeds
  10,000 edges), and enforce fail-closed scoped grants on every path.
- The empty page for out-of-grant callers must not read either store:
  probing the stores would let a scoped caller distinguish "out of grant"
  from "granted but empty" and use either path to probe ungranted
  repositories.
- The precedence order is the contract, not an accident of branch order:
  manifest exact/derived first, CODEOWNERS last-match second, zero value
  last. Reordering the branches relabels ownership precedence, and
  nothing errors -- callers compare `effective_owner.source` across
  responses and would simply read the wrong source.

## Failed reads (#7674)

A failed graph read on `GET /api/v0/codeowners/ownership` answers a fixed
message per step (`codeowners ownership graph read failed`, `resolve
effective repository owner failed`), never the backend error text. Each step
runs `tracing.WriteGraphReadError` first (fence or graph-availability
verdicts answer 503/504), then `tracing.WriteServerFailure`: `500` with the
error on the handler span, or `499` when the caller canceled the request.
`server_failure_test.go` covers both steps.

## Related docs

- [HTTP API Reference](../../../../docs/public/reference/http-api.md)
- [Telemetry](../../../../docs/public/reference/telemetry/index.md)
- [Architecture](../../../../docs/public/architecture.md)
