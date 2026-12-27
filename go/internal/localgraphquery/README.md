# localgraphquery

## Purpose

Transport-free query library providing token-frugal coding-agent code-graph
queries (`detect_changes`, `get_repo_map`, `find_symbol`, `get_callers`,
`get_callees`, `find_function_call_chain`, `find_dead_code`, `get_index_status`)
backed by `go/internal/storage/localgraph.Reader`.

## Ownership boundary

Owns request/response contracts, strict argument validation, universal dot-path
`fields` projection, git-diff hunk attribution (`gitdiff.go`), bounded
blast-radius assembly (`detect_changes.go`), compact repo-map budgeting
(`<= 6,000` bytes in `repo_map.go`), truth-label assignment (`truth.go`), and
committed JSON Schema goldens (`testdata/detect_changes.schema.json`,
`testdata/get_repo_map.schema.json`). Owns no HTTP listener, no `http.Handler`,
and no MCP wire transport.

## Exported surface

- `NewService(reader localgraph.Reader, opts ...Option) *Service`
- `(*Service).Execute(ctx, toolName, args) (apicontract.ResponseEnvelope, error)`
- Typed methods: `DetectChanges`, `GetRepoMap`, `FindSymbol`, `GetCallers`,
  `GetCallees`, `FindFunctionCallChain`, `FindDeadCode`, `GetIndexStatus`
- `(*Service).MetricsSnapshot() MetricsSnapshot`
- `ParseUnifiedDiff`, `ParsePorcelainUntracked`, `GitCommandRunner`

Validation, unknown-tool, not-found, and ambiguity outcomes return a canonical
`apicontract.ResponseEnvelope` with `Error != nil` and a nil Go error.
Infrastructure, storage (`ErrStoreBusy`, `ErrNotIndexed`), git, and context
errors populate `ResponseEnvelope.Error` and return the `%w`-wrapped error.

## Dependencies

Standard library (excluding `net` and `net/http`),
`go/internal/storage/localgraph`, and `go/internal/apicontract`.
Enforced `CGO_ENABLED=0` pure Go with `no_http_test.go`.

## Telemetry

Tracks concurrency-safe per-tool call counts, error counts, total duration (ms),
and budget cuts via `MetricsSnapshot()`; emits structured `slog` records when a
logger is configured via `WithLogger`.

## Gotchas / invariants

- Never imports `net` or `net/http` (enforced by `no_http_test.go`), and never
  directly imports `tree-sitter` or `go/internal/parser`.
- Never emits `truth.backend`; reports `"store": "sqlite"` in payload metadata.
- Never emits `truth.basis = "authoritative_graph"`.
- Extractor truth semantics:
  - `go_ast`-only or `tree_sitter`-only (or mixed `go_ast` + `tree_sitter`)
    rows emit `truth.basis = "semantic_facts"`; mixed semantic + `lexical` rows
    emit `truth.basis = "hybrid"`; `lexical`-only rows emit
    `truth.basis = "content_index"`.
  - `find_symbol` emits `truth.level = "exact"` only when
    `WithGoASTExactProven(true)`, all effective evidence is strictly `go_ast`
    (never `tree_sitter` or mixed `go_ast` + `tree_sitter`), and freshness is
    `fresh`.
  - `truth.reason` reflects the exact extractor evidence (`pure-Go go/ast`,
    `tree-sitter AST`, `lexical extractor`, or their explicit combination) and
    never attributes `tree_sitter` rows to `pure-Go go/ast`.
- `find_dead_code` never exceeds `truth.level = "derived"` and always lists
  static-analysis blind spots (`reflection, interface satisfaction, exported API,
  build tags, generated code`) in `truth.reason`.
- `find_function_call_chain` explicitly rejects unsupported hosted arguments
  (`cross_repo: true`, `start_repo_id`, `end_repo_id`) with `invalid_argument`.
- `get_repo_map` enforces a hard `<= 6,000` byte marshaled envelope cap and
  records `truth.omissions` whenever hubs or clusters are trimmed.

## Related docs

- `docs/internal/design/local-sqlite-code-graph-and-agent-ux.md`
