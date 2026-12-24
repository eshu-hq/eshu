# Content-read query handlers

## Purpose

Serves the content read surface: exact file and entity lookups, bounded
file/entity content search over the Postgres content store, and the optional
bounded hybrid (BM25+vector) re-rank of lexical results. All routes hang off
`ContentHandler.Mount` (`POST /api/v0/content/files/read`,
`.../files/lines`, `.../entities/read`, `.../files/search`,
`.../entities/search`).

## Ownership boundary

This package owns everything under `GET/POST /api/v0/content/*`: the handler
struct, the search-request plumbing (`contentSearchRequest`), the
single-entity repository-access helper, the search page bounds, and the
`ContentHybridRanker`. It does not own the `ContentReader` store
implementation or any `content_reader_*.go` file -- those stay in root
package `query` deliberately (see Gotchas below). It does not own auth, the
graph/content port definitions, selector resolution, or the
response-envelope contract -- those live in `querycontract`,
`selector`, and the other leaf packages under `internal/query` (see
Dependencies).

Root package `query` keeps compatibility aliases and forwarders
(`content_read_alias.go`) for `ContentHandler`, `ContentHybridRanker`,
`ContentResultReranker`, `FileContent`, `NewContentHybridRanker`, and the
three search page bounds, so `cmd/api` and `the MCP satellite` build unchanged.
Root also keeps the OpenAPI `content` path constants and the capability
registrations -- they stay in root deliberately, since root owns the router
and always links into the production binary.

## Exported surface

- `ContentHandler` and `Mount` -- the HTTP entry point. `Content` takes any
  `querycontract.ContentStore`; `HybridRanker` takes any
  `ContentResultReranker`.
- `ContentResultReranker`, `ContentHybridRanker`, `NewContentHybridRanker` --
  the bounded hybrid re-rank (see Gotchas below).
- `FileContent` -- alias onto `querycontract.FileContent`.
- `ContentSearchDefaultLimit/MaxLimit/MaxOffset` -- the search page bounds
  root's OpenAPI sweep test asserts the emitted schema against.
- `querycontract.PagedContentSearcher` (in `querycontract`, not here) -- the
  fast-path interface the handler asserts before falling back to the
  per-request search loop.

## Dependencies

The Go standard library, `database/sql` via the store port, and these
`internal/query` leaf packages:

- `querycontract` -- `ContentStore`, `FileContent`/`EntityContent`,
  `RepositoryAccessFilter` + `RepositoryAccessFilterFromContext`,
  response/truth envelopes, `WriteContentSubstringIndexUnavailable`,
  `ErrContentSubstringIndexesNotReady`, `PagedContentSearcher`.
- `selector` -- `ResolveExactForAccess`, `WriteLookupFailure`, and
  `IsNotFound`, the repository-selector resolution and its error mapping the
  search/file/entity paths use.
- `codemodel` -- `EntityIDFromDocument`, the document-ID recovery the
  entity re-rank passes as its rank function (a direct leaf call; root's
  same-named shim in lane-A code stays untouched).
- `auth`, `testutil/content` -- test-only: scoped auth contexts and the
  shared `FakePortContentStore` double the tripwire fake embeds.

It does **not** import root package `query`: that import would cycle, since
root imports this package for the compatibility aliases above.

## Telemetry

No new metrics or logs were added by the move itself. The handler emits the
same `WriteSuccess`/`WriteError` envelopes (now via `querycontract`) under
the unchanged `code_search.content_search` capability and
`content_index` truth basis, so existing dashboards are unaffected.

