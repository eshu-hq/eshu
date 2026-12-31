# Postgres Repository Freshness (`go/internal/storage/postgres/freshness`)

## Purpose

`freshness` owns the PostgreSQL stores that back single-repository freshness
verdicts, batched page selection annotation, batch repository active-generation
resolution, and per-repository repo-dependency acceptance-unit fencing.

## Contracts

See `doc.go` for exported Go contracts (`RepositoryFreshnessStore`,
`NewRepositoryFreshnessStore`, `NewInstrumentedRepositoryFreshnessStore`,
`RepositoryResolveQuery`, `PageSelectionStore`, `NewPageSelectionStore`,
`RepoScopeResolver`, `ResolveRepoActiveGenerationsQuery`,
`RepoDependencyAcceptanceUnitGate`, and `NewRepoDependencyAcceptanceUnitGate`).

- `RepositoryFreshnessStore.ReadRepositoryFreshness` reads retirement tombstone
  state first so purged repositories still report `retiring` or `retired`,
  returns `Resolved=false` with a nil error when no scope matches, and fails
  closed on any sub-query error.
- `RepositoryResolveQuery` and `ResolveRepoActiveGenerationsQuery` bound scope
  lookups via canonical prefixed `ingestion_scopes_pkey` lookup plus a
  planner-estimable non-prefixed fallback arm and a single-row `JOIN LATERAL`
  latest-generation lookup.
- `RepoDependencyAcceptanceUnitGate.WithAcceptanceUnit` acquires the
  per-repository exclusive advisory lock and re-validates lease expiry against
  wall-clock `clock_timestamp()` before invoking the callback.

## Dependencies

- Storage leaves: `go/internal/storage/postgres/db`,
  `go/internal/storage/postgres/intents`, `go/internal/storage/postgres/lock`,
  `go/internal/storage/postgres/membership`.
- Domain/contracts: `go/internal/contract/intent`,
  `go/internal/contract/reducer`, `go/internal/scope`,
  `go/internal/scope/selection`, `go/internal/status`,
  `go/internal/telemetry`.
- Never imports the parent `go/internal/storage/postgres` package.

## Telemetry

- `RepositoryFreshnessStore` records
  `eshu_dp_repository_freshness_query_duration_seconds` and
  `eshu_dp_repository_freshness_query_errors_total` when constructed via
  `NewInstrumentedRepositoryFreshnessStore` (nil-safe when uninstrumented).
- `PageSelectionStore`, `RepoScopeResolver`, and
  `RepoDependencyAcceptanceUnitGate` emit no dedicated metrics of their own.

## Testing

- Hermetic unit tests verify freshness composite reads, telemetry recording,
  selection aggregation, case-folded webhook matching, SQL shape and scope-kind
  denylist invariants, batched page selection, acceptance-unit fencing, and
  scope resolution.
- Live PostgreSQL tests verify real-DB freshness semantics, selection
  integration, no-JIT resolve plans, and lease-expiry contention under lock
  wait against isolated schemas.
