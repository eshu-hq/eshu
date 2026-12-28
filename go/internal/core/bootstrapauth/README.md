# Core Bootstrap Auth

## Purpose

Owns the minimal headless authentication bootstrap and OIDC active-session
revocation refresh helpers consumed by `go/cmd/core-api`.

## Ownership boundary

Owns `ESHU_AUTH_BOOTSTRAP_MODE` parsing, governance audit appender wiring for
bootstrap seeding, SHA-256 identity hashing, and the bounded OIDC
active-session revocation refresher (`Refresher` and
`OIDCSessionRefreshWorker`). Does not own HTTP login routes, OIDC/SAML/GitHub
login flows, scoped tokens, or browser-session middleware; those live in
`eshu-api`.

## Exported surface

- `LoadBootstrapMode`, `BootstrapModeGenerated`, `BootstrapModeSSOOnly`, `BootstrapModeDisabled`, `BootstrapModeEnv` — bootstrap-mode configuration enum and parser
- `EnvOrEmpty`, `InstrumentedDB` — trimmed env lookup and OTEL-instrumented Postgres exec/queryer wrapper
- `GovernanceAuditAppender`, `GovernanceAuditStore`, `IdentityHash` — bootstrap governance audit append seam and identity hash helper
- `Refresher`, `NewRefresher`, `OIDCSessionRefreshWorker`, `NewOIDCSessionRefreshWorker` — bounded OIDC active-session revocation refresher and worker

See `doc.go` for the full godoc contract.

## Dependencies

- `github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit` — governance audit event types
- `go/internal/storage/postgres` — Postgres browser-session and OIDC login stores
- `go/internal/storage/postgres/db` — `ExecQueryer` interface
- `go/internal/storage/postgres/governance/audit` — Postgres governance audit store
- `go/internal/telemetry` — OTEL meter/tracer instruments and event attributes

## Telemetry

- Metrics: `eshu_auth_oidc_session_refresh_{passes,scanned,revoked,extended,provider_unavailable}_total` — recorded per bounded refresh pass
- Spans: DB operations wrapped via `InstrumentedDB`
- Logs: `auth.oidc.session_refresh.failed` and `auth.oidc.session_refresh.completed`

## Gotchas / invariants

- `Refresher` fails closed on disabled subjects, empty stored group hashes, lost grant mappings, or policy revision drift, and never eagerly revokes on provider/storage errors.
- `LoadBootstrapMode` defaults blank input to `generated` and fails closed on any unrecognized value.

## Related docs

- `docs/public/architecture.md`