`ContentHybridRanker` emits one `query.hybrid_rerank` stage span per re-rank
pass that reaches the ranking work (#7746), through
`tracing.StartHybridRerankSpan`. It carries `search.rerank.tool`
(`search_entity_content` or `search_file_content`), `search.rerank.rows`, and
`search.rerank.applied`.

## Rank walk (`rank_walk.go`, #7746)

A `search_entity_content` request with `rank_cursor` reads the first 200
lexical rows of one named repository, scores the whole window through
`EntityWindowScorer` (implemented by `ContentHybridRanker`), and pages it with
`search/rank`. The response carries a `rank_walk` block; rows carry
`search_backend=hybrid` when scored and never `page_position`. The lane is
always `content`; the order is `hybrid`, or `lexical` when no window row
could be scored. The walk records
`eshu_dp_query_rank_cursor_total{tool,outcome,reason}` and the
`search.rank_cursor.*` request-span attributes, and the scoring pass emits a
`query.hybrid_rerank` span with `search.rerank.rows` equal to the window size.
`search_file_content` refuses `rank_cursor` with a typed 400.

A rank-walk page is cursor-paged only: it carries no `next_offset`, and its
`pagination` block is cursor mode with `next_args.rank_cursor` (#12746).

Offset continuations are advertised only where they are servable (#12746).
An `order="unordered"` file page refuses `offset > 0`, so it carries no
`next_offset` or `pagination.next_args`. An unscoped walk page that resumed
from `cursor`, or that the budget cut short, is keyset-positioned: it carries
no `next_offset`, and its cursor-mode `pagination.next_args` resume from
`partial.cursor` with the unconsumed offset `max(0, offset - rows_matched)`
(budget cut), or from the request cursor with `offset + count` (resumed, not
cut). A budget-cut page with an empty cursor advertises no continuation. The
`group_by="repo_id"` shape carries the same `next_offset` and offset-mode
`pagination` as the ungrouped shapes, withheld on a budget-cut page.

## Selector errors

The file read, file lines, and file/entity search routes answer a
repository-selector failure through `writeContentSelectorError`
(`selector_error.go`) in the shared order: a reader fence on the catalog read
answers a retryable 503 through `querycontract.WriteGraphReadError`; any other
failed catalog read answers 500 with the fixed `repository selector lookup
failed` body and an error on the request span (`selector.WriteLookupFailure`);
an unmatched selector answers 404 and an ambiguous one answers 409 with the
structured candidate body (`selector.WriteAmbiguousError`, #10655; #7626 for
the order). Before
#7626 a fence or a failed catalog read answered 400 with the backend error
text in the body.

## Read and search failures

Once the selector resolved, a failed content read or search on all five routes
runs in this order: the search routes' substring-index 503
(`WriteContentSubstringIndexUnavailable`), then
`querycontract.WriteGraphReadError` (a stale or timed-out PostgreSQL reader
answers the retryable 503 with Retry-After), then the search routes'
unsupported-paging 400, then `tracing.WriteServerFailure`. That last step
answers 500 with a fixed body from `failure.go` (`content file read failed`,
`content entity read failed`, `content file search failed`, or `content entity
search failed`) and records the error on the request span. A read that failed
because the caller canceled the request answers 499 with the same body and
only the `eshu.request.client_canceled` span event (#7626). Before this, each
answered 500 with the store's error text as the body and left the span
untouched.

## Gotchas / invariants

**`ContentReader` stays in root, and so does every `content_reader_*.go`
file.** `ContentReader` is shared store infrastructure, not handler code:
sibling-lane files (`cloud_inventory_*`, `documentation_*`, `evidence_*`,
`repository_*`, `semantic_*`, `service_*`, `code_*`) define
`(cr *ContentReader)` read-model methods on it, and it satisfies 13 sibling
interfaces pinned by root's interface-export tripwire. Go requires methods
to live in their type's package, so moving the type would drag sibling
lanes with it. Do not "complete" this move by pulling those files in.

**The paged-search seam is `querycontract.PagedContentSearcher` with
decomposed primitive parameters.** An unexported request type or a
root-local interface could never be satisfied across this boundary -- Go
qualifies unexported names by declaring package, so the assertion would
compile, miss, and silently take the slower loop. Keep the parameters
primitives; reintroducing a shared request struct reopens the silent
fallback. Both sides of the seam are pinned: root's compile-time assertion
in `content_reader.go` and `paged_searcher_tripwire_test.go` here.

**`firstNonEmptyContentRepoID` is a deliberate local copy of root's
`firstNonEmpty`.** An unexported helper cannot be called across a package
boundary. It must stay trivial so the two cannot drift.

**`selectorAwareContentStore` and `contentSubstringIndexNotReadyStore` in
tests are local copies of root doubles**, for the same reason (Go never
compiles one package's `_test.go` into anything another package can
import). Both cite the root original they mirror. The tripwire fake instead
embeds the shared `testutil/content`'s `FakePortContentStore` -- never redeclare
what `testutil/content` already exports.

**The batch entity-access helpers moved with the evidence family**
(`internal/query/evidence/content_entity_access_batch.go`, #6642). Only the
single-entity helper lives here; the batch path filters through the evidence
family's `filterEvidenceCitationEntitiesForAccess`, so the batch file moved
with its sole caller instead of coupling this package to a sibling lane.

**The hybrid ranker never egresses.** `ContentHybridRanker` embeds a
process-local deterministic hash embedder and refuses any provider
embedder: re-rank must never POST source snippets externally, block on a
provider timeout, or bypass the semantic-policy path. `applied=false`
MUST keep the lexical order and the `content_index` truth basis.

### Unscoped file and entity search (#7730, #7009)

`searchFiles` sends a request with no repository filter (explicit, or injected
from a scoped token's grant) to `querycontract.UnscopedFileSearcher` when the
store implements it (`unscoped_search.go`). The store answers inside a work
budget (`ESHU_CONTENT_SEARCH_BUDGET_MS`, see `internal/query/search/unscoped`).
A page the budget cut short is HTTP 200 with `truncated=true`, `data.partial`
(reason, `rows_scanned_in_order`, `rows_matched`, `cursor`, `budget_ms`,
`elapsed_ms`, `overrun_ms`, `progressed`, `hint`) and `truth.level=partial`; the `cursor`
request field resumes it. `searchEntities` does the same through
`querycontract.UnscopedEntitySearcher`, with a four-key cursor (`repo_id`,
`relative_path`, `start_line`, `entity_id`). On `/api/v0/content/files/search`,
`group_by="repo_id"` routes to `querycontract.GroupedFileSearcher` (omits
`results`, returns `groups` ordered `match_count DESC, repo_id ASC`, requires a
trigram when unscoped, always emits `documents_not_searched` when unscoped, and
answers empty grants with `TruthLevelFallback`), and `order="unordered"` routes
to `querycontract.UnorderedFileSearcher` (fast trigram-first path without
cursor resume when unscoped and a trigram exists; scoped requests run ordered
`searchFilesByScope` and emit `order="ordered"` instead of `"unordered"`).
All three unscoped entrypoints (`searchFilesUnscoped`, `searchFilesUnordered`,
`searchEntitiesUnscoped`) also fail closed on `access.Scoped()` and record
`querycontract.ObservePG` alongside `searchFilesGrouped`.
Since #12975 both routes accept `include_lockfiles` (default false), the file
route accepts `language` and `path_prefix`, and the entity route accepts
`order="unordered"` and `budget_ms` at parity with the file route. The grouped
and unordered file fast paths and every unscoped entity search exclude
lockfiles (and, on files, blobs over 262144 bytes) by default and disclose it
in `truth.omissions`; `include_lockfiles=true` searches the full indexes. The
ordered file walk excludes nothing. Scoped grouped file search applies the
same default; other scoped shapes refuse `language`/`path_prefix` with a 400
instead of ignoring them, while explicit `include_lockfiles: false` is the
default on every shape (scoped, unscoped ordered, and `rank_cursor` included)
and is a no-op without a `truth.omissions` entry wherever nothing is
excluded — including the non-trigram `order="unordered"` fallback to the
ordered file walk. A scoped entity `order="unordered"` runs ordered and
echoes `order="ordered"`, mirroring the file route.
A cursor is a 400 on a scoped search, on any `group_by` / `order="unordered"`
call, on the file route when it carries `start_line` or `entity_id`, and on
the entity route when it is non-zero and has no `entity_id`
(`search_request.go`). Every other search shape still goes through
`PagedContentSearcher`.

### Single-item read bounds (#12743)

`read_bounds.go` bounds single-item file, line-range, and entity reads at the
HTTP response boundary: `POST /api/v0/content/files/read` windows large files
at `max_bytes` (default 64 KiB, max 1 MiB) with UTF-8-safe `byte_offset`
continuation (`truncated`, `next_byte_offset`, `pagination`); `POST
/api/v0/content/files/lines` clamps line spans to 500 lines per request with
`truncated` and `next_start_line`; and `POST /api/v0/content/entities/read`
caps `source_cache` at 64 KiB with `source_truncated`, `source_total_bytes`,
and `source_max_bytes`. Small files and entities keep their existing wire shape.

## Related docs

- [HTTP API reference](../../../../docs/public/reference/http-api.md)
