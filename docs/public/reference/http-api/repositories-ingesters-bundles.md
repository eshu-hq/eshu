# HTTP Repository Routes

Use these routes for repository catalog navigation and repository-scoped
context. The container image inventory, ingester status, and bundle search
routes moved to
[Container image, ingester, and bundle routes](images-ingesters-bundles.md)
to keep each reference page under the repository's 500-line cap.

The `-ingesters-bundles` suffix in this page's filename is left over from
before that split and is deliberately kept: the filename is the published URL
slug, `docs/mkdocs.yml` configures no redirect plugin, and renaming it would
break every external link to this page for a cosmetic gain. The nav entry and
this page's title already read "Repositories".

## Repository Routes

- `GET /api/v0/catalog`
- `GET /api/v0/repositories`
- `GET /api/v0/repositories/by-language`
- `GET /api/v0/repositories/language-inventory`
- `GET /api/v0/repositories/{repo_id}/context`
- `GET /api/v0/repositories/{repo_id}/story`
- `GET /api/v0/repositories/{repo_id}/stats`
- `GET /api/v0/repositories/{repo_id}/tree`
- `GET /api/v0/repositories/{repo_id}/content`
- `GET /api/v0/repositories/{repo_id}/branches`
- `GET /api/v0/repositories/{repo_id}/coverage`
- `GET /api/v0/repositories/{repo_id}/deployed-infrastructure`
- `GET /api/v0/repositories/{repo_id}/freshness`
- `GET /api/v0/repositories/{repo_id}/working-context`

