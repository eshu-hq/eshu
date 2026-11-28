# AGENTS — internal/core/auth

Scoped rules for the shared auth wiring. Load `golang-engineering`.

## Read first

1. `doc.go` — package contract and exported surface.
2. `wiring.go` — `Deps` and `BuildWiring`, the one auth-family builder.
3. `scoped_token.go` — `BuildScopedTokenChain` and how enforcement is derived.
4. `keyring.go` — the only place the provider-config keyring is resolved.
5. `cmd/core-api/main.go` — the caller whose behavior must stay identical.

## Invariants

- **One implementation.** `cmd/core-api` and `go/coreserve` both reach this
  package. Never copy an adapter into either; change it here.
- **Never under `internal/query`.** `TestNoQueryFileImportsSecretcrypto`
  walks all of `go/internal/query/**`; the builder and adapters must stay
  here.
- **No secretcrypto type in an exported signature.** The keyring is resolved
  inside `BuildWiring` from `Deps.Getenv` and never returned or stored in a
  `Deps` field.
- **Fail closed.** A nil database still builds every handler and never
  panics; the DB-backed routes refuse at request time (session and
  local-login routes answer 503, setup routes answer 500, as on main). An
  unset or malformed DEK, or a misconfigured registry or OIDC bearer source,
  is a startup error, never a silent downgrade.
- **No core-api behavior change.** `isKeyNotConfigured` keeps main's string
  check on purpose, so an unset DEK fails `BuildWiring` exactly as it fails
  core-api startup on main. Change it only under its follow-up issue, and
  flip the legacy-behavior test in helpers_test.go with it.
- **No startup writes.** The first-admin seed stays in `cmd/core-api`.
  `NewOIDCSessionRefreshWorker` is for `cmd/core-api` only and must not be
  re-exported by `go/coreserve`.
- **Env reads go through the injected `Getenv`.** Do not call `os.Getenv`.
- **Pure relocation.** Do not add metrics, spans, or env variables here
  without a telemetry review.

## Common changes and how to scope them

- **Add an auth-family handler** → build it in `BuildWiring`, add the field
  to `query.CoreAuthWiring`, mount it in `mountCoreAuthHandlers`.
- **Change a store adapter** → edit the `adapters_*.go` file here; `core-api`
  and `coreserve` pick it up together after the next module re-pin.

## Failure modes and how to debug

- Symptom: `configure provider secret keyring: ...` at startup. Cause: the
  DEK is unset or malformed (the variables are documented in
  `internal/secretcrypto`). Fix: set a valid DEK.
- Symptom: DB-backed auth routes answer 503 (setup routes 500). Cause: nil
  `Deps.DB`.

## What NOT to change without an ADR

- The secret boundary (adapters out of `internal/query`).
- Exporting the seed or the refresh worker through `go/coreserve`.
