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

- Never imports `net` or `net/http` (enforced by `no_http_test.go`).
- Never emits `truth.backend`; reports `"store": "sqlite"` in payload metadata.
- Never emits `truth.basis = "authoritative_graph"`.
- `find_symbol` emits `truth.level = "exact"` only when `WithGoASTExactProven(true)`,
  all returned rows are `go_ast`, and freshness is `fresh`.
- `find_dead_code` never exceeds `truth.level = "derived"` and always lists
  static-analysis blind spots (`reflection, interface satisfaction, exported API,
  build tags, generated code`) in `truth.reason`.
- `find_function_call_chain` explicitly rejects unsupported hosted arguments
  (`cross_repo: true`, `start_repo_id`, `end_repo_id`) with `invalid_argument`.
- `get_repo_map` enforces a hard `<= 6,000` byte marshaled envelope cap and
  records `truth.omissions` whenever hubs or clusters are trimmed.

## Related docs

- `docs/internal/design/local-sqlite-code-graph-and-agent-ux.md`
