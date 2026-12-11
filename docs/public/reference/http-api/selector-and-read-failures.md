# Selector And Read Failures

This page covers how query routes answer a failed repository-selector lookup
and a failed read after the selector resolves (#7626). The reader-fence `503`
and graph-read verdicts these answers build on are in
[PostgreSQL reader fence failures](../http-api.md#postgresql-reader-fence-failures).

## Selector lookup failures

Repository-selector resolution through the shared request helper (the
package-registry, service-catalog, CI/CD, advisory-evidence, container-image,
SBOM-attachment, and impact routes) answers a catalog or graph failure that is
not a fence or graph-availability verdict with `500` and the fixed message
`repository selector lookup failed`, recorded on the request span, rather than
`400`. An unmatched selector stays `404` and an ambiguous one answers `409`
with the structured candidate body ([Repository selector ambiguity
(#10655)](#repository-selector-ambiguity-10655)).

The graph-backed `repo_id` selectors map the same lookup failure to the same
`500`: every `/api/v0/code/*` route that takes `repo_id` (including
`POST /api/v0/code/language-query`), where an unmatched or ambiguous selector
stays `400` under that family's own mapping, and `POST
/api/v0/entities/resolve`, where an unmatched selector stays `404` and an
ambiguous one answers the structured `409`. The optional `repo` selector on
`GET /api/v0/investigations/services/{service_name}`,
`GET /api/v0/services/{service_name}/story`, and
`GET /api/v0/services/{service_name}/intelligence-report` answers the same fixed `500`
instead of a `500` that carried the backend error text; an unmatched selector
there stays `404` and an ambiguous one `409`.

The content-backed selector routes map the same way: the
`GET /api/v0/repositories/{repo_id}/...` routes (`context`, `story`, `stats`,
`coverage`, `tree`, `content`, `branches`, `freshness`), `POST
/api/v0/iac/dead`, and the content read and search routes (`POST
/api/v0/content/files/read`, `.../files/lines`, `.../files/search`,
`.../entities/search`). A reader fence answers the retryable `503` (the
content routes previously answered `400`), a graph-availability or graph
deadline verdict on the repository routes answers `503`/`504`, and any other
failed catalog or graph read answers `500` with the fixed message `repository
selector lookup failed`, recorded on the request span (on `POST
/api/v0/iac/dead`, its handler span), instead of `400` with the backend error
text. The stats route keeps `504`, with the same fixed message, when the
selector read runs out its 2-second route budget. An unmatched selector stays
`404`, except on `POST /api/v0/iac/dead`, which keeps its `400`; an ambiguous
selector answers the structured `409`. On the content read and search routes, a selector error
that is none of these answers is a server fault: it answers `500` with
`repository selector lookup failed`, or `499` on a client cancel, never a
`400` that echoes its text (#7674).

## Read failures after the selector resolves

The content routes (including `POST /api/v0/content/entities/read`, which takes
no selector), repository stats and coverage, and the service context,
investigation, and story routes also answer a failed read after selector
resolution with a fixed message instead of the backend error text. The content
routes answer `content file read failed` (`files/read`, `files/lines`),
`content entity read failed` (`POST /api/v0/content/entities/read`), `content
file search failed`, or `content entity search failed`.
`GET /api/v0/repositories/{repo_id}/stats` answers `repository stats query
failed`, keeping `504` when its own route budget ran out, and `.../coverage`
answers `repository coverage query failed`. The service routes answer a fixed
message per step, for example `service context query failed`, `service
investigation enrichment failed`, or `service story ci/cd evidence load
failed`. Each is recorded on the request span. A reader fence on these reads
answers the retryable `503` with `Retry-After`; the content routes and the
service story's ci/cd and supply-chain reads previously answered `500`.

## Repository route read failures

Every `GET /api/v0/repositories...` route and `GET /api/v0/catalog` answer a
failed read with a fixed message per route step instead of the backend error
text (#7674), recorded on the request span. The routes are the repository list,
`by-language`, `language-inventory`, and the `{repo_id}` routes `context`,
`story`, `stats`, `coverage`, `tree`, `content`, `branches`, and `freshness`.
Each step has its own message, for example `repository list count query
failed`, `catalog workload query failed`, `repository story semantic overview
read failed`, `repository tree file list failed`, `repository file content read
failed`, `repository freshness read failed`, or `repository language inventory
read failed`. A reader fence on any of these reads answers the retryable `503`
with `Retry-After`; a content-store read previously answered `500`. A client
cancel answers `499` with the step's message and no span error; the story
route previously answered `500` when the caller canceled mid-read.

Stats and story degrade a failed content-store coverage read to a `200` partial
whose `coverage.last_error` or `coverage_summary.last_error` is the fixed
`content store coverage read failed`, not the error text. A reader fence on that
read answers `503` and a client cancel `499` instead of the partial; see
[Repository stats and story coverage](repository-coverage.md). Context is the
exception for a fence: its headline `file_count` falls back to a graph count
whose own failure propagates, so a reader fence on the content summary keeps
the `200` with `repository_context_content_coverage_degraded` in
`partial_reasons`. A client cancel there answers `499` with `repository context
content coverage read failed`.

## Platform impact read failures

The `POST /api/v0/impact/*` routes answer a failed graph or content read with
`500` and a fixed message for the step that failed, recorded on the request
span, instead of `500` with the backend error text (#7674). The routes are
`blast-radius`, `change-surface`, `change-surface/investigate`, `pre-change`,
`developer-change-plan`, `contracts`, `entity-map`, `resource-investigation`,
`trace-resource-to-code`, `explain-dependency-path`, `trace-exposure-path`,
`trace-deployment-chain`, and `deployment-config-influence`. A route with
several reads names the step, for example `entity map start resolution
failed`, `dependency path ownership check failed`, or `deployment trace k8s
resource query failed`.

A reader fence on any read that fails one of these routes answers the
retryable `503` with `Retry-After`. The `trace-deployment-chain` k8s resource and GitOps evidence
steps, and the code-evidence reads on `change-surface/investigate`,
`pre-change`, and `developer-change-plan`, previously answered `500` or `503`
with the error text. Those code-evidence reads keep their `503` for any other
failure, now with a fixed message such as `change surface code evidence read
failed`. The `contracts` route's unavailable-graph `503` answers `graph
backend is unavailable`, never a wrapped error.

`POST /api/v0/impact/trace-exposure-path` answered a failed source lookup with
`400` and the content store's error text. That lookup now answers `500` with
`exposure path source read failed`, or the reader-fence `503`. A source name
that matches several entities still answers `400` naming them. An ambiguous
workload selector on `trace-deployment-chain` and
`deployment-config-influence` still answers `409` with the selector.

## IaC read failures

The IaC, AWS runtime drift, and replatforming routes answer a failed store or
graph read with `500` and a fixed message for the step that failed, recorded
on the handler span, instead of `500` with the backend error text (#7674). The
routes are `POST /api/v0/iac/dead`, `/iac/unmanaged-resources`,
`/iac/management-status`, `/iac/management-status/explain`, and
`/iac/terraform-import-plan/candidates`; `GET /api/v0/iac/resources`;
`POST /api/v0/aws/runtime-drift/findings`; and the
`/api/v0/replatforming/*` routes (`plans`, `rollups`, `ownership-packets`,
and `GET .../selectors`). Example messages are `count unmanaged cloud
resources failed`, `list AWS runtime drift findings failed`, `IaC resource
graph read failed`, and `read dead-IaC repository files failed`. The selector
inventory keeps its `internal_error` envelope with the capability and
profiles, and its fixed `replatforming selector inventory failed` message.

A reader fence on any of these reads answers the retryable `503`
`backend_unavailable` with `Retry-After`; the routes other than
`POST /api/v0/iac/dead` and the graph read of `GET /api/v0/iac/resources`
previously answered `500`. `POST /api/v0/replatforming/plans` answers a
composed plan that fails its own contract check with `composed replatforming
plan failed contract validation`; the old body quoted finding ids from the
validation error.

## Package registry and secrets/IAM read failures

The `GET /api/v0/package-registry/*` routes (`packages`, `versions`,
`dependencies`, `correlations`, `dependency-chains`, `packages/count`,
`packages/inventory`) and the `GET /api/v0/secrets-iam/*` routes
(`identity-trust-chains`, `privilege-posture-observations`,
`secret-access-paths`, `posture-gaps`, `posture-summary`) answer a failed
store or graph read with `500` and a fixed message for the step that failed,
recorded on the handler span, instead of `500` with the backend error text
(#7674). Example messages are `package registry package query failed`,
`package dependency chain query failed`, `secrets/IAM posture gap query
failed`, and `secrets/IAM posture summary query failed`.

The package-registry scoped-access probes run for a scoped caller before a
row is shown. A probe failure answers `500` with one fixed access-check
message per route, for example `package registry package access check
failed`, and never the empty page a denial answers, so a failure neither
fails open nor reveals whether a package or version exists.

A reader fence answers the retryable `503` with `Retry-After` on every one of
these reads. The `correlations` and `dependency-chains` reads and all five
secrets/IAM reads previously answered `500`.

## Other read routes

These routes answer a failed store or graph read with `500` and a fixed
message, recorded on the handler span, instead of `500` with the backend
error text (#7674):

- `GET /api/v0/ci-cd/run-correlations`, `.../count`, and `.../inventory`, for
  example `count CI/CD run correlations failed`.
- `GET /api/v0/codeowners/ownership`: `codeowners ownership graph read failed`
  or `resolve effective repository owner failed`.
- `GET /api/v0/dependencies`: `dependency graph read failed`.
- `GET /api/v0/freshness/changed-since`, `.../generations`, and
  `.../services/changed-since`, for example `list generation lifecycle
  failed`.
- `GET /api/v0/incidents/{incident_id}/context`: `read incident context
  failed`. A failed scoped authorization check answers `incident context
  authorization failed` and stays fail-closed.
- `GET /api/v0/kubernetes/correlations`, `GET
  /api/v0/observability/coverage/correlations`, `GET
  /api/v0/service-catalog/correlations`, and `GET
  /api/v0/work-items/evidence`, for example `list kubernetes correlations
  failed`.
- `GET /api/v0/metrics/timeseries`: `metrics query failed`.
- `POST /api/v0/terraform/config-state-drift/findings`: `count Terraform
  config-vs-state drift findings failed` or `list Terraform config-vs-state
  drift findings failed`.
- `GET /api/v0/cloud/inventory`: `cloud inventory readback failed`, in the
  route's `internal_error` contract envelope with the profile block. Its text
  was already fixed; a stale reader used to answer this `500`, and a client
  cancel used to read as a server fault.

A reader fence on these reads answers the retryable `503` with `Retry-After`.
The metrics route reads Prometheus, which cannot produce a fence, so it
declares no `503`. The OpenAPI spec now declares that `503` on the CI/CD,
service catalog, Terraform drift, and cloud inventory routes. An incident that is not found
answers `404` with the fixed not-found text, not the wrapped lookup error.

A shared selector helper error that is neither an unmatched nor an ambiguous
selector answers the fixed `500` `repository selector lookup failed`, never a
`400` with the error text.

## Code and entity read failures

The `POST /api/v0/code/*` routes (search, symbols, relationships and their
story, call chains and path comparison, call-graph metrics, complexity,
quality inspection, dead code, divergence, imports, routes to callers,
structure inventory, topics, secrets investigation, bundles, Cypher, and
visualize) and the entity routes (`POST /api/v0/entities/resolve`, `GET
/api/v0/entities/{entity_id}/context`, and the workload and service context,
story, and investigation routes) answer a failed store or graph read with
`500` and a fixed message for the step that failed, recorded on the handler
span, instead of the backend error text (#7674). Example messages are
`call chain graph read failed`, `complexity ranking read failed`,
`divergence report read failed`, `entity resolve query failed`, and
`workload context query failed`. The Cypher and visualize routes keep their
error envelope and carry `read-only Cypher query failed` or `visualization
graph query failed` in it.

A reader fence answers the retryable `503` with `Retry-After` on these reads.
A `503` that reports a configuration or readiness state stays `503` and
carries only that state's own text, with no `Retry-After`, even when the store
wrapped it with more detail. Examples are `content substring indexes are not
ready`, `global entity-name content index is unavailable`, `symbol lookup
backend is unavailable`, and `content relationship builder not configured`.
The content search and deployment-trace routes that report unready substring
indexes answer the same way.

The `POST /api/v0/code/flow/*` routes no longer answer `408` on a client
cancel; they answer `499` like the other routes below, and a read that fails
any other way answers `500` `code-flow read failed`. A call-chain or
path-comparison selector that matches several entities still answers `400`
quoting the selector, the repository id, and each candidate's id, path, and
start line, and a store failure while resolving it answers `500` `call chain
endpoint resolution failed`. A service that is not found answers `404` with
only the selector text. `POST /api/v0/code/language-query` answers a failed
graph or content read with `500` `language query failed` after the reader
fence and graph verdicts, and a client cancel with `499`.

## Client cancels

A client that cancels its request while one of the post-selector reads above
runs, while a selector lookup runs through the shared selector helper, or
while a read on any route in the sections above runs, while
`GET /api/v0/capabilities` loads its catalog (`capability catalog
unavailable`), or while a read on the
[compare and semantic search routes](compare-and-semantic-search-failures.md)
runs, gets `499` with the same fixed message, and
the request span is not marked as an error; the span carries an
`eshu.request.client_canceled` event instead. No route documents `499` in the
OpenAPI spec, because the client has already gone. The server-failure helper
is the only writer of that `499`. The query guard tests (#7674) check writers
they can resolve: a named function, or a method whose receiver type is
evident or matched by name. Through those writers they fail the build on a
direct `500`, `502`, `504`, or `408` write, and on a server-failure body that
takes `err.Error()` or an `fmt` call formatting an `err`-named variable
straight from the call. Outside the guard:

- calls through function values, method values, interfaces, function
  literals, and methods promoted from embedded fields;
- the second status parameter of a writer that forwards two;
- error text first stored in a local (`msg := err.Error()`), read from a
  local named like a sentinel (`errResp.Error()`), or formatted from a
  variable whose name does not end in `err` or `Err`;
- error text behind a literal `1xx`-`3xx` status, and a raw body write
  (`w.Write`, `Encode`) in the handler itself.

The telemetry effects are in
[Failed and canceled query reads](../telemetry/traces.md#failed-and-canceled-query-reads-7626).

## Supply-chain read failures

The `/api/v0/supply-chain/*` query routes, the impact investigation packet,
and the suppression mutation answer a failed store read or runtime probe with
`500` and a fixed message for the step that failed, instead of `500` with the
backend error text (#7674). Examples are `supply-chain impact findings read
failed`, `supply-chain impact runtime context probe failed`, `advisory catalog
read failed`, and `security alert reconciliation count read failed`. The
security-alert repository selector's catalog match and provider scope lookup
answer `repository selector lookup failed`, as its exact resolution already
did. The handler span records the error once and carries the step's message as
its Error description. A reader fence still answers the retryable `503` with
`Retry-After`.

A client cancel on these routes answers `499` with the same fixed message. A
query route logs one INFO `supply_chain_query.stage_canceled` line for the
stage and no `supply_chain_query.stage_failed` line, so a client walking away
does not page at ERROR. The suppression mutation has no stage timer and writes
neither line. A `context.Canceled` from an inner context while the request is
still live is a server fault and answers `500` with `stage_failed`. See
[Logging](../logging.md) for both events.

## Repository selector ambiguity (#10655)

A repository selector that matches more than one repository answers `409`
with `error.code=ambiguous` on every route that resolves it through the shared
request helper or one of the four handlers that share its writer (content
read and search, repository `{repo_id}`, security-alert supply-chain, and the
`ResolveForRequestWithAccess` routes). The candidates carry only repositories
the caller may read: resolution filters matches by the caller's grant before
the body is built, so a grant-scoped caller never sees an unreadable id.

Each entry in `candidates` is an object carrying the canonical `repo_id` and,
when resolution retained it, the repository name in `repo_name` and the
selector field that matched in `match_basis` — one of `id`, `name`, `path`,
`local_path`, `remote_url`, or `repo_slug` (#10707). `repo_id` is the only
field every resolving branch guarantees; `repo_name` and `match_basis` are
additive and omitted when empty, so a caller reads `repo_id` and treats the
rest as optional. Passing that id back as the same selector resolves exactly
one repository, so the follow-up is the same request with the chosen
`repo_id`. The service investigation and service story routes answer the same
candidate objects when their optional `repo` selector is ambiguous. A
non-envelope response carries the packet at the top level with the code and
the typed text:

```json
{
  "status": "ambiguous",
  "selector": "shared",
  "candidates": [
    {"repo_id": "repository:r_a", "repo_name": "shared", "match_basis": "name"},
    {"repo_id": "repository:r_b", "repo_name": "shared", "match_basis": "name"}
  ],
  "truncated": false,
  "code": "ambiguous",
  "error": "Conflict",
  "detail": "repository selector \"shared\" matched multiple repositories: repository:r_a, repository:r_b"
}
```

An envelope request carries the same packet as `error.details` with
`error.code=ambiguous` and the typed text as `error.message`. `truncated` is
always `false`: resolution returns every match. The `/api/v0/code/*` family
keeps its own `400` mapping and is not part of this contract.

## Repository ref conflicts

`GET /api/v0/repositories/{repo_id}/tree` and
`GET /api/v0/repositories/{repo_id}/content` accept an optional `ref` selector
and serve it only when it resolves to the commit the content store holds. A
request without `ref` is never checked: it returns the indexed snapshot and
reports its commit as `ref`, including while a branch head is ahead of that
snapshot during a re-index.

A selector the route cannot serve answers `409` with one of two codes, both
distinct from the `ambiguous` selector code above:

| Code | Meaning |
| --- | --- |
| `ref_not_indexed` | The selector names a captured branch, tag, or head SHA, but that head is not the indexed commit. |
| `ref_metadata_unavailable` | The repository has no captured source refs, so the selector cannot be verified. |

A selector that no captured ref names answers the plain `404` with
`ref not found`. A non-envelope `409` keeps `error` and `detail` and adds the
code and the refs at the top level:

```json
{
  "requested_ref": "main",
  "requested_ref_head_sha": "def456",
  "indexed_ref": "abc123",
  "code": "ref_not_indexed",
  "error": "Conflict",
  "detail": "selected ref is not indexed"
}
```

An envelope request carries the code as `error.code`, the text as
`error.message`, and the refs as `error.details`. `requested_ref` is the
trimmed selector. `indexed_ref` is the commit this read would serve (the
tree's indexed commit, or the requested file's on the content route), and is
empty when the content store recorded no commit. `requested_ref_head_sha` is
present only on `ref_not_indexed`. To read the indexed snapshot, repeat the
request without `ref`. The request span carries an
`eshu.repository.ref_conflict` event whose only attribute is the code.

## Service story ambiguity (#8797)

`GET /api/v0/services/{service_name}/story` answers `409` with
`error.code=ambiguous` when the selector matches more than one workload. The
resolver does not pick one. `repo` filters candidates by repository, so it
separates only services that live in different repositories; two workloads with
the same name in one repository stay ambiguous under `repo`, and `service_id`
is the argument that separates them.

Each entry in `error.details.candidates` keeps `service_id`, `service_name`,
`kind`, `repo_id`, `repo_name`, `environment`, and `match_basis`, and adds
`next_selector`, for example `{"argument": "service_id", "value": "<candidate
id>"}`. The `value` is the candidate's id (a full scoped id, or a handle for a legacy
node), which the route matches exactly. `GET /api/v0/investigations/services/{service_name}` and
`GET /api/v0/services/{service_name}/intelligence-report` return the same candidates. An unknown `service_id` still answers `404`. The MCP tool
`get_service_story` accepts `service_id` on its own and checks it before
`workload_id` and `service_name`.

A candidate marked `legacy_id: true` is a leftover from the identity change:
its id is the name-only handle `workload:<name>`, so it is not the live
workload; choose a scoped candidate. See the
[retirement runbook](https://github.com/eshu-hq/eshu/blob/main/docs/internal/runbooks/legacy-workload-retirement-runbook.md). A
scoped candidate carries no `legacy_id` field. The marker checks only the id
shape; the runbook's dry run decides whether the node is safe to retire. The
marker is information only: the route still answers `409` and does not pick
either candidate (#8795).
