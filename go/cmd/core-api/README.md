# core-api

## Purpose

`eshu-core-api` is the headless core lifecycle and commit-intake binary. It
runs admin bootstrap seeding, optional declarative identity-provider
reconciliation, background OIDC session refresh, the optional `:8089`
`CommitClaimFacts` intake listener, and minimal `:8080` probe/metrics
endpoints (`GET /health`, `GET /readyz`, `/metrics`). All HTTP query, auth,
ask, CLI-support, and service-intelligence routes are served by the `eshu-api`
satellite.

## Ownership boundary

This binary owns flags, bounded Postgres and telemetry wiring, identity
bootstrap seeding (`seed.go`, `seed_audit.go`, `declarative.go`), background
OIDC session refresh, the `:8089` claim-fenced commit listener
(`commit_listener.go`), and the minimal `:8080` probe/metrics mux
(`probe_mux.go`). It never opens a Neo4j read driver, never mounts
`query.NewCoreServeMux`, and never serves `/api/*` HTTP routes.

## Entry points

- `main` and `run` in `go/cmd/core-api/main.go`
- `eshu-core-api --version` prints the build-time version and exits before
  opening backends
- `eshu-core-api --addr host:port` (default `:8080`)

## Configuration

All operator input arrives through the environment (flags carry only the
listen address):

- Postgres: `ESHU_FACT_STORE_DSN` / `ESHU_CONTENT_STORE_DSN` /
  `ESHU_POSTGRES_DSN` via `runtime.OpenBoundedPostgres` (wraps the pgx
  connector with `boundederr.NewConnector` so driver errors recorded onto OTel
  spans and HTTP responses carry only fixed per-class strings while preserving
  `errors.Is`/`errors.As`, #12064)
- `ESHU_AUTH_SECRET_ENC_KEY(_FILE)` (DEK; required in `generated` bootstrap
  mode when no local identity exists and `ESHU_ADMIN_USERNAME`/`PASSWORD` are
  unset, and when `ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE` enables a provider
  with secret fields; malformed DEK fails startup)
- Setup and declarative providers: `ESHU_AUTH_BOOTSTRAP_MODE`,
  `ESHU_ADMIN_USERNAME`, `ESHU_ADMIN_PASSWORD(_FILE)`,
  `ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE`
- OIDC session refresh: `ESHU_AUTH_OIDC_SESSION_REFRESH_*`
- Graceful shutdown timeout: `ESHU_API_SHUTDOWN_TIMEOUT` (default `30s`)
- Commit listener (dark unless `ESHU_COMMIT_LISTEN` is set to an empty-host
  or literal-IP `host:port`, e.g. `0.0.0.0:8089`; hostnames are refused):
  `ESHU_COMMIT_MANIFEST_PATH`, `ESHU_COMMIT_CLAIM_PLANE_URL` (bare
  http/https base URL), `ESHU_COMMIT_SOURCE_SYSTEM`,
  `ESHU_COMMIT_SCOPE_KIND` (presence-checked only; an unlisted spelling
  passes startup and mismatches are refused per-request by admission),
  `ESHU_COMMIT_INSTANCE_ID` (all required when the listener is set), and
  optional `ESHU_COMMIT_GRANTS_PATH`. Serves
  `POST /workflow.v1/CommitClaimFacts` through the claim-plane fence
  (issue #11064).

## Probes

- `GET /health` — shallow process check (`{"status":"ok"}`), public.
- `GET /readyz` — Postgres-gated: 200 when Postgres answers `PingContext`,
  else permanent 503 with no `Retry-After`, public.
- `/metrics` — Prometheus scrape endpoint when telemetry exposes one; all
  other paths on `--addr` return `404 Not Found`.

## Rollback plan: commit listener (issue #11064)

- To take the listener out of service, revert the IaC core pin to the
  last-known-good running pin through the normal pin PR and ArgoCD sync;
  unsetting `ESHU_COMMIT_LISTEN` keeps the lane dark by default.
- No state to migrate: the listener is stateless intake, and the claim
  plane requeues through `FailClaimRetryable` within the claim attempt
  budget while the endpoint is down (budget-exhausted or
  terminal-classified failures still go `FailClaimTerminal`).

## Telemetry

The binary reuses the shared `eshu_dp_*` instruments
(`telemetry.NewInstruments`) and process logger, emits the startup event
`runtime.server.listening` (with `addr`) and `runtime.commit_listener.listening`
(with `addr`) when the commit listener is enabled, records
`eshu_dp_auth_bootstrap_seed_total`,
`eshu_dp_auth_bootstrap_credential_generated_total`,
`eshu_dp_auth_secret_seal_total`, and `eshu_dp_shutdown_duration_seconds`, and
serves Prometheus metrics on `/metrics`.
