# Code Query Family (`go/internal/query/codequery`)

The code-family query handlers: `*CodeHandler`, its `Mount` route table
for `/api/v0/code/*`, and the NornicDB/postgres readers behind search,
symbols, structural inventory, topics, secrets, imports, call graph,
flow, relationships, dead code, complexity, quality, call chain,
route-to-caller, cypher, visualize, and bundles.

It moved out of root package `query` (#6060 lane A) so the family can be
read, tested, and changed without pulling in the rest of the query
surface. The directory is over the dirgate file cap and is held at its `baseline-cap.tsv` row; growth needs a `Dirgate-Growth` trailer.

## How it connects

- Root keeps `type CodeHandler = codequery.CodeHandler`
  (`go/internal/query/code_alias.go`) and the seam
  (`go/internal/query/code_seam.go`) for staying callers: content
  readers, the contract capability matrix, and both cmd wirings.
- `codemodel` (sibling leaf) owns the read-model builders, row
  decoders, and response shapers this family's handlers execute.
- Language-specific queries are NOT here: `language.Handler` lives in
  the sibling leaf `go/internal/query/language` (root aliases it as
  `LanguageQueryHandler`) and mounts from `APIRouter.Mount` via its own
  `Language` field. That leaf imports this package, so this package must
  not import it back. Both cmd wirings construct it with
  Neo4j/Content/Profile/Logger.
- Tests that pin production Cypher bytes drive handlers over HTTP
  (`httptest` + `handleSearch`-style direct handler calls), never
  over internal helpers: `handleSearch` probes with limit+1, so a
  body limit of 9 drives the graph builder with 10.
- Repository-scoped code-search fallback asks `ContentStore.SearchCodeCandidates`
  for language and exact-name predicates before each bounded content page.
  The unfiltered fallback keeps its existing name-then-source reads.
- A `find_code` request with `rank_cursor` (#7746) goes to `handleRankWalk`
  (`rank_walk.go`). `selectCodeSearchLane` picks the lane as an offset
  request does (graph first; content when the graph has no rows or `Neo4j`
  is nil), and the cursor pins it. The graph lane keeps its own order
  (`graph_name`); the content lane is ranked through
  `codemodel.CodeWindowScorer` (`hybrid`) unless `exact=true` or no ranker
  can score (`lexical`). A positive offset or a missing `repo_id` answers a
  typed 400; a changed lane, window, or order answers 409.

## Contracts (must hold)

- **Never import root package `query`.** Root imports this package;
  the reverse is an import cycle. Qualify to the leaves instead.
- **The divergence rollup stays in this package.** It must stay beside
  the `CodeHandler`'s unexported wrapper and outlier tracks and the
  `divergenceStore` interface it shares with the findings read. A
  subpackage split would re-export those seams for one report.
- **Relocated, not rewritten.** Queryplan-pinned builders keep their
  emitted Cypher byte-identical. Where the move forced a spelling
  change (a seam export, a leaf qualification), a same-named alias
  (`relationshipStoryRequest`, `callGraphMetricsEdgeScanLimit`)
  preserves the declaration bytes so `source_sha256` keeps matching.
  Never re-freeze a `cypher_sha256`.
- **Moving a builder moves its pin.** Update the `file:` path (and
  the `source_sha256` only when the declaration bytes changed for a
  sanctioned reason) in
  `go/internal/queryplan/testdata/{handler-hot-cypher,hot-cypher}.yaml`
  and re-run `go test ./internal/queryplan/`.
- **Selector failures map in one place.** `ApplyRepositorySelectorForAccess`
  serves every `repo_id` selector in the family, including
  `POST /api/v0/code/language-query`. A reader fence or graph verdict answers
  503/504, any other backend read failure answers 500 with the fixed
  `selector.LookupFailureMessage` body and a span error (#7626), and an
  unmatched or ambiguous selector answers 400.
- **Live proofs stay honest.** `live_nornicdb_reader_test.go` is the
  test-only live-backend reader (no production read policy); the
  `live_nornicdb_*` tag-gated files prove query text against a real
  backend, not the policy layer.

## Offset paging (#12746)

Paged code routes validate `offset` (400 below 0 or above the route cap),
emit `offset`, `next_offset` (null when no continuation is servable), and the
canonical `pagination` block, and withhold `next_offset` and
`pagination.next_args` past the cap. Graph pages render `SKIP $offset`
after the final `ORDER BY` (which ends on a unique id) and after every grant
predicate. The Cypher and visualize routes splice `SKIP` only before the
terminal `LIMIT` they append themselves: a statement with its own terminal
`LIMIT`, or with no `ORDER BY`, answers 400 for `offset > 0` instead of
ignoring the offset or paging an unordered result. The statement shape is
read with the same lexer as the `LIMIT` scan, so keywords inside strings,
comments, backtick identifiers, or property names (`n.order`) never count:
the `ORDER BY` must follow the last `RETURN`, a caller `SKIP`/`OFFSET` after
it answers 400 for `offset > 0` (a second spliced `SKIP` is invalid Cypher),
and `UNION` answers 400 (its `ORDER BY` orders only the last branch). A page
1 of a statement that cannot be offset-paged withholds `next_offset` and
`pagination.next_args`, so a continuation is never advertised that the route
would refuse. A transitive relationship story (`include_transitive`) reads
offset 0 only and likewise advertises no continuation. A find_code rank walk
carries cursor-mode `pagination` with `next_args.rank_cursor`. Dead-code
scan offsets stop at 2499: the candidate scan reads at most
`codeshaping.DeadCodeCandidateScanCeiling` (2500) rows. `quality/inspect`
answers 400 for a negative offset instead of flooring it.

## Failed reads (#7674)

Every code route answers a failed store or graph read with a fixed message
per route step (for example `code search failed to read the graph`,
`relationship story target resolution failed`, `call chain endpoint
resolution failed`, `code-flow read failed`, or `dead-code candidate scan
failed`), never the backend error text. The order at each failure is: the
route's own 503 sentinel check, `tracing.WriteGraphReadError` (reader
fence or graph verdict answers the retryable 503/504 with `Retry-After`), the
route's 400/404/422 answers, then `tracing.WriteServerFailure` with the step's
constant (500, or 499 on a client cancel). `read_failure.go` holds the
helpers and the message constants.

A configuration-state sentinel (index not ready, backend not configured)
answers 503 with the sentinel's own fixed text and no `Retry-After`, even
when the store wraps it with detail. The code-flow routes no longer answer
408 on a client cancel; a cancel answers 499 and a deadline the graph layer
does not classify answers the fixed 500. Call-chain endpoint resolution keeps
its 400 disambiguation answer, which quotes the caller's selector, the
repository id, and each candidate's entity id, path, and start line; a store
or graph failure during that lookup is a 500
(`call_chain_lookup.go`). The Cypher and visualize routes keep their
`internal_error` envelope through `tracing.ServerFailureEnvelope`.
`server_failure*_test.go` covers each route family with a canary fault, a
client cancel, a stale reader, and the wrapped sentinels.

## Verification

```bash
cd go && go build ./internal/query/...
cd go && go vet -gcflags=-e ./internal/query/...
cd go && go test ./internal/query/ ./internal/query/codequery/ -count=1
cd go && go test ./internal/queryplan/ -count=1
cd go && go test ./internal/query/ -run 'QueryplanManifestBindsProduction' -count=1
```
