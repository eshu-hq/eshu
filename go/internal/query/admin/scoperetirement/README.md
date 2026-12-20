# Admin Standalone Scope Retirement

Serves `POST /api/v0/admin/scope-retirements` and
`GET /api/v0/admin/scope-retirements/{id}` for operator-driven retirement of
orphaned non-repository standalone collector scopes (#12770).

## Ownership

- Validates strict JSON bodies (`querycontract.ReadJSON`), scope count bounds
  (1..25), exact `confirm_scope_ids` set match when `dry_run=false`, and
  admin/all-scopes authorization.
- Serves read-only dry-run previews (`dry_run=true`, default) combining
  Postgres row counts with optional read-only Neo4j counts via `GraphQuery`.
- Runs transactional mark-and-fence via `Store.FenceScopes` when
  `dry_run=false` and returns `202 Accepted`; never writes to Neo4j.
- Serves read-only progress readback (including `attempt_count` and
  `last_error_class`) at `GET /api/v0/admin/scope-retirements/{id}`.

## Dependencies

- `go/internal/storage/postgres`: `ScopeRetirementStore` contract and refusal
  sentinels.
- `go/internal/storage/cypher`: read-only `PreviewStandaloneScopeGraph`.
- `go/internal/query/admin`, `go/internal/query/admin/audit`,
  `go/internal/governanceaudit`, `go/internal/query/auth`,
  `go/internal/query/querycontract`, `go/internal/query/tracing`.

## Telemetry

Records governance audit events (`EventTypeAdminRetirementAction`,
`ScopeClassCollectorKind`) with hash-only scope, reason, idempotency key, and
actor identifiers. Server failures record errors on request spans and return
fixed client-facing messages.

## Operational Context

Mounted unguarded via `Mount(mux)` behind core's auth middleware, or guarded
via `MountScopeRetirements(mux)` (`admin.RequireSharedPrincipal`) for isolated
mutation mounts. Never call both on the same mux.
