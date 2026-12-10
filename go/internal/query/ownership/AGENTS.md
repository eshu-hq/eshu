# ownership query package contributor guide

Scope: `go/internal/query/ownership/`. Inherits root `AGENTS.md`.

## Invariants

- Never add files to parent `go/internal/query/` (dirgate file-count cap).
- Keep filename stutter out of this directory (never prefix files with
  `ownership_`).
- Enforce `access.AllowsRepositoryID` in Go BEFORE ambiguity evaluation and
  BEFORE CODEOWNERS or service-catalog hydration. Never populate `resource`,
  `repository_id`, or `repo_slug` when a scoped caller has zero granted owners.
- Keep `<= 5` batched backend queries per 100-item batch (no N+1 per-item loops)
  and anchor every Cypher branch on schema-backed indexes/constraints.
- Always map graph read failures with `tracing.WriteGraphReadError`, never
  `querycontract.WriteGraphReadError`.
- Never reuse an `UNWIND` variable name as a `RETURN` alias.
