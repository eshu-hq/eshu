# Kubernetes Freshness Package Rules

Scoped contributor rules for `go/internal/coordinator/kubernetes/freshness/`.
Root `AGENTS.md` rules remain in effect and take precedence.

## Invariants

- Keep this package pure standard library Go. Do not import `storage/postgres`,
  `collector/`, Kubernetes client libraries, or external satellite packages.
- Treat `ResourceVersion` as an opaque string token (`<= 128` bytes, no CR/LF/NUL).
  Never order or compare `ResourceVersion` values lexicographically or numerically.
- Never return a truncated partial `Events` slice when a fail-safe condition fires:
  every relist fallback MUST return `RequiresFullRelist: true`,
  `Mode: ReconciliationModeFullRelist`, `Events: nil`, and an empty
  `LatestResourceVersion`.
- Keep `ScopeCursorSnapshot` bounds strictly aligned with the
  `collector_scope_cursors` DDL and `extensionhost` wire validation bounds
  documented in `docs/internal/design/generic-collector-cursors-and-delta-infra.md`.
- Preserve deterministic output ordering in `CoalesceWatchDeltas` without relying
  on Go map iteration order.
