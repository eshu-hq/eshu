# Entity handler family

## Purpose

`entity` holds the entity-handler family (Issue #6060, lane B B5): the
`Handler` HTTP surface (`POST /api/v0/entities/resolve`, `GET
/api/v0/entities/{id}/context`, `GET /api/v0/workloads/{id}/context|story`,
`GET /api/v0/services/{name}/context|story`, `GET
/api/v0/investigations/services/{name}`), every method-home file behind
entity resolution (identity, page, results, workload, content-type, metadata,
summary, context-content shaping), the workload context core
(`fetchWorkloadContext`/`fetchServiceWorkloadContext` with the read-model
fallback) plus the runtime-topology, provisioned-platform, and platform
reads behind it, and the absorbed B4 `*Handler` service seam (story
envelope, supply-chain enrichment, investigation, workload resolution). The
`platform_impact.context_overview` capability strings and the
`TruthBasisHybrid` envelope basis travel with the family; the shared
capability matrix row stays in the query root. The OpenAPI fragments
documenting the entity routes live in `openapi/paths/search/entities.go`,
which scripts/verify-openapi.sh reaches by scanning that tree recursively.

The `Handler` struct keeps its `Neo4j`, `Content`,
`CICDRunCorrelations`, `ContainerImageIdentities`, `SBOMAttachments`,
`Profile`, `Logger`, `Instruments`, and optional `InfraSearchKey`
dependencies, respelled onto the leaf ports (`querycontract`, `supplychain`,
`infra/fulltext`); `cmd/api` and `cmd/mcp-server` wire it through the root
`query.EntityHandler` alias unchanged.

CloudResource resolution (#12315): `type="cloud_resource"` and the omit-type
name-first fan-out probe `:CloudResource` nodes via single-label indexed seeks
(`uid`, `arn`, `resource_id`, `name` exact seeks followed by bounded prefix
`name`, `resource_id`, `arn`, `uid` seeks when fewer than `limit+1` rows are
found; default Cypher contains zero `CALL` tokens). Each seek uses index-backed
ordering (`ORDER BY n.<prop> ASC LIMIT $limit`) so Neo4j stops early at `LIMIT`
without scanning or sorting the full prefix range (`0 Sort`, `0 Top`, `0
NodeByLabelScan`), and Go sorts the bounded candidate set deterministically by
match tier, display name, and canonical id. For queries shorter than
`resolveNameFirstMinNameLength` (`3` trimmed runes), `type="cloud_resource"` runs
the O(1) exact seeks only and skips both `STARTS WITH` prefix range seeks and
optional `infra_search_key_ft` fallback. Legacy `aws_appsync_api_key` nodes are
excluded, caller grant scope matches `find_infra_resources` (Neo4j list-EXISTS
over `$scope_grants`; NornicDB SHAPE-A inline-map disjunction via
`querycontract.ScopeGrantInlineMapDisjunction`), and optional Neo4j
`infra_search_key_ft` fallback runs only when `InfraSearchKey` is wired,
enabled, and ready (ranked `ORDER BY score DESC, coalesce(n.uid, n.id) ASC
LIMIT $limit`). Every returned `CloudResource` row carries
`kind: "cloud_resource"` and `next_selector: {"argument": "resource_id", "value": id}`.

**Performance & Budget** (CloudResource resolution on pinned
`ghcr.io/eshu-hq/ci-neo4j-community@sha256:eabfbb042bdaca2fd5e1950db1329b22c794eee80f0eacc4e7a729d44b2e863f`,
1,500 `:CloudResource` nodes, `limit=10`; prefix rows measured at 100% prefix
match where all 1,500 nodes share the 3-rune prefix `"qpr"`):

| Query / operation | Before | After | Stop threshold / budget |
| --- | --- | --- | --- |
| Exact `n.name = $name` (`QP-CLOUD-RESOURCE-RESOLVE-EXACT`) | `3030` DB hits (`NodeByLabelScan`, index absent) | `14` DB hits (`NodeIndexSeek`, `ORDER BY n.name ASC`) | `0` `NodeByLabelScan`, `0` `Sort`/`Top`; `<= 50` DB hits |
| Prefix `n.name STARTS WITH $name` (3-rune 100% match, `QP-CLOUD-RESOURCE-RESOLVE-PREFIX`) | `12061` DB hits (`ORDER BY CASE` -> `Top` over all 1,500 rows) | `132` DB hits (`NodeIndexSeekByRange`, `ORDER BY n.name ASC`) | `0` `NodeByLabelScan`, `0` `Sort`/`Top`; `<= 500` DB hits; disabled `< 3` runes |
| Prefix `n.resource_id` / `n.arn` STARTS WITH (3-rune 100% match) | `12061` DB hits (`ORDER BY CASE` -> `Top`) | `132` DB hits (`NodeIndexSeekByRange`, `ORDER BY n.<prop> ASC`) | `0` `NodeByLabelScan`, `0` `Sort`/`Top`; `<= 500` DB hits; disabled `< 3` runes |
| Prefix `n.uid STARTS WITH $name` (3-rune 100% match, `QP-CLOUD-RESOURCE-RESOLVE-PREFIX-UID`) | absent (contract gap) | `132` DB hits (`NodeUniqueIndexSeekByRange` on `cloud_resource_uid_unique`, `ORDER BY n.uid ASC`) | `0` `NodeByLabelScan`, `0` `Sort`/`Top`; `<= 500` DB hits; disabled `< 3` runes |
| Scoped prefix `n.name STARTS WITH $name` (3-rune 100% match, `QP-CLOUD-RESOURCE-RESOLVE-PREFIX-SCOPED`) | full-range `Top` | `162` DB hits (`NodeIndexSeekByRange` + `SelectOrSemiApply`) | `0` `NodeByLabelScan`, `0` `Sort`/`Top`; `<= 500` DB hits |
| 1,500-node `WriteCloudResourceNodes` index overhead | `p50=72.95ms` baseline | `p50=66.76ms` | Write overhead `p50` delta `<= 15%` |

`scripts/verify-query-plan-regression.sh` enforces zero `NodeByLabelScan`,
`Sort`, `Top`, `PartialSort`, and `PartialTop` across all 10
`QP-CLOUD-RESOURCE-RESOLVE-*` entries (`NodeIndexSeek` / `NodeUniqueIndexSeek`
for exact lookups and `NodeIndexSeekByRange` / `NodeUniqueIndexSeekByRange` for
prefix lookups).

## Ownership boundary

This package owns handler orchestration for the entity routes and the pure
shaping behind the entity reads. The `*ContentReader` target-support seam
stays in the query root: Go requires methods to live with their receiver
type, and `ContentReader` is a later lane's family. Shared read-model
loaders, row decoders, bounds, ports, envelopes, and the authorization seam
live in `querycontract`; selector resolution lives in `selector` (a
`POST /api/v0/entities/resolve` selector whose backing read fails answers
500 through `selector.WriteLookupFailure`, after the 503/504 graph-read
verdicts and before the 404/400 selector answers, #7626);
service tech fingerprints and repo infrastructure reads live in
`repository`; service query-stage timing and evidence shaping live in
`service`; image/SBOM read models live in `supplychain`. This package
imports those leaves, never the reverse, and never the query root (the root
cycles back through `handler.go` and `entity_alias.go`).

Workload-context fetching (`FetchWorkloadContextForOperation`,
`FetchServiceReadModelWorkloadContext`) is this family's production seam to
the deployment-trace wrapper: the staying root
`family_impact_trace_deployment.go` builds an `entity.Handler` and calls it,
which is why those two methods are exported. The remaining exports
(`FetchWorkloadDeploymentTopology`, `FetchProvisionedPlatformResult`,
`ProvisionedPlatformResult`, `FetchWorkloadRuntimeTopology`) exist only for
staying root tests that pin family behavior; new callers must prefer the
HTTP surface or `testutil` doubles.

Graph dialect: `Handler.GraphBackend` selects the `GetEntityContext` anchor
(#7380). Only `querycontract.GraphBackendNeo4j` sends the single indexed
`CALL () { ... UNION ... }` anchor (`context_anchor_neo4j.go`), and nothing
after it: one statement text per caller shape, because a cold Neo4j plans every
distinct text. NornicDB and the zero value keep the per-label loop of up to 16
statements, ending in the unlabeled `MATCH (e)` fallback, since a label
disjunction or many-branch `UNION` is unreliable there (#7006). The Neo4j
anchor seeks every schema label with a uid or id uniqueness constraint
(`graph.UIDUniquenessConstrainedLabels`, `graph.IDUniquenessConstrainedLabels`;
117 uid and 7 id labels at #7212), not only `EntityContextAnchorLabels`.

The Neo4j anchor is schema-closed (#7212 PR-B): the unlabeled whole-graph
fallback that used to follow it is gone. It cost 2,267,037 db hits and about
1.1 s per miss on the QA environment. The id-anchor census
(`go/internal/graph/anchor`; reducer gauge
`eshu_dp_graph_id_anchor_unreachable_nodes`; the golden-corpus
`graph/anchor_census` check) proves that every id-bearing node a writer produces
is reachable through the anchor. A node outside that shape (a `Directory` with an
id, an id-only or id != uid node on a uid label) answers 404 on Neo4j, and the
census counts it. `TestNeo4jEntityContextAnchorAgreesWithTheCensusOnEveryLabel`
and the live `TestLiveNeo4jSchemaClosedAnchorAgreesWithTheCensus` hold the
anchor and `anchor.Classify` together on every census label. Evidence:
(#7212).
`neo4jAnchorRankOrder` ranks the loop's constrained labels first, in loop
order, then the rest alphabetically. An id shared by two old loop labels
resolves to the one the loop tried first; otherwise the earlier label in this
order wins. `Directory` has no id or uid index and is not in the anchor; the
canonical writer keys it on `path` and never sets `id`.
`TestNeo4jEntityContextAnchorIsTheMeasuredStatement` pins
the statement to the text measured in
(#7212).

Resolution attribution (#7212): `GetEntityContext` records how each request was
answered in `context_resolution.go`. `resolved_by` is `anchor` (an anchor
statement returned the row), `fallback` (the final unlabeled statement of the
NornicDB loop did; Neo4j has no fallback statement and never records it),
`content` (the graph returned no row and the content store answered), or `none`
(404). It lands on the request span as `eshu.entity_context.resolved_by`, with
`eshu.entity_context.statements_tried`, and on
`eshu_dp_entity_context_resolution_total{resolved_by}`. A request that ends in
an error has no `resolved_by`, and a request rejected before the graph read
(400, empty scoped grant) emits no resolution signal. A graph row that the
scoped grant then denies still counts as `anchor` or `fallback`: the graph answered. The two existing
warnings carry `statements_tried`; there is no completion log line.

NornicDB: `GetEntityContext` and `FetchWorkloadContextForOperation` no longer
render the multi-line scoped `WHERE` group that was unreliable on the pinned
NornicDB v1.3.3 image (#6786); the grant is decided in Go. The one Cypher-side
grant is the single-line SHAPE-A `querycontract.WorkloadScopePredicate` on the
scoped name read below, which Go still re-checks. See `querycontract`'s README for the detail and
`querycontract.WorkloadGrantAdmitted`.

A name-keyed workload lookup (`GET /services/{name}/context` and its MCP twin)
reads a bounded candidate set in `workload_lookup.go`: up to
`querycontract.WorkloadSelectorCandidateBound`+1 rows ordered by `w.id`, each
carrying `collect(DISTINCT dr.id)` for its DEFINES repositories. For a scoped
caller the read's `WHERE` line also carries `WorkloadScopePredicate`, so the
bound counts granted rows only (past the 128-term SHAPE-A cap it fails closed
and emits `eshu_dp_query_scope_grant_inline_capped_total` with reason
`workload_context_name`). Go re-checks the rows with `WorkloadGrantAdmitted` and returns the lowest admitted id, so two
workloads that share a name no longer depend on which row an unordered
`LIMIT 1` happened to return. A page over the bound returns
`querycontract.ErrWorkloadSelectorCandidatesExceedBound`, which the handler
writes as a count-free 409. An id-only lookup still reads one row, because
`Workload.id` is unique. `fetchServiceWorkloadContext` counts
`reason=grant_denied` once per request, and only when the name lookup, the id
lookup, and the read model all came back empty.

## Resolver metadata hydration (#7241)

Repository-scoped graph resolution and entity context keep the graph row's ID,
order, and count. For sparse metadata they batch content lookups by graph ID;
when an ID is absent or points to a different path/type/name/start line, they
batch exact location keys in that repository. A key returning multiple content
rows fails the read instead of selecting arbitrary metadata. Existing graph
metadata takes precedence, and a matched ID with empty metadata does not
borrow another row's metadata. No resolver metadata lookup uses source-cache
substring search.

The handler records count-only ID-hit, key-hit, miss, and ambiguity attributes
on the request trace. `ContentReader` records separate Postgres query spans
for the ID and exact-key batches. The public content entity search still uses
substring semantics and its own bounded, explicitly truncated pages.

## Selector lookup failures (#7626)

`ResolveEntity` and `codequery.ApplyRepositorySelectorForAccess` each gained
one `selector.WriteLookupFailure` branch, reached only after the selector
resolve already returned an error and `WriteGraphReadError` declined it.
`ResolveEntity` now delegates the whole mapping to
`selector.ResolveForRequestWithAccess` (#7674).
`GET /api/v0/investigations/services/{service_name}` and
`GET /api/v0/services/{service_name}/story` resolve an optional `repo`
selector; a backing-read failure there already answered 500, but with
`query failed: ` plus the backend error text. It now answers the fixed
`repository selector lookup failed` body, through `selector.WriteLookupFailure`
on the investigation route and through `serviceStoryResolutionError` on the
story seam, which records the span error itself because it returns an
envelope rather than writing a response. Every caller of that seam gets the
same answer, including `GET /api/v0/services/{service_name}/intelligence-report`
in `serviceintelhttp`.

## Service read failures (#7626)

Every other 500 on `GET /api/v0/services/{service_name}/context`,
`GET /api/v0/investigations/services/{service_name}`, and
`GET /api/v0/services/{service_name}/story` used to answer a prefix plus the
backend error text (`query failed: ...`, `enrich service context: ...`), which
quoted Cypher, SQL, and host detail, and left the span untouched. Each failure
step now answers a fixed message from `failure.go`, such as
`service context query failed` or `service story ci/cd evidence load failed`,
and records the error on the request span with that message as the Error
description. The HTTP routes use `tracing.WriteServerFailure`; the story seam
uses `tracing.ServerFailureEnvelope`, so in-process callers such as the
intelligence report get the same answer.

The story's ci/cd and supply-chain steps read Postgres through the fenced
reader but went straight to 500, so a stale reader answered 500 instead of the
retryable 503 with `Retry-After`. They now run `GraphReadErrorEnvelope` first.
A client that cancels its request mid-read now answers 499 with the span left
Unset and an `eshu.request.client_canceled` event, not a 500.

## Live Kubernetes objects on service story

`Handler.LiveKubernetes` (a `kubernetes.LiveEnricher`) adds a bounded
`live_kubernetes` block to service story: the live objects the service's
repository deploys, under the caller's grant. `BuildServiceStoryEnvelope` runs
it as the `live_kubernetes` service query stage after the deployed
infrastructure summary. The block is attached only when objects are bound or
the live read failed. A failure is recorded on the request span and the story
still answers; the block then reports `status: read_failed`.

## Entity and workload read failures (#7674)

`POST /api/v0/entities/resolve`, `GET /api/v0/entities/{entity_id}/context`,
`GET /api/v0/workloads/{workload_id}/context`, and
`GET /api/v0/workloads/{workload_id}/story` used to answer a prefix plus the
backend error text (`query failed: ...`, `hydrate entity repo identity: ...`).
Each failure step now runs `querycontract.WriteGraphReadError` first, then the
route's configuration-state 503s, then answers one fixed message from
`failure.go` through `tracing.WriteServerFailure`, for example
`entity resolve query failed`, `entity context content fallback failed`, or
`workload story enrichment failed`. The content-store steps (global and
canonical resolution, metadata enrichment, the content fallback) skipped
`WriteGraphReadError`, so a stale reader answered 500; they now answer the
retryable 503 with `Retry-After`. A client cancel answers 499 with no span
error. A `repo_id` selector on the resolve route goes through
`selector.ResolveForRequestWithAccess`, so an unclassified selector error
answers the fixed `repository selector lookup failed` 500 instead of a 400
echoing its text.

The configuration-state 503s stay 503 with no `Retry-After` and answer only
the sentinel's own text, never a wrapper around it:
`content relationship builder not configured` (entity context content
fallback), `authoritative graph workload resolution is unavailable` (workload
resolve), `global entity-name content index is unavailable` (global resolve),
and `content substring indexes are not ready` (global resolve and the
enrichment step of every workload and service route, including the story
seam's `backend_unavailable` envelope). `unavailableSentinel` marks the span;
each write site names its sentinel so the #7674 guard sees fixed text. The
service story and investigation not-found answers carry only the typed
`selector.NotFoundError` text. The operator contract is in
[Selector And Read Failures](../../../../docs/public/reference/http-api/selector-and-read-failures.md).

## Resolve offset paging (#12746)

`POST /api/v0/entities/resolve` pages with `offset` (0 to 199). Every
resolver branch (graph, workload, cloud_resource, name-first fan-out, global
content, canonical content handle) reads the whole `offset+limit` window,
clipped to 200 rows, plus one probe row and slices the page from the merged,
re-sorted window, so a page past the first is never short. The 200-row window
matches the content name search probe cap (`EntityNameSearchProbeLimit`,
201), so no valid offset can push a branch past its store cap; a page that
reaches row 200 reports `truncated` but carries no `next_offset` or
`pagination.next_args`. The repo-anchored graph branch ranks and slices the
page before content metadata enrichment, so the exact-key enrichment lookup
sees at most one page of rows (inside `MaxEntityContentKeys`). The content fallback answers whenever the graph
window holds no rows, on every page, so later pages keep reading the backend
that answered page one.

## Exported surface

Exports exist only for staying callers: the root deployment-trace wrapper,
the `cmd` wiring alias, and the staying root tests that pin family
behavior. Unexported helpers stay unexported; cross-package test pins go
through `testutil/content` (notably `FakePortContentStore`) and
`testutil/graph` (`FakeRepoGraphReader`), or `querycontract`.

## Dependencies

The package imports the Go standard library, `querycontract` (types, ports,
envelopes, shared bounds, authorization seam), `selector` (selector
resolution), `testutil`-adjacent fakes in tests only, `repository`
(tech fingerprint, repo dependency/infrastructure reads), `service` (query
timing, story/enrichment shaping), `supplychain` (image/SBOM read models),
and the `telemetry`/`log` packages for handler instruments. It reads
`graph.HasUIDUniquenessConstraint` from the schema-owning `internal/graph`
package (standard library only) so `GetEntityContext` anchors uid-constrained
labels on their uid index (#7089). It never imports the query root or graph
drivers.

## Verification

Run focused `entity` tests, then root `query`, `queryplan`, `mcp`,
`./cmd/core-api/...`, and `./cmd/eshu-local-api/...` suites, plus whole-module
build and vet. Run `scripts/verify-package-docs.sh` and
`scripts/verify-query-plan-regression.sh` whenever this package or its Cypher
builders change. The `query-source-coverage.yaml` and `handler-hot-cypher.yaml`
digests and production-binding tests must stay synchronized with any changed
query builders or query callsites.

## Naming (#6642 Part D)

Destuttered under `docs/internal/naming.md` rules 2 and 4: file names no
longer repeat the leaf's own package word, and the one exported symbol that
did (`EntityHandler`) dropped the stutter. Behavior is unchanged; only file
names, identifier spellings, citations, and doc comments moved.

### Files (rule 2)

| Old | New |
| --- | --- |
| `entity.go` | `handler.go` |
| `entity_content_types.go` | `content_types.go` |
| `entity_content_types_atlantis_test.go` | `content_types_atlantis_test.go` |
| `entity_context_authz_test.go` | `context_authz_test.go` |
| `entity_context_content.go` | `context_content.go` |
| `entity_context_content_truncation_test.go` | `context_content_truncation_test.go` |
| `entity_context_limits.go` | `context_limits.go` |
| `entity_context_truth.go` | `context_truth.go` |
| `entity_helpers.go` | `helpers.go` |
| `entity_metadata.go` | `metadata.go` |
| `entity_repository_selector_test.go` | `repository_selector_test.go` |
| `entity_resolve_identity.go` | `resolve_identity.go` |
| `entity_resolve_page.go` | `resolve_page.go` |
| `entity_resolve_results.go` | `resolve_results.go` |
| `entity_resolve_results_test.go` | `resolve_results_test.go` |
| `entity_resolve_workload.go` | `resolve_workload.go` |
| `entity_resolve_workload_query.go` | `resolve_workload_query.go` |
| `entity_resolve_workload_test.go` | `resolve_workload_test.go` |
| `entity_story_kotlin_test.go` | `story_kotlin_test.go` |
| `entity_story_typescript_test.go` | `story_typescript_test.go` |
| `entity_summary.go` | `summary.go` |
| `entity_workload_context.go` | `workload_context.go` |
| `entity_workload_context_test.go` | `workload_context_read_model_test.go` (collision: `workload_context_test.go` already existed; renamed to name what it actually covers — the read-model fallback path — rather than folding into the existing file, which would have pushed it past the 500-line cap) |
| `entity_workload_handlers.go` | `workload_handlers.go` |
| `entity_workload_platform.go` | `workload_platform.go` |

### Exported identifier (rule 4)

| Old | New |
| --- | --- |
| `EntityHandler` | `Handler` |

The root alias keeps its pre-move spelling: `query.EntityHandler = entity.Handler`
(`entity_alias.go`, outside this leaf). `family_impact_trace_deployment.go`
(also outside this leaf) was repointed to construct `entity.Handler` directly.

### Unexported package-level identifiers leading with `entity` (also renamed)

| Old | New | File |
| --- | --- | --- |
| `entityResolveRank` | `resolveRank` | `resolve_results.go` |
| `entityHasStableIdentity` | `hasIdentity` | `resolve_results.go` |
| `entityIsAnonymousContainer` | `isAnonymousContainer` | `resolve_results.go` |
| `entityString` | `stringField` | `resolve_results.go` |
| `entityLabelStrings` | `labelStrings` | `resolve_results.go` |
| `entityResolveTruthEnvelope` | `resolveTruthEnvelope` | `resolve_page.go` |
| `entityContextTruthEnvelope` | `contextTruthEnvelope` | `context_truth.go` |
| `entityContextResultLimits` | `contextResultLimits` | `context_limits.go` |

`entityHasStableIdentity` could not become the equally-obvious `hasStableIdentity`:
`normalizeResolvedEntities` (`resolve_results.go`) already declares a local
`hasStableIdentity` bool in the same scope it calls this function from, so
that rename would have shadowed the call with the local variable. `hasIdentity`
avoids the collision while still dropping the package-word stutter.

### `EntityType` — naming rule 4 does not apply

`EntityType` is not a top-level export of this package. This package declares
no `type EntityType`, `func EntityType...`, `var EntityType`, or
`const EntityType` — only an ordinary struct field `EntityType string` on
`GlobalContentEntityFilter` (`content_types.go`), reached through a value
(`filter.EntityType`) and never as `entity.EntityType`. Naming rule 4 targets
a package-qualified export stuttering with the package name; a struct field
reached through its owning value is not that shape, so rule 4 does not apply
and nothing was renamed here.

The widely-cited `entity.EntityType` usage across
`go/internal/reducer/servicecatalog`, `go/internal/projector`,
`go/internal/collector/repo/git`, `go/internal/content/shape`,
`go/internal/storage/postgres`, `go/internal/searchpostgres`, and assorted
`go/internal/query/*` files (measured via
`rg -l '\bentity\.EntityType\b' --glob '!go/internal/query/entity/**' go`,
50 files at this head) is a textual coincidence, not a caller of this
package: none of those files import `go/internal/query/entity`, and every
hit is a local loop or parameter variable literally named `entity` (of some
other type, e.g. `querycontract.EntityContent` or `shape.Entity`) accessing
that other type's own `EntityType` field. Verified for a sample of the list
(`go/internal/reducer/servicecatalog/service_catalog_correlation_index.go`,
`go/internal/collector/repo/git/discovery_advisory.go`) by confirming no
`"github.com/eshu-hq/eshu/go/internal/query/entity"` import exists in those
files.

Four citations of the old names are left in place on purpose, with the
reason recorded here rather than silently: `docs/internal/design/5385-workload-identity-key.md`
row 692 cites root-qualified `go/internal/query/entity.go` (line 283), which was
already dead before this PR, in a table row whose bytes anchor another
citation's LINE-ledger authority (repointing it would invalidate that
authority); and comments in `go/internal/query/language_query_graph_error_test.go`
(bare `entity_content_types.go`) and `go/internal/query/language/metadata.go`
(bare `entity_metadata.go`) keep the old names, because any edit to a `*language*`
file trips `scripts/verify-parser-relationship-kit.sh`, which then demands
an unrelated Language Query DSL doc update. All become fixable when their
respective gates are widened; none is a live path the gates resolve.
