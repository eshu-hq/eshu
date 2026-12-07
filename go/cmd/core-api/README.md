# core-api

## Purpose

`eshu-core-api` is the Wave-6 core serving binary (step-3 gating ruling
D1). It serves the full forwarded query surface from Postgres and the
pinned Neo4j backend directly, so the satellite can point `--core-base-url`
at it. No IaC YAML may reference a core Service until this binary lands
(ruling D4).

## Ownership boundary

This binary owns flags, store wiring, and `ListenAndServe` only. Route
registration, the auth middleware chain, and secret-free handler wiring live
in `go/internal/query/serve.go` (`NewCoreServeMux`); the secret-sealed auth
adapters and the auth wiring builder live in `go/internal/core/auth` because
`go/internal/query` must never import secretcrypto
(`TestNoQueryFileImportsSecretcrypto`); `serve` calls `auth.BuildWiring`
and `auth.BuildScopedTokenChain`. The first-admin seed, CLI, ask, metrics,
and middleware stay here. The served
method set is frozen in
`go/internal/query/testdata/core_served_methods_frozen.txt` with a
three-leg test (`core_served_methods_test.go`).

## Entry points

- `main` and `run` in `go/cmd/core-api/main.go`
- `eshu-core-api --version` prints the build-time version and exits before
  opening backends
- `eshu-core-api --addr host:port` (default `:8080`)

## Configuration

All operator input arrives through the environment (flags carry only the
listen address):

- `ESHU_CORE_API_HTTP_DISABLED` (opt-in; exact value `1` disables the `:8080`
  API HTTP surface, skips Neo4j and `query.NewCoreServeMux`, and serves only
  `GET /health`, `GET /readyz` via Postgres ping, and `GET /metrics` on
  `:8080` while keeping admin bootstrap seeding, OIDC session refresh, and
  the `:8089` commit listener running; any other value keeps the full API
  HTTP mux unchanged)
- `ESHU_QUERY_PROFILE` (default `production`; unused when `ESHU_CORE_API_HTTP_DISABLED=1`)
- `ESHU_GRAPH_BACKEND` (must be `neo4j` unless `ESHU_CORE_API_HTTP_DISABLED=1`; anything else fails startup)
- Postgres: `ESHU_FACT_STORE_DSN` / `ESHU_CONTENT_STORE_DSN` /
  `ESHU_POSTGRES_DSN` via `runtime.OpenBoundedPostgres` (wraps the pgx
  connector with `boundederr.NewConnector` so driver errors recorded onto OTel
  spans and HTTP responses carry only fixed per-class strings while preserving
  `errors.Is`/`errors.As`, #12064)
- Neo4j: `ESHU_NEO4J_URI` / `NEO4J_URI`, username, password, database via
  `runtime.OpenNeo4jDriver`
- `ESHU_API_KEY` (shared key; headerless reads stay open only when no auth
  source is configured)
- Auth: `ESHU_SCOPED_TOKENS_FILE`, the OIDC resource URI, OIDC/GitHub
  config files, and the SAML providers JSON, all read inside
  `go/internal/core/auth` through the injected getenv
- `ESHU_AUTH_SECRET_ENC_KEY(_FILE)` (DEK; unset starts every mode with a
  nil keyring — provider-config secret writes, TOTP enrollment, TOTP login
  verification and TOTP re-proof on password rotation,
  setup-credential verification, and DB-backed
  OIDC/GitHub/SAML provider login (env-file providers are unaffected) fail
  closed at request time —
  while a malformed DEK fails startup with `configure provider secret
  keyring` in every mode, never silently unencrypted; `generated` mode with
  no existing identity and no ESHU_ADMIN_USERNAME/PASSWORD still requires
  a DEK at seed time so the generated credential
  stays retrievable)
- Setup: `ESHU_AUTH_BOOTSTRAP_MODE`, `ESHU_ADMIN_USERNAME`,
  `ESHU_ADMIN_PASSWORD(_FILE)`
- Commit listener (dark unless `ESHU_COMMIT_LISTEN` is set to an empty-host
  or literal-IP `host:port`, e.g. `0.0.0.0:8089`; hostnames are refused):
  `ESHU_COMMIT_MANIFEST_PATH`, `ESHU_COMMIT_CLAIM_PLANE_URL` (bare
  http/https base URL), `ESHU_COMMIT_SOURCE_SYSTEM`,
  `ESHU_COMMIT_SCOPE_KIND` (presence-checked only; an unlisted spelling
  passes startup and mismatches are refused per-request by admission),
  `ESHU_COMMIT_INSTANCE_ID` (all required when
  the listener is set), and optional `ESHU_COMMIT_GRANTS_PATH`. Serves
  `POST /workflow.v1/CommitClaimFacts` through the claim-plane fence, so
  the satellite proxy finally has a live receiving end (issue #11064).

- Differential capture (gate tooling, off by default):
  `ESHU_DIFFERENTIAL_CAPTURE=1` plus `ESHU_DIFFERENTIAL_CAPTURE_DIR`
  records every graph read, including statement text and parameter values,
  as `api-neo4j-<pid>.jsonl`; the flag without a directory fails startup. See `go/internal/graph/capture/README.md`.

## Probes

- `GET /health` — shallow process check (`{"status":"ok"}`), public.
- `GET /readyz` — backend-gated: 200 only when both Postgres and Neo4j
  answer (or when Postgres answers if `ESHU_CORE_API_HTTP_DISABLED=1`), else
  the permanent 503 with no `Retry-After`, public.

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
(`telemetry.NewInstruments`) and process logger, and emits the startup event
`runtime.commit_listener.listening` (with `addr`) when the commit listener
is enabled. The Prometheus handler serves on `/metrics` (public, behind the
same auth chain in full mode, or directly on the minimal probe/metrics mux when
`ESHU_CORE_API_HTTP_DISABLED=1`).
