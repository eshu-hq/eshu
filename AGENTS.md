# Eshu Agent Rules

Eshu is a self-hosted context graph: Go services (API, MCP server, ingester,
reducer, bootstrap) over Postgres (facts, queue, status) and Neo4j (graph).
The pipeline is `sync -> discover -> parse -> emit facts -> enqueue work ->
reducer -> graph/content projection -> query surface`. Treat it as a
production data platform.

Checks enforce formatting, lint, license headers, file-size caps, doc
structure, attribution, and CI gates. When one fails, fix the cause. Never
bypass it (`--no-verify`, skip tags, or weakened assertions).

Go cap is 800 lines; `*_test.go` exempt: never split tests at 500;
group them thematically.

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
- Measure before claiming a performance change; state a cause only with
  its observation.
- Runtime changes need operator signals (metrics, spans, or structured logs).
- Each `go/` package's contract lives in `doc.go` and `README.md`: read
  before changing a package; update when the contract changes.
- Neo4j is the canonical graph backend. NornicDB is not supported for
  deployment.
- The goal authorizes its needed acts. Get arbiter review before any
  other irreversible act (deploy, external mutation, destructive deletion,
  production-data or golden-standard change). Never invent or widen a grant.
- Settle uncertainty from source, docs, or a bounded experiment. Escalate the
  rest to arbiter-eshu and record its verdict; do not stop to ask the owner.
  Stop only when the job is verified complete, at
  `BLOCKED: <reason> WATCH=<pid>`, or on an owner stop. Mark anything you did
  not check NOT_CHECKED.
- If an edit lands outside the intended worktree, stop, report the paths,
  and recover without discarding others' work.
- Run `make verify` after the final edit before handing back or pushing.
- Use `rg` and `rg --files` (never `grep`, `find`, `git stash`, or
  `sleep >=60s`), and locate unknown paths with `rg --files` before opening
  a file.
