# localgraphquery

## Purpose

Transport-free query library providing token-frugal coding-agent code-graph
queries (`detect_changes`, `get_repo_map`, symbol/caller/callee/call-chain,
dead-code, and index-status reads) backed by `go/internal/storage/localgraph`.

## Ownership boundary

Owns request/response contracts, git-diff hunk attribution, bounded blast-radius
assembly, compact repo-map budgeting (`<= 6,000` bytes), truth-label assignment,
and committed JSON Schema goldens. Owns no HTTP listener, no `http.Handler`, and
no MCP wire transport.

## Dependencies

Standard library, `go/internal/storage/localgraph`, and `go/internal/apicontract`.
Must remain `CGO_ENABLED=0` pure Go.

## Telemetry

Tracks per-tool query latency and budget-cut counters; emits structured `slog`
records when configured.

## Gotchas / invariants

- Never emits `truth.backend`; reports `"store": "sqlite"` in payload metadata.
- Never emits `truth.basis = "authoritative_graph"`.
- `find_dead_code` never exceeds `truth.level = "derived"` and always lists
  static-analysis blind spots in `truth.reason`.

## Related docs

- `docs/internal/design/local-sqlite-code-graph-and-agent-ux.md`
