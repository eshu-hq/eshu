# Searchhybrid

## Purpose

`searchhybrid` is a pure-Go hybrid retrieval backend over the curated design-430
search-document lane. It indexes `searchdocs.Document` records and serves bounded
keyword (BM25), semantic (vector), and hybrid (Reciprocal Rank Fusion of BM25 and
vector) retrieval through the `searchretrieval.Backend` port, with no hosted API
dependency inside this package. It is the issue #2237 retrieval implementation
that the design-430 benchmark (#2235) evaluates against the Postgres baseline
and NornicDB.

## Ownership boundary

This package owns only the in-process index and ranking. It does not own:

- the curated document projection (`internal/searchdocs`),
- the bounded retrieval contract or runner (`internal/searchretrieval`),
- the evidence/scoring contract (`internal/searchbench`),
- the concrete embedding model or provider adapter. The model is supplied
  through the `Embedder` port; the package works with no embedder at all.

## Exported surface

See `doc.go` for the godoc-rendered package contract.

- `Embedder` — the optional embedding port. This package never performs hosted
  calls; governed adapters live outside this package.
- `Options` — index configuration (document cap, embedder, BM25 `K1`/`B`, RRF `k`).
- `VectorRetrievalMode` — semantic retrieval selection (`Auto`, `Exact`, or
  `Approximate`) while keeping exact cosine as the correctness baseline.
- `Index` / `NewIndex` — a bounded in-memory index with `Size`, `Overflow`, and
  `HasEmbedder` accessors.
- `Backend` — implements `searchretrieval.Backend` for keyword, semantic, and
  hybrid retrieval. `Backend.RankAll` ranks every in-scope indexed document in
  hybrid mode for request-local re-rankers (`find_code`, content search) whose
  page can exceed the public retrieval limit of 100; it is bounded by the
  index's `MaxDocuments` cap instead (#7746).
- `DocumentText` / `DocumentContentHash` — shared searchable-text and hash
  helpers for persisted vector builders.
- `DocumentTerms` / `QueryTerms` / `MaxBodyTerms` — shared symmetric lexical
  tokenizers used by the persisted Postgres index writer, persisted reader, and
  in-memory BM25 index so all BM25 lanes filter the same code+prose stopwords.
  `DocumentTerms` keeps every non-stopword identity/symbol term from `Title`,
  `Path`, and `Labels` uncapped and deterministically bounds `ContextText`-only
  body terms to `MaxBodyTerms` (`128`, ordered by frequency DESC, non-numeric
  before pure-digit, term ASC) (#11944).
- `TermKey` — bounded deterministic term identity for persisted BM25 lookup
  keys.

## Retrieval modes

- **keyword** — BM25 over the combined title, context text, path, and labels,
  served from an inverted index (term → postings) so a query visits only the
  documents that contain its terms, not the whole corpus. Documents with no
  lexical overlap (BM25 score `0`) are excluded.
- **semantic** — cosine similarity over local embedding vectors through the
  index-owned vector retriever. Requires an embedder; without one the mode
  returns an error. Exact cosine scans every valid in-scope vector and is the
  deterministic zero-value correctness baseline. Approximate retrieval runs
  when selected explicitly, or under `VectorRetrievalAuto` once the index holds
  256 or more documents.
- **hybrid** — Reciprocal Rank Fusion of the BM25 and vector rankings. Without an
  embedder it degenerates to the BM25 ranking and reports `search_method=bm25`.

Each backend resolves the smallest request scope first, ranks only in-scope
documents, and returns up to `limit+1` candidates so the runner can detect and
report truncation. Ordering is deterministic for fixed inputs: ties break by
document id, matching the runner's normalization. BM25 sums each document's
per-term contributions in sorted term order, never Go map-iteration order, so
score bits are identical on every request served by one binary (#7746).
`RankAll` shares the same
ranking core with a fusion pool of the whole index and returns every ranked
in-scope document, not `limit+1`.

## Results across architectures

Results are deterministic per binary, which means per process and per
architecture. They are not guaranteed equal across architectures. Go may fuse a
multiply and add into one FMA instruction on arm64 but not on amd64 at the
default `GOAMD64=v1`, so these sites can round differently between an arm64
and an amd64 replica (fused sites found with `go build -gcflags=-S` on arm64):

- **BM25** (`termContribution` denominator): a score can differ by a few ulp
  (4 observed), and two scores that close can tie-break differently.
- **Cosine** (`cosineSimilarity`): with the shipped hash embedder every vector
  component is an integer, so products and sums are exact and the score is the
  same on both. With provider or precomputed float vectors it can differ by a
  few ulp.
- **Approximate vector retrieval** (`angularVectorSignature`): the projection
  `dot` is inexact even for hash-embedder vectors, and its sign sets a bucket
  bit. A projection near zero can flip a bit, so approximate retrieval
  (`VectorRetrievalApproximate`, or `VectorRetrievalAuto` at 256 or more
  documents) can select a different candidate set, not only different scores.
  The request-local `find_code` and content re-rankers stay below 256 documents
  and use exact cosine.

The hash embedder (`sign * count`, with `sign` = ±1) and the projection weights
(`unit*2 - 1`) are fused on arm64 too, but their products are exact, so fusion
does not change them.

## Bounded memory and overflow

`Options.MaxDocuments` caps the indexed document count. When the corpus exceeds
the cap, documents are ordered by id and the surplus is dropped and counted by
`Index.Overflow`. The backend signals an overflowed (incomplete) corpus on every
candidate with `Metadata["index_overflow"]="true"` and a
`searchbench.FailureClassTruncation` failure class. Per-ranker fusion pools are
also bounded relative to the requested limit.

## Embedding cache

When an embedder is configured, each document is embedded once and cached by the
SHA-256 of its searchable text, so identical or unchanged documents are not
re-embedded. `DocumentText` converts invalid UTF-8 bytes to the same Unicode
replacement characters used by JSON persistence before hashing or embedding.
The hash therefore stays stable when a projected document is written to
Postgres and read back.

## Vector retrieval

`VectorRetrievalExact`, and `VectorRetrievalAuto` below 256 indexed documents,
score every finite, non-zero, same-dimension vector in the resolved request
scope. `VectorRetrievalAuto` switches to the approximate retriever at 256 or
more documents. Vectors that are empty,
zero, dimension-mismatched, or non-finite are skipped before ranking, and query
vectors with the same malformed states produce an empty vector result set.

`VectorRetrievalApproximate` is a pure-Go deterministic angular-LSH candidate
index. It hashes valid document vectors through multiple deterministic
hyperplane tables, probes the exact query signature plus one-bit neighbor
signatures, filters candidates by request scope, then computes exact cosine over
only those candidates. If the scoped ANN candidate set is empty, it falls back
to the exact retriever so semantic mode degrades to the correctness baseline
rather than returning a false empty result. Final ordering still uses
`rankByScore`, so ties break by document id.

## Telemetry

None directly. This is a retrieval backend behind `searchretrieval.Runner`, whose
`Observation` captures mode, scope anchor, duration, candidate and result counts,
truncation, timeout, candidate truth-level counts, and failure classes. The
public semantic-search route adds a route-level `query.semantic_search` span; a
future hosted semantic backend must still bridge retrieval observations to the
design-430 operator metrics without high-cardinality labels.

## Gotchas / invariants

- Search rank and score are derived retrieval evidence; this package never writes
  the canonical graph or promotes a score to canonical truth.
- Searchable text must be valid UTF-8 before it crosses the persistence and
  embedding boundary. Use `DocumentText` and `DocumentContentHash`; do not
  rebuild that normalization in a caller.
- `Embedder` implementations must be deterministic for fixed input; this package
  never calls hosted services directly.
- Semantic mode requires an embedder; hybrid without one is BM25-only.
- Approximate vector retrieval is a local ANN candidate-pruning optimization,
  not canonical truth and not a hosted provider or external vector-store lane.
- The in-process index is read-only after construction; rebuild to reflect new
  documents. The public semantic-search route uses the persisted Postgres index
  instead of this request-local structure.

## Related docs

- `docs/internal/design/430-nornicdb-graph-search-split.md`
- `docs/public/reference/search-retrieval-contract.md`
- `docs/public/reference/search-document-projection.md`
- `docs/public/reference/search-benchmark-evidence.md`
