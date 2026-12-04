# Eshu Agent Rules

Eshu is a self-hosted context graph: Go services (API, MCP server, ingester,
reducer, bootstrap) over Postgres (facts, queue, status) and Neo4j (graph).
The pipeline is `sync -> discover -> parse -> emit facts -> enqueue work ->
reducer -> graph/content projection -> query surface`. Treat it as a
production data platform.

Checks enforce formatting, lint, license headers, file-size caps, doc
structure, attribution, and CI gates. When one fails, fix the cause. Never
bypass it (`--no-verify`, skip tags, or weakened assertions).

Judgment the checks cannot make:

- Read the code path end to end (caller, phase order, data dependencies)
  before you edit a leaf. Fix the root cause, not the symptom.
- A bug fix starts with a regression test that fails before the fix.
- Accuracy first, then performance, then concurrency. Do not hide wrong
  results, swallow errors, add silent fallbacks, or serialize work
  (fewer workers, batch size 1) to mask a race. Make writes idempotent under
  retry and concurrent execution instead.
- Keep errors typed and causes wrapped (`%w`), so retry and dead-letter
  classification downstream still sees them.
- Measure before you claim a performance change. State a cause only with the
  observation behind it. Prove a performance or behavior theory with the
  cheapest shim (a throwaway `EXPLAIN ANALYZE`, `PROFILE`, or microbenchmark)
  before you build on it.
- Runtime changes need operator signals (metrics, spans, or structured logs).
- Every Go package directory in `go/` has three files: `doc.go`, `README.md`,
  and `AGENTS.md`. Read them before you change the package, update them when
  the contract changes, and do not remove scoped `AGENTS.md` files. Give
  every new or touched exported Go type, function, and method a useful doc
  comment. Keep OpenAPI changes in lockstep with `go/internal/query/openapi/`
  and handler tests. Lint with `cd go && golangci-lint run ./...`.
- If source and docs cannot settle a question, escalate it to an arbiter model
  with the raw observations and act on its verdict. Do not stop to ask the owner.
  Get arbiter review before an irreversible act (deploy, deletion, production
  data change), then name the act in your report.
- End a turn only when the job is verified complete, when a live watcher will
  wake you (`BLOCKED: <reason> WATCH=<pid>`), or when the owner orders a stop.
  Mark anything you did not check NOT_CHECKED.
- Work in a git worktree, one per plan. Never `git stash`: all worktrees
  share one stash stack.
- Before a PR or issue title or body, load the `publish` skill and run its
  shape check. Before you push, run the `code-review` skill on the final diff.
  Run `make pre-push` once per PR, on the push that opens it.
- Detailed contracts live in `docs/internal/agent-guide.md`.