`working-context` (#12645) returns a bounded working context that is always
smaller than 10,240 bytes, even for hub repositories: capped GitOps, Crossplane
platform, CI/CD, and package/Terraform sections with exact pre-cap totals, the
repository's environments (optionally narrowed by `?environment=`), an exact
`reverse_dependents_count`, and a `risk_tier` (`low`, `medium`, `high`,
`critical`). Edges are filed by evidence before relationship type, so a
`DEPLOYS_FROM` reusable-workflow edge lands under CI/CD, not GitOps. The
`budget` block reports when the relationship scan limit or the byte budget
trimmed the lists. The classification and risk rules are in the OpenAPI
operation and `go/internal/query/repository/working/README.md`.

`deployed-infrastructure` also returns a `live_kubernetes` section: up to 25
live Kubernetes objects the repository deploys, found through the graph GitOps
binding (an Argo CD application that deploys from the repository, and the
workloads it syncs) and filtered by the caller's grant. Its `status` is
`attached`, `no_binding`, `not_granted` (no grants, or no grant on this
repository), `unavailable`, or `read_failed`. A
failed live read leaves the graph trace in place and adds
`live_kubernetes_read_failed` to `partial_reasons`. Page through the full set
with `GET /api/v0/kubernetes/resources?repo_id=`.

Repository routes accept a repository selector in `{repo_id}`. The selector may
be the canonical repository ID, repository name, repository slug, or indexed
path. The server resolves it to the canonical repository ID before querying.

Scoped tokens are supported on the single-repository `{repo_id}` reads --
`context`, `story`, `stats`, `tree`, `coverage`, `deployed-infrastructure`,
`working-context`, and `freshness` (#5167 Group A; freshness already worked
from #5143; deployed-infrastructure added in #12222; working-context added in
#12645). Each resolves the selector through
the same grant-filtering path (`resolveRepositorySelectorExactForAccess`), so
a repository outside the caller's grant renders `404` rather than leaking
existence, matching every other repository route. The bare list route
`GET /api/v0/repositories` is also scoped-token supported (it filters the
returned catalog to the caller's grant). The `by-language` and
`language-inventory` list variants remain outside the scoped-token allowlist
pending #5167 Group B row-filtering.

`GET /api/v0/repositories/{repo_id}/context` relationship rows include compact
correlation provenance when available: `confidence`, `confidence_basis`,
`resolution_source`, `evidence_type`, `evidence_kinds`, and `resolved_id`.
Use `resolved_id` with `GET /api/v0/evidence/relationships/{resolved_id}` when
a client needs the full evidence preview.

`GET /api/v0/repositories/{repo_id}/context` takes `evidence_detail`, `full`
(HTTP default) or `handles` (MCP `get_repo_context` default); see
[Context Evidence Budget](context-evidence-budget.md). `full` is byte-identical
to today's body. `handles` projects `relationships`,
`relationship_overview.relationships`, `consumers`, `api_surface.endpoints`,
`deployment_evidence.artifacts`, `deployment_artifacts`,
`infrastructure_overview.deployment_artifacts`, `entry_points`, and
`infrastructure` to identity rows, drops the repeated relationship partition
lists and the `evidence_index` regrouping with a pointer, keeps every count,
and names each reduced family with its total in `truth.omissions`. Unknown
values return 400 `invalid_argument` before any read runs.

`GET /api/v0/repositories/{repo_id}/context` and
`GET /api/v0/repositories/{repo_id}/story` both map a bounded graph-read
failure (`ErrGraphReadDeadline`/`ErrGraphUnavailable`) on their summary
counts, narrative rows, and deployment-evidence reads onto the shared
`503 backend_unavailable` / `504 backend_timeout` contract (see
[Graph-read safety](../telemetry/graph-read-safety.md)) rather than answering
a fabricated zero count or empty narrative. The story's workload/platform/
language narrative rows are also bounded at 500 rows
(`repositoryStoryStringRowLimit`); a healthy read that lands past that bound
is capped rather than silently reported as the exact count, and disclosed via
the `story_rows_truncated` reason (`limitations` /
`answer_metadata.partial_reasons`, with `answer_metadata.truncated=true`).
The story's semantic entity and file reads are bounded at 5,000 rows
(`RepositorySemanticEntityLimit`); a row past that cap is disclosed the same way
with `repository_semantic_read_truncated_at_5000`, and the semantic overview and
file-derived stages are then lower bounds.
The context route uses the same 5,000-file bound for its file-derived
`infrastructure_overview` and deployment artifacts. It reads one extra sentinel
row and adds `repository_context_file_read_truncated_at_5000` to
`partial_reasons` when the repository has more files; those overviews are then
lower bounds. If the file read fails, it adds
`repository_context_file_read_degraded` and may omit the overviews.
If the content-file summary fails, context falls back to graph file counts and
languages and adds `repository_context_content_coverage_degraded`; the graph
may lag or omit file classes present in the content store. A stale-reader
fence on the content summary degrades the same way; a client cancel answers
`499` (`repository context content coverage read failed`).
The story's `infrastructure` panel is an auxiliary read layered on top of those
headline facts: a graph-read failure there keeps the response at `200` with
an empty panel instead, and `context` carries an additive `partial_reasons`
array (always present, listing `infrastructure_read_degraded` when that read
failed, or `infrastructure_truncated` when a healthy read landed past its own
5000-row bound on infrastructure-typed entities -- Kubernetes, Terraform,
Terragrunt, ArgoCD, Helm, Kustomize, Crossplane, and CloudFormation, never the
repository's total entity count of any type) while `story` folds the same
reasons into its existing
`limitations` array. The context route's other auxiliary graph reads degrade
the same way (#6810), each with its own reason so an operator can tell which
panel failed: `entry_points_read_degraded`, `relationships_read_degraded`,
`relationship_overview_read_degraded`,
`deployable_unit_relationships_read_degraded`, `consumers_read_degraded`,
`api_surface_read_degraded`, `languages_read_degraded`,
`runtime_declarations_read_degraded`,
`manifest_dependencies_read_degraded` and
`source_tool_breakdown_read_degraded`; `story` carries
`relationships_read_degraded` in `limitations`. This mirrors the `partial_reasons` shape the inventory
route already uses (below) rather than inventing a new one. None of those
reads adds a `_truncated` reason (`api_surface` alone is bounded and discloses
it as `detail_truncated` on its own panel), except the bounded
`runtime_declarations` and `manifest_dependencies` sections, which add
`runtime_declarations_truncated` and `manifest_dependencies_truncated` when a
healthy read lands past the section bound. A failed deployment-artifact read adds
`deployment_artifacts_read_degraded` (#7126; the loads that succeeded are kept); its candidate
bounds add `deployment_artifacts_candidates_budget_reached` or
`deployment_artifacts_related_file_list_truncated_at_5000` (#7951, [details](story-routes.md)).

`GET /api/v0/repositories` accepts `limit` and `offset` and returns
`truncated=true` when more indexed repositories are available. If the graph
cannot serve the count read, the route returns `backend_unavailable` with HTTP
503; if the shared graph-read deadline expires, it returns `backend_timeout`
with HTTP 504. Both responses use the canonical error envelope.

The route also accepts optional `name`, `org`, `include_stubs`, and `projection`
parameters (#10603, #12710):

- `name` is a case-insensitive substring matched against the repository
  `name` or `repo_slug` before count and page, composing with the caller's
  access filter on both the graph and content paths. Empty or
  whitespace-only means absent. Longer than 200 characters answers HTTP 400.
  With `name` present, `total` counts the filtered set, so omit `name` for
  the full inventory count.
- `org` is a case-insensitive organization/owner prefix filter matched against
  `repo_slug` (`org/...`) or, when `repo_slug` carries no namespace separator,
  against `remote_url` owner boundaries (`/<org>/` or `:<org>/`), before count
  and page and composed with the caller's access filter on both the graph and
  content paths. Empty or whitespace-only means absent. Values longer than 200
  characters or containing invalid delimiters answer HTTP 400. With `org`
  present, `total` counts the filtered set.
- `include_stubs` is a boolean flag defaulting to `false`. By default, the
  route excludes unindexed stub and empty-name placeholder `Repository` nodes
  (`coalesce(r.name, '') <> '' AND coalesce(r.evidence_source, '') IN ['projector/canonical', 'retirement/repository']`
  on the graph path, and empty-name or non-canonical, non-retirement
  `evidence_source` rows on the content path), preserving retired repositories
  (#7766). Pass `include_stubs=true` for diagnostic visibility into stub and
  empty-name nodes. Invalid boolean values answer HTTP 400.
- `projection` is `full` (the default on this route) or `compact`.
  `compact` rows carry exactly `id`, `name`, `repo_slug`, and `index_state`,
  skip group and selection annotation, and never emit the
  `repository_group_evidence_missing` reason. The response echoes the served
  mode in `projection`. A `limit=500` page fits the byte budget under
  `compact`; under `full` it remains over budget by design. Any other value
  answers HTTP 400.

Each repository row also carries additive grouping evidence so the Console can
render repository groups without repository-name rules:

- `group_key`: display label for the source-backed group, empty when no group
  evidence exists
- `group_source`: source used for the grouping decision, currently
  `dependency_cluster`, `repository_dependency_flag`, `repo_slug_namespace`,
  `remote_url_owner`, or `missing_evidence`
- `group_truth`: per-row grouping truth such as `derived` or
  `missing_evidence`
- `group_kind`: `cluster`, `source`, `dependency`, or `unknown`
- `group_reason`: bounded explanation for the assignment or missing evidence

Each full (non-compact) repository row also carries lightweight role and runtime
summary signals derived for the page's repositories:

- `role`: `service`, `iac`, `library`, or `repository` (`service` when
  `workload_count > 0`; `iac` when `workload_count == 0` and `infra_families`
  is non-empty; `library` when `workload_count == 0`, `infra_families` is empty,
  and `is_dependency` is true; `repository` otherwise)
- `workload_count`: count of distinct `:Workload` nodes defined by the
  repository
- `platforms`: sorted unique observed runtime platform types (e.g. `eks`, `ecs`)
- `infra_families`: sorted unique infrastructure families observed in indexed
  content entities (excluding any entry already present in `platforms`)

If any auxiliary role/platform/infrastructure read fails, is truncated, or runs
without a backing store, the response still returns HTTP 200 and appends
`repository_role_summary_incomplete` to `partial_reasons`. Compact rows omit
these fields and skip the auxiliary reads.

Each repository row also carries its bounded retirement label (#7766):

- `index_state`: `indexed`, `stub`, `retiring`, or `retired`. An open
  non-complete tombstone reads `retiring`, a complete tombstone `retired`;
  otherwise canonical projector evidence reads `indexed` and its absence
  `stub`. Retiring and retired rows stay in the list, never dropped.
- `retirement`: the tombstone state, retirement id, and completion
  timestamp (null until complete) for `retiring` and `retired` rows; null
  otherwise.

Repositories that participate in a cohesive
`(:Repository)-[:DEPENDS_ON]->(:Repository)` connected component of at most 12
repositories group by **dependency cluster**: a connected-components pass
(union-find) over the undirected dependency graph assigns every repository in
the component the same `group_key` — the display name of the component's **hub**
repository (the member with the most distinct inbound `DEPENDS_ON` edges,
ignoring repeated edges and self-loops, with ties broken by smaller repository
id), resolved from the current page rows, one bounded batched hub lookup, or
the hub id with any `repository:` prefix stripped — with
`group_source=dependency_cluster`, `group_kind=cluster`, and
`group_truth=derived`. Components with more than 12 repositories do not
collapse into a mega-cluster; their members keep `is_dependency` intact and
fall through to the source-backed derivation below. All projected edge sources
— resolver/cross-repo, package-consumption (`projection/package-consumption`),
and code-imports (`projection/code-imports`, repo→repo edges resolved from
per-file external import sources correlated to package-registry ownership) —
feed the clustering. Cohesive dependency clusters take precedence over every
other grouping source. Repositories that participate in no cohesive cluster
fall through to the source-backed derivation: dependency rows group from the
repository dependency flag; source repositories with a remote slug group from
the first slug namespace; source repositories that lack a slug but have a git
remote URL group from the org/owner segment of that remote
(`remote_url_owner`). Rows without any of these carry
`group_source=missing_evidence` and the inventory `partial_reasons` array
includes `repository_group_evidence_missing` instead of forcing a heuristic
group.

The dependency-edge pre-pass (`repository.loadRepositoryDependencyEdges`, via
`resolveRepositoryDependencyEvidence`) issues one bounded
`MATCH (s:Repository)-[:DEPENDS_ON]->(t:Repository) … LIMIT 50001` query per
`GET /api/v0/repositories` call that reaches the graph backend (50001, one
past the 50000-edge bound, so a truncated read is detectable). This same read
backs both the dependency-cluster grouping above and the repository list's
`is_dependency` field (and the catalog's). For unscoped callers, including
`GET /api/v0/catalog`, it first runs the relationship-type count
`MATCH ()-[r:DEPENDS_ON]->() RETURN count(r)` and skips the edge scan when the
graph holds no `DEPENDS_ON` edges. An empty edge set means no clusters and
`is_dependency=false` for every row, so the skip is exact and is not reported
as degraded. Scoped callers always run the grant-predicated scan. It is
instrumented with the `startRepositoryQueryStage` / `Done` timer
(operation=`repository_list`, stage=`dependency_cluster_edges`), which emits
`repository_query.stage_started` and `repository_query.stage_completed` log
events carrying `duration_seconds`, `cluster_count`, `edge_count`, `truncated`,
`error`, `edge_scan_skipped`, and `edge_transfer_capped`. The unscoped read
groups edges by source repository. When the whole-graph `DEPENDS_ON` count,
which includes Workload edges, is above the 50,000-edge bound or could not be
read, it first fetches each source repository's edge count
(`edge_transfer_capped=true`). If those counts exceed the bound, it fetches
only the source groups holding the first 50,000 edges and reports the read
truncated; otherwise the answer is complete and costs one extra statement. A
probe failure still runs the scan and emits a
`repository_query.dependency_cluster_probe_failed` warning; a scan failure also
emits `repository_query.dependency_cluster_scan_failed` with the error text. On
a query error or truncation the handler degrades: `is_dependency` and
dependency-cluster grouping fall back to non-cluster grouping (visible via
`group_source=missing_evidence`) rather than failing the request, and a
structured warning, `repository_query.dependency_edges_degraded` (with
`operation`, `edge_count`, `truncated`, `error`), fires alongside the
`dependency_marker_evidence_incomplete` `partial_reasons` entry documented
above — never the `truncated` field, which means more pages rather than
incomplete auxiliary evidence.

`GET /api/v0/repositories/by-language?language=typescript&limit=100&offset=0`
returns `repository_count`, `file_count`, normalized language aliases, and a
bounded repository page from the Postgres content index. `limit` must be at
least 1; `limit=0` returns HTTP 400. A caller that only needs the counts reads
`GET /api/v0/repositories/by-language/count?language=typescript`, which returns
`repository_count`, `file_count`, and `last_indexed_at` (omitted when no
timestamp is known) without repository rows. Language aliases currently
include:

- `typescript` / `ts` -> `typescript`, `tsx`
- `javascript` / `js` -> `javascript`, `jsx`
- `terraform` -> `terraform`, `hcl`, `tfvars`

`GET /api/v0/repositories/language-inventory?limit=100&offset=0` returns
aggregate repository and file counts for indexed language buckets. This is the
fast "what languages exist?" surface for MCP and API callers; it avoids fetching
every repository and then calling repository coverage one by one.

The repository story `coverage_summary` and the
`GET /api/v0/repositories/{repo_id}/stats` coverage contract, including the
closed set of `last_error` values and the coverage-read failure answers, are on
[Repository stats and story coverage](repository-coverage.md).

`GET /api/v0/repositories/{repo_id}/freshness` (#5143) answers two questions
for one repository: did eshu pick up its latest commit, and is the evidence
for that commit fully built. `verdict=current` speaks to build completeness
for the resolved generation, not necessarily a commit receipt. The response
carries `verdict` (one of `current`, `building`, `behind`, `unobserved`,
`not_selected`, or `unknown`), `observed_commit` (the active generation's source commit SHA --
legitimately empty for non-git scopes, pre-delta-baseline generations, and
snapshot-trigger git generations (`trigger_kind=snapshot`, for example a
cassette-replayed source with no commit to report, as opposed to a
push/delta-triggered sync) -- represented explicitly rather than fabricated,
even when `verdict=current`), `generation` (id, status, trigger_kind,
is_delta, activated_at), `stages` (collected/reduced/projected/materialized
booleans), `outstanding_by_stage` (per-stage/status counts of OUTSTANDING
work only -- pending, claimed, running, retrying, failed, or dead_letter;
succeeded rows are never listed here), and `shared_enrichment` (cross-repo
materialization backlog referencing this repository's generation, kept as a
separate axis so one repository's freshness never blames another
repository's shared backlog). An optional `expected_commit` query parameter
asks whether a specific commit SHA is reflected; a mismatch always renders
`behind`, whether or not a generation is actively progressing.
`unobserved_push` reports a queued or claimed webhook refresh trigger whose
target commit does not match the observed commit. `not_selected` (#7625)
outranks all but `unknown`: every live selector (row younger than
`ESHU_REPO_SELECTION_LIVENESS_WINDOW`) has confirmed evidence it no longer
selects the repository (archived, rule excluded, or unlisted, for two cycles
spanning five minutes), and no generation was observed after that state
began. The always-present `selection` block carries `state` (`selected`,
`not_selected`, `pending_confirmation`, `excluded_still_ingested`, `unknown`),
`reason`, `state_since`, `last_listed_at`, `evaluated_at`, and
`live_selector_count`; only `not_selected` changes the verdict. When `reason`
is `not_listed` (#8454), the block also carries the upstream probe verdict
`classification` (`transferred`, `renamed`, `still_present`,
`not_found_or_inaccessible`), the probe's `successor_slug`, and whether the
successor resolves to a selected scope (`successor_selected`); otherwise all
three read null and false, never as evidence. Scoped tokens
get the same shape; a repository outside the grant 404s like every route.

`GET /api/v0/repositories/{repo_id}/tree` reconstructs the repository directory
layout from the content-store file index (`content_files`). It resolves the
selector, verifies repository identity, and returns a bounded page of one
directory level by default (`limit` defaults to `200`, maximum `1000`). Use
`path` to list a subdirectory, `recursive=true` to return the full subtree,
and `cursor` (set from the previous page's `next_cursor`) to walk additional
pages in deterministic `(type, path)` order (directories before files). Each
response carries `count`, `limit`, `truncated`, `pagination`, and (when more
entries follow) `next_cursor`. Each entry is `{name, type, path}`; file entries
add `size` (line count) and `language` (the detected source type) when indexed,
and directory entries add `child_count` (the number of descendant files in that
subtree). Use `language=<value>` to filter the listing to files of one
language/source type (e.g. `go`, `python`, `hcl`, `yaml`); aliases expand to a
family (`typescript` also matches `tsx`, `terraform` also matches
`hcl`/`tfvars`). Filtering a real directory down to zero matches returns an
empty `entries` array, not a `404` (path existence is resolved unfiltered, so a
real directory with no files in the requested language is an empty `200`). An
exact file supplied as `path` returns `404`, including when `language` is set.
The `path` subtree scope is applied in the content-store read before the
50,000-file scan cap, with or without a language filter. A deep directory whose
files sort beyond the whole-repository cap is still returned; `truncated=true`
signals either that more paged entries follow (`next_cursor` present) or that
the matching files under `path` exceeded the 50,000-file scan cap. The response
`ref` reports the indexed commit SHA the tree was built from. When `ref` is
supplied, it must match a captured source ref name/head SHA that equals the
indexed commit, or the exact indexed commit SHA. A known but unindexed ref or
unavailable branch metadata returns a structured `409` instead of silently
falling back; see
[repository ref conflicts](selector-and-read-failures.md#repository-ref-conflicts).
A request without `ref` serves the indexed snapshot. An indexed repository with
no files returns an empty `entries` array; an unknown repository, unknown
source-backed ref, or subpath returns a `404` envelope. The endpoint never
returns source bytes; use the repository content route for file contents.

`GET /api/v0/repositories/{repo_id}/content?path={file}` returns the indexed
bytes of a single repository file from the content store. `path` is required.
Text files are returned as `encoding=utf-8` with the file in `content`; bytes
that are not valid UTF-8 are returned as `encoding=base64`. `size` is the
original byte length and `truncated=true` signals the response was capped at the
byte limit (cut on a UTF-8 rune boundary for text). `ref` reports the indexed
commit SHA, and `language` is included when the content store recorded it. When
`ref` is supplied, it must match a captured source ref name/head SHA that equals
the indexed commit, or the exact indexed commit SHA. A known but unindexed ref
or unavailable branch metadata returns the same structured `409` instead of
silently falling back, and a request without `ref` serves the indexed file. A
missing path, unknown source-backed ref, or unknown repository returns a `404`
envelope. This endpoint returns the same redacted content the content store
holds; it never reveals secrets the collectors strip during indexing.

`GET /api/v0/repositories/{repo_id}/branches?limit=&cursor=` returns the refs
the console branch selector uses. For Git-backed repositories, ingestion
captures branch names, tag names, ref kind, default-branch marker, head SHA,
observed timestamp, and the content-store indexed timestamp. The response
returns `default_branch` plus `branches[]` rows (kind `branch`) and `tags[]`
rows (kind `tag`), one per source-backed ref. Tags carry the peeled commit SHA
for annotated tags so a release reference resolves to its commit. The
`head_sha` field carries the peeled (^{}) object SHA for annotated tags — a
commit for normal release tags, the dereferenced blob or tree object for
annotated tags of non-commit objects. Older repositories without captured ref
metadata keep the legacy single indexed commit fallback: one `branches[]`
entry carrying `head_sha` and `last_indexed_at`, with an empty `name` and
`default_branch`, an empty `tags[]` array, and `truncated: false` (this path
never paginates), rather than fabricating branch or tag names. A repository
with no indexed commit returns empty `branches` and `tags` arrays; an unknown
repository returns a `404` envelope.

The endpoint is bounded by one `limit` + `cursor` pair over the combined
branches+tags stream, ordered by kind (all branches precede all tags), then by
name — a page containing a tag implies no further branches remain. `default_branch`
(and each branch entry's `is_default`) identify the default branch; the default
branch is not necessarily first in `branches[]` and can appear anywhere
depending on its name. With no `limit`/`cursor` supplied, the response still
defaults to `limit=100` — the endpoint always bounds its response rather than
returning the full unbounded ref list. `limit` accepts `[1, 500]`; an
out-of-range or non-integer value returns `400`. The response always carries
top-level `truncated: bool`; when `true`, `next_cursor` is also present and
the caller pages forward by passing it back as `cursor` on the next request.
Each page's window (the visible `limit` refs after the cursor) is split by
kind into `branches[]` and `tags[]`, so a single page can contain both when
the window crosses the branch/tag boundary. `cursor` is an opaque forward-only
keyset token (version 2) encoding the last-emitted ref's `(kind, name)` sort
key — not a row offset, and deliberately excluding `is_default` — so it
tolerates concurrent ref churn (a ref added or removed, or the default branch
itself changing, between pages) without skipping or duplicating entries. A v1
cursor from before this change decodes as an unsupported-version error rather
than being partially trusted; the caller simply restarts from page 1, which is
safe because the endpoint has no side effects. A malformed, wrong-version,
wrong-kind, or cross-repository cursor returns `400 invalid cursor` rather
than a silently empty or reset page.

The server re-sorts refs by `(kind, name)` using Go's byte-wise string
comparison before paging, rather than relying on the store's `ORDER BY name`
(which is collation/ICU-dependent and can order case-mixed or non-ASCII ref
names differently than Go does) — this closes a latent duplicate/skip for such
names and guarantees the cursor's key always matches the order actually paged.

`tags_truncated` is deprecated in favor of `truncated`/`next_cursor` but keeps
its original meaning: `true` when more tags exist beyond what `tags[]` carries
in the current page, computed from the exact in-memory page remainder. The
per-tag result cap this field used to signal (500 tags) is retired; the general
`limit`/`cursor` pair now bounds both `branches[]` and `tags[]` together.

In filesystem source mode (local repos without a git remote), the collector now
discovers local git refs via `git for-each-ref` and emits them into the content
store's `repository_refs` table, enabling the same branches+tags response as
remote-collected repos. Repositories that are not git repos still fall through
to the legacy indexed-commit fallback.

Repository responses should be treated as:

- canonical identity: `id`
- remote identity: `repo_slug`, `remote_url`
- server-local checkout metadata: `local_path`

If a downstream workflow needs local file operations on a user machine, use
`repo_access` or ask the user for a local checkout path instead of assuming the
server path exists locally.

For indexing workflows, use the CLI or deployment runtime:

- local: `eshu index <path>`
- Kubernetes: repository ingestion is deployment-managed through the ingester
  runtime
