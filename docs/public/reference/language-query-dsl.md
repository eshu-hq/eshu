# Language Query DSL

Eshu exposes a small structured DSL for language-specific entity queries over
indexed code. It is the canonical surface for "give me decorators on this
class," "list methods of this struct," "which imports reference this symbol,"
and similar structured-code questions.

Two transport paths expose the same DSL:

- MCP tool: `execute_language_query`
- HTTP route: `POST /api/v0/code/language-query`

Both accept the same JSON payload. The MCP dispatcher requests the canonical
Eshu envelope from the mounted HTTP route; the direct HTTP handler currently
returns the data object itself.

## Payload

```json
{
  "language": "python",
  "entity_type": "class",
  "query": "User",
  "repo_id": "eshu",
  "limit": 25,
  "offset": 0
}
```

### Fields

| Field | Required | Type | Default | Meaning |
| --- | --- | --- | --- | --- |
| `language` | yes | string | — | Canonical language name. See [Supported languages](#supported-languages). |
| `entity_type` | yes | string | — | Entity kind to search for. See [Entity types](#entity-types). |
| `query` | no | string | empty | Optional name-substring filter applied to the entity. Empty = list all matching entities. |
| `repo_id` | no | string | empty | Optional repository selector narrowing the search to one repository. Resolved before either backend is read, so a name or short form is accepted and a non-canonical one that resolves to nothing is rejected; a canonical id is taken as given, and for a scoped token still checked against the grant. See [Repository scope](#repository-scope). |
| `limit` | no | integer | 50 | Maximum number of results. Values above 200 are silently clamped to 200. |
| `offset` | no | integer | 0 | Zero-based result offset (`0`–`199`; values `< 0` or `> 199` return HTTP 400). Responses include `offset`, nullable `next_offset`, `truncated`, and canonical `pagination` metadata over the bounded 200-row anchored window. |

## Repository scope

`repo_id` is a selector, not a raw id. It is resolved through the same
repository-selector path the rest of the code family uses
(`ApplyRepositorySelectorForAccess`, served by the `eshu-api` query service
since `#13261` retired the in-tree `go/internal/query/` copy),
before either backend is read, so a repository name resolves as readily as a
canonical id -- and a
NON-CANONICAL selector that resolves to no repository is rejected with `400`
rather than quietly matching nothing, whoever sends it
(`TestLanguageQuerySharedKeyRepoIDGoesThroughTheSelector`'s
`unresolvable_selector_is_rejected` sub-case).

A canonical id -- the `repo://`, `repo-` and `repository:` forms -- is taken as
given and never resolved, and what that means depends on the caller:

- For an UNSCOPED shared, admin, or local token, an unindexed canonical id is
  not an error: the read is anchored to it and answers `200` with an empty
  `results` list (`TestLanguageQueryCanonicalRepoIDIsTakenAsGiven`, with
  `canonical_id_anchors_the_read` covering the indexed case).
- For a SCOPED token it is still checked against the grant, so a canonical id
  outside the grant is a `400` exactly like any other selector outside it
  (`TestLanguageQueryUngrantedRepositorySelectorIsRejected`, whose ungranted
  `repo_id` is itself a `repo://` id).

For a scoped token the resolution is bound to the caller's grant, and every read
this route makes is bound to it as well. Three consequences are worth stating
plainly:

- A `repo_id` naming a repository the token was not granted is rejected with
  `400`. It is not distinguishable from a repository that does not exist, and no
  entity backend is read. (For a non-canonical selector the selector's own
  grant-filtered repository lookup does run first; that is what resolves the
  name, and it cannot reach outside the grant.)
- With no `repo_id`, the search covers the granted repositories only. The graph
  read binds the grant as a predicate and the content read binds it as an id
  list; neither can return an entity from a repository outside it.
- A token with no repository grants at all gets `200` and an empty `results`
  array, answered without reading a backend. That is the route's normal success
  shape for such a caller, not an error. It carries the same `200` and the same
  empty `results` array as a granted search that matched nothing; what differs is
  the truth envelope's `reason`, which names the grantless case ("the caller's
  grant admits no repository, so no backend was read"). Nothing about what the
  index contains is revealed either way.

A shared, admin, or local token is unscoped and searches every indexed
repository, as before. The selector resolution applies to it too, so a
non-canonical `repo_id` that resolves to nothing is a `400` for every caller.
The canonical form is where the two caller classes part: an unscoped caller's
unindexed canonical id answers `200` with an empty `results` list, while a
scoped token's canonical id outside its grant is a `400`.

## Supported languages

Accepted names:

`c`, `cpp`, `csharp`, `dart`, `elixir`, `go`, `haskell`, `hcl`, `java`,
`javascript`, `jsx`, `kotlin`, `perl`, `php`, `python`, `ruby`, `rust`,
`scala`, `sql`, `swift`, `tsx`, `typescript`.

`jsx` normalizes to `javascript`; `tsx` normalizes to `typescript`.
Unsupported languages return HTTP 400 with the valid values.

On the graph path the language filter matches the `language` property the
projector stamped on each file or entity, bound as a list of spellings:
the canonical name plus the parser's own key where they differ (`tsx` for
`typescript`, `jsx` for `javascript`, `c_sharp` for `csharp`). It does not test
file extensions; the `ENDS WITH` fallback the builders used to carry admitted
every file on the pinned NornicDB build (#6546, recorded in
[NornicDB Path-Predicate Pitfalls](nornicdb-path-predicate-pitfalls.md)).
A file answers under the language whose parser claimed its extension, so `.h`
headers are `cpp` rather than `c`. An extension no parser claims never becomes
a File node and is under no language at all. Of the four the retired fallback
map promised but no parser claimed, `.hxx`, `.kts` and `.pyi` are registered
under cpp, kotlin and python since #6578 and answer like their siblings;
`.lhs` stays unclaimed because the Haskell grammar has no literate mode and
drops every symbol of a bird-track file.

Accepted here means the route can query indexed entities for that language; it
does not promote every framework, route, outbound-contract, dead-code, or
cross-repo relationship claim to full parity. The current feature-level contract
is the [Language Feature Parity Ledger](../languages/support-maturity.md#language-feature-parity-ledger),
which marks supported, partial, and derived features and links each row to
implementation, tests, docs, read surfaces, and follow-up issues. Features
marked partial or absent from the ledger remain unsupported for API/MCP parity
claims even when the parser can index source entities.

## Entity types

Entity types are resolved against three backing stores:

- **Graph-backed** — served from the canonical graph backend when available.
- **Graph-first with content fallback** — graph first, falls back to Postgres
  content store if graph is empty for the language/type.
- **Content-only** — served from the Postgres content store.

Accepted values in the current `entity_type` enum:

`annotation`, `class`, `component`,
`directory`, `enum`, `file`, `function`, `guard`, `impl_block`, `macro`,
`module`, `module_attribute`, `protocol`, `protocol_implementation`,
`repository`, `sql_column`, `sql_function`, `sql_index`, `sql_migration`, `sql_table`,
`sql_trigger`, `sql_view`, `struct`, `terraform_backend`, `terraform_check`,
`terraform_import`, `terraform_lock_provider`, `terraform_module`,
`terraform_moved_block`, `terraform_removed_block`, `terragrunt_config`,
`terragrunt_dependency`, `terragrunt_input`, `terragrunt_local`, `type_alias`,
`type_annotation`, `typedef`, `union`, `variable`.

`atlantis_project`/`atlantis_workflow` are **not** language-queryable and are
deliberately absent from the enum above: Atlantis entities carry language
`yaml`, which `language-query` does not accept, so no language/entity_type pair
could return rows. They are served instead by `resolve_entity` /
`get_entity_context` (which resolve the `AtlantisProject`/`AtlantisWorkflow`
graph labels and return their outgoing governance edges) and by
`list_relationship_edges` for the MANAGES / ATLANTIS_DEPENDS_ON / USES_WORKFLOW
verbs. See [Atlantis Parser](../languages/atlantis.md#query-surfacing).

`flux_kustomization`/`flux_git_repository`/`flux_oci_repository`/`flux_bucket`/
`flux_helm_release`/`flux_helm_repository` are likewise **not**
language-queryable and are deliberately absent from the enum above: Flux CRs
carry language `yaml`, which `language-query` does not accept. They are
served by `get_entity_context`, which resolves the `FluxKustomization` /
`FluxGitRepository` / `FluxOCIRepository` / `FluxBucket` / `FluxHelmRelease` /
`FluxHelmRepository` graph labels and surfaces their typed fields (`url`,
`source_ref_*`, `chart_ref_*`, `ref_*`, `bucket_name`, `endpoint`, `provider`,
`source_path`, `target_namespace`, `chart`, `chart_version`, `repo_type`,
`generate_name`) through content-metadata enrichment, and by
`list_relationship_edges` for the `RECONCILES_FROM` verb (issue #5360 PR B; a
`FluxKustomization` reconciling manifests from its resolved source CR --
extended by issue #5483 C1 to `FluxHelmRelease` chart/chartRef resolution,
though the HelmRelease-sourced edges are reachable only through
`get_entity_context`, not the `list_relationship_edges` slice, which stays
anchored on `FluxKustomization`). `resolve_entity` by name is a separate,
still-deferred follow-up. See [Flux Parser](../languages/flux.md).

`guard` is a semantic filter over `function` entities and returns
guard-classified functions only.

### The `directory` entity type

`directory` is graph-only -- it has no content-store fallback, so a graphless
profile answers it with `501 unsupported_capability` rather than an empty page
-- and since #6541 it is the one entity type this route does not serve with a
single self-sufficient graph statement. What a caller sees differs from the
other entity types in these ways.

**File counts use File ownership.** The route seeks directories by their
`repo_id`, then counts only contained Files whose own `repo_id` matches that
repository. A stale `CONTAINS` edge to a File owned by another repository, or
to a File without an owner, does not increase `file_count`. A directory with
no matching-language, owned File is absent rather than returned with count
zero. This closes the cross-repository aggregate-count window in #6703; the
route still does not return File paths or identities through directory rows.

**Ordering and page membership are now a function of the data.** Directory rows
come back ordered by `file_count` descending, then `repo_id` ascending, then
`name` ascending. The route used to order on `file_count` alone, which decided
the ORDER of the page but not its MEMBERSHIP: whenever equal-`file_count` rows
straddled the `limit` boundary, which of them survived was the backend's
choice, and the two pinned NornicDB builds returned different pages from the
same fixture. The three-key order is applied both in the graph statement and
again over the whole result before truncation, so the page is the top `limit`
rows of that total order on either backend. One residual is NOT closed: `name`
is the directory path's last segment, so two directories in the same repository
can share it (`internal`, `testdata`, `v1`), and a pair that also ties on
`file_count` ties on all three keys. Which of that pair is kept is still the
backend's choice. It is unobservable today only because of the next point.

**`entity_id` comes back as an empty string and `file_path` is absent on every
directory row.** The canonical projector writes neither `id` nor
`relative_path` onto a Directory node, and the response builder renders those
two missing values differently: `entity_id` is always emitted and carries `""`,
while `file_path` is dropped from the object entirely. Neither is JSON `null`,
so an integrator must test `entity_id == ""` and treat `file_path` as an
optional key rather than comparing either against `null`. A directory result
therefore carries `entity_id` (empty), `name`, `labels`, `repo_id`,
`file_count`, and `repo_name` when the name lookup resolved. That predates
#6541 and is not fixed by it; it is stated here because it is also what makes
the tie residual above invisible on the wire -- two rows tied on all three keys
serialize identically, both carrying `entity_id: ""` and neither carrying
`file_path`.

**`repo_name` comes from a second lookup, and can be absent.** The main
statement no longer binds a Repository node at all; it seeks each granted
repository's directories directly by the indexed `repo_id` the Directory node
carries, which is what makes the read fast. `repo_name` is filled afterwards by
a bounded name lookup over just the repository ids left on the truncated page.
A directory whose repository node cannot be resolved therefore arrives with
`repo_name` absent, where the earlier repository-joined statement would have
dropped the row from the answer entirely. `repo_id` is always present.

**Unscoped callers pay one extra graph read.** A scoped token's repository list
is derived from its grant, and a request naming `repo_id` uses that repository
alone; either way a list that resolves to nothing answers `200` with an empty
`results` list without reading directories. An unscoped admin, shared, or local
token that names no `repo_id` has no such list, so the handler enumerates
repository ids from the graph first and seeks within them. Cost grows with the
number of repositories the caller may read.

Operators get a `language query directory read` debug log per request carrying
`repositories` (the grant width actually seeked), `rows_returned` (what the
backend sent), `rows_kept` (what survived truncation) and
`repositories_named` (how many the name lookup resolved), which is what
separates a slow wide grant from a backend returning far more rows than the
page needs.

#### Deployment requirement

This entity type depends on the `directory_repo_id` index over
`Directory.repo_id` (declared in `go/internal/graph/schema_tables_indexes.go`
and applied by `eshu-bootstrap-data-plane`). The index is a precondition, not
an enhancement, and what skipping it costs depends on who calls. The #6541
pre-File-ownership shape was measured on a 50-repository corpus at limit 50:
without the index it was slower than the statement it replaced *for unscoped
callers* -- 15.384s against 12.484s. An unscoped deployment that skips it is
worse off than before rather than merely un-optimised. Scoped callers are still faster without the
index than they were before it (grant-1 0.333s against 15.722s, grant-5 1.498s
against 16.228s, grant-50 15.987s against 33.964s), but far slower than with it
(grant-50 8.534s against 15.987s). The queryplan
manifest entry `QP-LANGUAGE-DIRECTORY` names it in `required_schema`, and the
live planner gate profiles the statement against Neo4j with the index present
and rejects any plan that is not anchored on it. Those historical measurements
are in
(#6541) and
(#6541); the #6703
ownership-check measurements are in
(#6703).

## Capability Mapping

Selected semantic filters answer symbol-graph capabilities from the
[capability matrix](capability-conformance-spec.md). Truth ceilings for those
capabilities are:

| Capability | `local_lightweight` | `local_authoritative` | `local_full_stack` | `production` |
| --- | --- | --- | --- | --- |
| `symbol_graph.class_methods` | `derived` | `exact` | `exact` | `exact` |
| `symbol_graph.decorators` | `derived` | `exact` | `exact` | `exact` |
| `symbol_graph.argument_names` | `derived` | `exact` | `exact` | `exact` |
| `symbol_graph.imports` | `derived` | `exact` | `exact` | `exact` |
| `symbol_graph.inheritance` | `derived` | `exact` | `exact` | `exact` |
| `symbol_graph.language_entities` | `derived` | `exact` | `exact` | `exact` |

Under `local_lightweight`, answers are served from indexed entities and
relational content without the authoritative graph. Higher profiles serve the
authoritative graph and upgrade to `exact`.

`symbol_graph.language_entities` -- the route-level capability backing this
`/api/v0/code/language-query` route's entity lookups across the graph-backed,
graph-first-content, and content-only entity-type families -- is
`production: experimental` in the capability matrix
(`specs/capability-matrix/language-entities.v1.yaml`): the query handler is
proven by `go_test`, but no deployed-readback `remote_validation` artifact
exists yet for this route-level capability, so it stays experimental until one
is committed.

## Example request

HTTP:

```http
POST /api/v0/code/language-query HTTP/1.1
Content-Type: application/json

{
  "language": "python",
  "entity_type": "class",
  "query": "User",
  "repo_id": "eshu",
  "limit": 10
}
```

Direct HTTP response:

```json
{
  "language": "python",
  "entity_type": "class",
  "query": "User",
  "results": [
    {
      "entity_id": "py-user-class-1",
      "name": "User",
      "labels": ["Class"],
      "file_path": "src/models/user.py",
      "repo_id": "eshu",
      "language": "python",
      "start_line": 12,
      "end_line": 87,
      "metadata": { "semantic_kind": "data_class" }
    }
  ],
  "source_backend": "graph"
}
```

`source_backend` reports which backend actually served the response:

| Value | Meaning |
| --- | --- |
| `graph` | An authoritative graph-only read served every result, with nothing for the content store to add (or no content reader configured). |
| `hybrid_graph_and_content` | The graph served the result and at least one row was enriched with Postgres content-store metadata. |
| `postgres_content_store` | The Postgres content store served the entire answer -- either the entity type is content-only, no live graph backend is configured (the normal shape for a graphless profile: `local_lightweight` or `ESHU_DISABLE_NEO4J=true` wire a driverless `*Neo4jReader` rather than a nil one, and this route treats that the same as no graph reader), or a graph-first read returned zero rows and the content-store fallback served the result instead. |
| `no_backend_read` | No backend was read at all: the page a scoped token with no repository grants gets, answered from the grant alone without touching either backend. The truth envelope's `reason` names that case exactly, its `basis` is the matching `no_backend_read`, and the same pair appears on `POST /api/v0/code/imports/investigate`'s equivalent page. |
| `unavailable` | Defensive fallback for a truth basis this route does not otherwise recognize. It is not reachable under the current dispatch: every reading branch of `handleLanguageQuery` only ever passes `TruthBasisAuthoritativeGraph`, `TruthBasisHybrid`, or `TruthBasisContentIndex`, and the empty-grant page passes `TruthBasisNoBackendRead`. Until #6544 this value carried the no-read meaning as well, because neither vocabulary had a member for a page produced without a read; both now do. |

### Content-metadata enrichment

When the graph serves a page, the route adds Postgres content-store metadata to
its rows (docstrings, decorators, semantic kinds, and similar parser fields).
A graph-owned value wins over a content value at the same key. Which content
rows the route reads depends on the row's graph label.

**Id-anchored labels.** For `Function`, `Class`, `Struct`, `Enum`, `Union`,
`Macro`, `TypeAnnotation`, `Annotation`, and `TerragruntDependency` (#7247),
the graph node's `entity_id` is the content store's primary key for the same
entity. The route reads those rows by the page's own ids: one bounded lookup,
bound to the request's `repo_id` or the caller's repository grant. It reads no
`source_cache`. A content row merges only into the graph row with the same id
and the same repository. This covers the `function`, `class`, `struct`,
`enum`, `union`, `macro`, `type_annotation`, `annotation`,
`terragrunt_dependency`, and `guard` entity types.

**Page-read labels.** `Module`, `Variable` (`module_attribute`), the SQL
labels, `TerraformModule`, `TerragruntConfig`, `Component`, `ImplBlock`,
`TypeAlias`, and `Typedef` still use the filtered content page. That page is
merged by repository, file path, label, name, and start line. It is ordered
and matched independently of the graph page, so on a large repository it
can share few rows with the graph page. Those rows keep only their graph
metadata. `Variable` stays on this path on purpose: a dependency-manifest
`Variable` has a different content id than its graph node.

**Labels with no enrichment.** A label with no content entity type never
reaches the enrichment: `Repository`, `Directory`, `File`, `Protocol`,
`ProtocolImplementation`, `TerraformBackend`, `TerraformCheck`,
`TerraformImport`, `TerraformLockProvider`, `TerraformMovedBlock`, and
`TerraformRemovedBlock`. Their rows carry only graph metadata, with no content
read.

**What changed in #7247.** The row set, the order, and every non-metadata
field are unchanged. Rows of an id-anchored label that the page read used to
miss now carry their content metadata. The same answer can therefore move
from `basis: authoritative_graph` / `source_backend: graph` to
`basis: hybrid` / `source_backend: hybrid_graph_and_content`. A row with no
content row keeps its graph metadata, and a page where no row merged content
metadata stays `basis: authoritative_graph` / `source_backend: graph`.

Operators see the enrichment on the request span
(`eshu.language_query.metadata_path`, `..._metadata_rows_enriched`,
`..._metadata_rows_missing`) and on
`eshu_dp_language_query_metadata_rows_total{metadata_path, outcome}`. A row
counts as `missing` when it merged no content metadata. On `anchored` that is
no content row for its id, a content row whose metadata holds nothing beyond
fingerprint keys (for example a struct with no docstring), or a content row in
another repository. On `page_read` it is no page row with the same key, or a
matched row with no metadata beyond fingerprint keys. The counter does not
separate those causes.

## Errors

| Error | Cause |
| --- | --- |
| HTTP 400 `language is required` | `language` missing or empty. |
| HTTP 400 `entity_type is required` | `entity_type` missing or empty. |
| HTTP 400 `unsupported language "<x>"` | `language` not in the canonical set. |
| HTTP 400 `unsupported entity_type "<x>"` | `entity_type` not in the enum. |
| HTTP 400 (selector) | A non-canonical `repo_id` resolves to no repository the caller may read -- it names nothing, or names a repository outside a scoped token's grant. The two are not distinguished, for any caller. A canonical id (`repo://`, `repo-`, `repository:`) is taken as given rather than resolved, so for an UNSCOPED caller an unindexed one answers `200` with an empty `results` list instead of `400`; for a SCOPED token a canonical id outside the grant is still `400`. See [Repository scope](#repository-scope). |
| HTTP 500 `language query failed` | An unrecognized error from the graph or content read path -- one `WriteGraphReadError` does not map to a bounded sentinel (400/501/503/504). This is the route's most likely non-sentinel failure. The response body stays static on purpose; the request span and the operator log carry the cause, and the log adds a bounded `failure_class` key for triage. |
| HTTP 499 (not declared in OpenAPI) | The caller canceled the request while the graph or content read ran. The route records the cancel as an `eshu.request.client_canceled` event on the request span, leaves the span status Unset, and does not answer `500`. See [selector and read failures](http-api/selector-and-read-failures.md). |
| HTTP 501 `unsupported_capability` | Two distinct causes share this status, distinguished by the response `message`. Reachable today: `entity_type` is one of the graph-only kinds (`repository`, `directory`, `file`) and no live graph backend is configured -- `local_lightweight` and `ESHU_DISABLE_NEO4J=true` both wire a driverless `*Neo4jReader`, which this route treats the same as no reader, and those entity types have no content-store equivalent to fall back to. Not reachable today: the running profile's capability-matrix ceiling is unset for `symbol_graph.language_entities`; every profile currently committed in `specs/capability-matrix/language-entities.v1.yaml` has a non-nil ceiling, so the profile-level gate cannot fire under the current matrix, though the handler still checks it first. |
| HTTP 503 `backend_unavailable` | The graph backend is unavailable for this bounded read. Retry with backoff. |
| HTTP 504 `backend_timeout` | The graph-read deadline expired before this bounded read completed. Retry with backoff. |

## Adding Or Promoting Language Query Support

Parse-only behavior is not supported query behavior. A parser can emit rows for
a language or entity kind while `execute_language_query` still rejects that
language, omits that entity type, or returns only a lower-authority fallback.

When adding or promoting language-query support:

1. Update the Go registry or handler enum that accepts the `language` or
   `entity_type` value. The accepted-language set is `supportedLanguages` in
   `go/internal/query/language/registry.go` — that is the file to edit when
   adding or removing an accepted language. The alias table behind the `jsx`
   and `tsx` normalizations above, and the coverage maps, live separately in
   `go/internal/query/querycontract/taxonomy/language.go` so every
   handler-family subpackage, this one included, can reach them.
   `language/registry.go` calls `taxonomy` directly as
   `canonicalLanguage` and `NormalizedVariants`; root package `query` (#6642)
   does not re-export the taxonomy helpers itself, it forwards to this
   package's own spellings (`normalizedLanguageVariants`) for its own staying
   callers.
2. Add focused HTTP or MCP coverage for the accepted value, unsupported-value
   error behavior, limit handling, and deterministic result shape.
3. State whether the entity type is graph-backed, graph-first with content
   fallback, or content-only.
4. Update the affected language page with the query surface and proof path.
5. Update `specs/language-feature-parity-ledger.v1.yaml` so the promoted
   feature has implementation files, test files, docs, read surfaces, parser
   backing, and deterministic no-provider proof.
6. Update this page when accepted values, backing-store behavior, error
   semantics, truth ceilings, or HTTP/MCP parity changes.
7. Run `scripts/verify-parser-relationship-kit.sh`, focused query tests, the
   docs build, and `git diff --check`.

Guardrails:

- Dynamic imports, runtime plugin loading, reflection, generated code,
  framework discovery, and framework-specific roots remain unsupported query
  behavior until the query path has focused tests for that exact pattern.
- A language page can document source evidence or parser metadata without
  adding it to this DSL. Do not list a value here until the route accepts it.
- Unsupported languages and entity types must fail cheaply with the documented
  errors instead of returning empty supported-looking results.
- If the answer is profile-limited, stale, partial, or unsupported, preserve the
  normal Eshu truth and error conventions instead of silently downgrading.

## Related

- [HTTP API Reference](http-api.md)
- [MCP Guide](../guides/mcp-guide.md)
- [Capability Conformance Spec](capability-conformance-spec.md)
- [Truth Label Protocol](truth-label-protocol.md)

## Where the implementation lives

The DSL described above is unchanged by the #6060 handler-family split and the
later #6642 move of the route's own handler family, but the code behind it has
moved twice, and the note is here so a reader tracing a field back to its
producer does not start in the wrong package.

`POST /api/v0/code/language-query` itself -- the handler, its Mount method,
the four Cypher builders, and the language name/spelling registry -- lives in
`internal/query/language` (#6642). The same package also carries
`MountLanguageQuery` (`query_mount.go`), a single-route mount seam that
registers only this route on a caller's mux from `LanguageQueryDeps` so a
library consumer (the eshu-api extraction, eshu#9669) serves the unchanged
handler without the rest of the query surface; it adds no DSL behavior — no
profile defaulting, validation, or Cypher of its own. Root package `query` keeps every pre-move
exported spelling (`LanguageQueryHandler`, `SupportedLanguages`,
`SupportedEntityTypes`, and the unexported forwarders staying root callers
use) through a compatibility stanza in `language_alias.go`.

The graph-row metadata projection that fills a language-query result's
`metadata` object, and the entity-type mapping that decides which label a row
resolves to, live in `internal/query/querycontract/taxonomy`. The graph-first
content-backed map (`GraphFirstContentBackedEntityTypes`, with
`internal/query/language`'s `entities.go` keeping a same-value alias) is
canonical there too since the #6060 entity move; no mapping entry changed. The
Cypher projection fragment those reads splice into their statements lives in
`internal/query/graph/rows`, which is separate because it also decodes
graph-driver row types that the dependency-neutral contract package may not
import. The one-sentence `semantic_summary` and the `semantic_profile` block
are rendered in `internal/query/entitysemantics`.

No request field, response field, filter, ordering or bound changed. The query
text is byte-identical across the move: a tree-wide comparison of every Cypher
literal under `internal/query` matches the pre-move tree exactly.
