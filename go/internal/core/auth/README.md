# core/auth

## Purpose

Holds the single implementation of the auth-family wiring shared by
`cmd/core-api` and the `go/coreserve` module (`eshu-hq/eshu#11709`). It was
extracted from `cmd/core-api` so a second binary (`eshu-hq/eshu-api`) can
mount the same authenticated routes without forking handlers.

## Ownership boundary

Owns the Postgres-backed auth adapters, the provider-config keyring
resolution, and the builders that turn them into a `query.CoreAuthWiring` and
a scoped-token resolver chain. It does not own routes, the auth middleware
chain, or handler logic (`internal/query`), and it does not own the first-admin
seed or any startup write (`cmd/core-api`).

It lives outside `internal/query` because
`TestNoQueryFileImportsSecretcrypto` forbids any query file from importing
`internal/secretcrypto`.

## Exported surface

- `Deps`, `BuildWiring(Deps) (*query.CoreAuthWiring, error)` — builds every
  auth-family handler. The keyring is resolved from `Deps.Getenv`; no
  secretcrypto type appears in a signature. `Deps.ProbeHTTPClient` is the
  host-supplied HTTP client used only for provider connection-test probes
  (OIDC discovery/JWKS, SAML `metadata_url`, GitHub API root); login
  connectors never use it. `Deps.LoginHTTPClient` is the separate
  host-supplied client used only for OIDC and GitHub login egress
  (discovery, JWKS, token exchange, GitHub identity calls); probes never
  use it.
- `ScopedTokenDeps`, `ScopedTokenChain`, `BuildScopedTokenChain(ctx, deps)` —
  scoped-token resolver chain plus the enforcement verdict. Wires
  `WithTelemetry(logger, deps.Instruments)` onto the Postgres identity resolver
  and threads `deps.HTTPClient` into `oidcbearer` when
  `ESHU_AUTH_RESOURCE_URI` is configured (nil `HTTPClient` fails closed; never
  falls back to `http.DefaultClient`).
- The Postgres local-identity adapter also implements
  `local.ExternalIdentityProvisioner` (`adapters_identity_external.go`,
  `eshu-hq/eshu#12783`): `EnsureExternalIdentityUser` maps a GitHub or OIDC
  browser session's `SubjectClass` to a store source, refuses SAML and local
  classes before any write, forwards the session's server-resolved fields, and
  translates the store's `ErrExternalIdentityInactive` and
  `ErrExternalIdentityNoDurableRoles` onto the handler's sentinels with the
  store error kept in the chain.
- `NewBrowserSessionResolver(db, instruments)` — session resolver for the
  auth chain; nil without a database.
- `NewOIDCRateLimiter(getenv, instruments)` — per-process OIDC login rate
  limiter, nil when OIDC is off.
- `LoadBootstrapMode(getenv)` and `BootstrapModeGenerated`,
  `BootstrapModeSSOOnly`, `BootstrapModeDisabled`, `BootstrapModeEnv`.
- `LoadSetupTokenVerifier(getenv)` and `SetupTokenEnv`, `SetupTokenFileEnv` —
  resolves `ESHU_SETUP_TOKEN_FILE` (taking precedence) or `ESHU_SETUP_TOKEN`
  into a constant-time verifier for `SetupHandler.SetupTokenVerifier`, failing
  closed on unreadable or empty inputs.
- `EnvOrEmpty(getenv, key)` and `InstrumentedDB(db, instruments, store)`.
- `NewOIDCSessionRefreshWorker(...)` and `OIDCSessionRefreshWorker` — for
  `cmd/core-api` only; never re-exported by `go/coreserve`.

## Operational behavior

- Nil database: every handler is still built and nothing panics. The
  DB-backed routes fail closed at request time: the session and local-login
  routes answer 503, and the setup routes (`/api/v0/auth/setup-state`,
  `/api/v0/auth/setup/*`) answer 500, the same as `cmd/core-api` on main.
- Unset DEK: `BuildWiring` succeeds in every mode with a nil keyring (eshu#11713) and
  logs `auth.provider_config.keyring_unconfigured`, while `cmd/core-api`'s
  generated-mode seed with no existing identity and no
  ESHU_ADMIN_USERNAME/PASSWORD still requires a DEK at seed time so the
  generated credential stays retrievable.
  Provider-config secret writes, TOTP enrollment, TOTP login verification
  and TOTP re-proof on password rotation, and setup-credential verification
  fail closed at request time until a DEK is configured. A TOTP login
  attempt or TOTP re-proof on password rotation without a DEK fails closed
  as a wrong code (counting toward lockout) and logs one
  `local identity totp verification skipped; totp secret keyring not
  configured` warning per attempt; recovery-code login is unaffected.
  DB-backed OIDC/GitHub/SAML provider login cannot resolve sealed provider
  secrets without the DEK and is disabled (one
  `auth.<family>.db_providers.keyring_unconfigured` warning per wired login
  path); env-file providers are unaffected.

- SAML activation (#12774): `ESHU_AUTH_SAML_ENABLED=true` mounts the SAML
  routes with DB-backed providers only (no `ESHU_SAML_PROVIDERS_JSON`);
  `false` disables SAML even when the JSON is set; an unparsable value fails
  startup; unset keeps the JSON-alone trigger. `ESHU_DEFAULT_TENANT_ID`
  (default `default`) feeds the OIDC and GitHub login services and the
  pre-auth provider list, so an omitted `tenant_id` resolves to that tenant.
- Malformed DEK (bad base64, short key, unreadable or set-but-empty file):
  `BuildWiring` fails with `configure provider secret keyring` in every
  mode. The DEK variables are documented in `internal/secretcrypto`.
- Nil `ProbeHTTPClient`: provider-config test-connection and enable fail
  closed with the existing audited 503
  (`provider_config_connection_tester_unavailable`); every other route is
  unaffected. Core never falls back to `http.DefaultClient` for probes —
  the host client owns timeout, redirect policy, TLS (>= 1.2), and
  dial/SSRF policy, and core uses it exactly as given.
- Nil `LoginHTTPClient`: OIDC and GitHub login are disabled when enabled —
  `BuildWiring` still succeeds, one operator Warn per family names the
  disabled login (`auth.oidc.login_client_missing`,
  `auth.github.login_client_missing`), and the login routes answer 503
  while every other route keeps working. Core never falls back to
  `http.DefaultClient` for login, and each login connector also errors on
  a nil client before any secret read or network call. The host client
  owns timeout, redirect policy, TLS (>= 1.2), and dial/SSRF policy.
- The OIDC rate limiter is per process: each binary keeps its own budget.
- Store spans use the `otel` global tracer, so the caller's global
  `TracerProvider` applies.
- DB-backed OIDC and GitHub group mappings preserve the authorization
  distinction: an active `owner` role produces `AllScopes` and a non-owner
  role produces catalog-enforced permission grants. Browser-session creation
  records the sticky SSO-admin proof only for the former.

## Verification

```bash
cd go && go vet ./internal/core/auth ./cmd/core-api
cd go && go test ./internal/core/auth ./internal/query ./cmd/core-api -count=1
```
