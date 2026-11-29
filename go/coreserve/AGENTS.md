# AGENTS.md — coreserve guidance for LLM assistants

## Read first

1. `doc.go` — package contract: alias and forwarder discipline, v0.2.0 surface limits,
   module discipline, and the observability note.
2. `README.md` — ownership, tag sequence, and verification commands.
3. `coreserve.go` — the serving seam: `CoreServeDeps`, `CoreAuthWiring`,
   `NewCoreServeMux`.
4. `types.go` — auth-safe provider and field types: `AuthProviderItem`,
   `AuthProviderStore`, `SignInPolicyReadStore`, `GraphQuery`,
   `QueryProfile`, `ScopedTokenResolver`, `BrowserSessionResolver`,
   `GovernanceStatusConfig`, `GovernanceAuditAppender`, `GraphBackend`,
   `CookieSecureMode`, `MetricsTimeSeriesSource`, plus the v0.2.0 value
   aliases `SignInPolicy`, `SignInPolicyUpdateRequest`, `AuthContext`,
   `AuthMode` (constants `AuthModeShared`, `AuthModeScoped`,
   `AuthModeBrowserSession`), `BrowserSessionListItem`, `SetupOwner`, `LocalIdentityPasswordReset`,
   `SAMLProviderConfig`, `SAMLPrincipal`, `GovernanceAuditEvent`,
   `GovernanceAuditSummaryReader`, `GovernanceAuditSummary`,
   `OIDCRateLimiter`, `Instruments`.
5. `handlers.go` — auth-family handler aliases: `LocalIdentityHandler`,
   `BrowserSessionHandler`, `BrowserSessionListHandler`,
   `AdminIdentityReadHandler`, `AdminIdentityMutationHandler`,
   `ProfileHandler`, `SignInPolicyReadHandler`,
   `SignInPolicyMutationHandler`, `SetupHandler`, `OIDCLoginHandler`,
   `SAMLHandler`, `GitHubLoginHandler`, `AuthProviderListHandler`,
   `AdminProviderConfigReadHandler`,
   `AdminProviderConfigMutationHandler`.
6. `auth.go` — v0.2.0 builders: `BuildAuthWiring`, `AuthWiringDeps`,
   `BuildScopedTokenAuth`, `ScopedTokenDeps`, `ScopedTokenAuth`,
   `NewBrowserSessionResolver`, `NewOIDCRateLimiter`,
   `LoadAuthBootstrapMode`, `NewGovernanceAuditStore`,
   `NewGovernanceAuditAppender`, `NewInstruments`,
   `GovernanceStatusConfigFromEnv`. One-line forwarders over
   `internal/core/auth` and `internal/query`. Consumers derive
   `CoreServeDeps.Governance` from `GovernanceStatusConfigFromEnv`, never
   zero: the zero value admits tenant-bound all-scope bearers that core
   refuses in a multi-tenant mode.
7. `cookie.go` — v0.2.0 cookie-secure constants `CookieSecureAuto`,
   `CookieSecureAlways`, `CookieSecureModeEnv` and the
   `ValidateCookieSecureMode` forwarder.
8. `postgres.go` — `NewBoundedConnector`, a one-line forwarder over core's
   bounded Postgres connector (`internal/storage/postgres/boundederr`), the
   wrapper core's writer pool uses. It lands for the next minor tag; that
   tag is pending and no tag is cut for this change. Inner must yield pgx
   stdlib connections, a nil logger uses `slog.Default`, and the driver
   error stays behind `Unwrap`. The caller owns DSN parsing and pool
   sizing; this package opens no pool. Each bounded failure emits one
   `postgres.store.error` record on the caller's logger, except a
   caller-canceled request, which logs nothing; timeouts and SQLSTATE
   class 22 and 23 log at WARN, the rest at ERROR.
9. `serve.go` in the parent `internal/query` package — the `CoreServeDeps`,
   `CoreAuthWiring`, and `NewCoreServeMux` definitions this package
   aliases. Behavior changes land there, not here.

## Invariants this package enforces

- **Aliases and one-line forwarders, no logic** — every exported type is a
  `=` alias and every constant a re-declaration over `internal/query` or
  `internal/core/auth`, and every function is a one-line forward to them
  or, for `NewBoundedConnector`, to `internal/storage/postgres/boundederr`. No structs, no conversion
  functions, no copied handler logic, no branching beyond the nil-provider
  guard in `NewInstruments`. A store written against these names satisfies
  the underlying query interfaces method-for-method.
- **Pure delegation** — `NewCoreServeMux` forwards to the parent
  constructor and adds no middleware, routes, or runtime path. Do not add
  any.
- **Frozen v0.2.0 surface** — component policy, narration status,
  `APIRouter`, `ExtraMounts`, the first-admin seed, and the OIDC session
  refresh worker stay out. External callers leave the first three zero;
  exactly one binary (core-api) runs startup writes and the refresh.
  Widening needs a follow-up version, not a local fork. Every v0.1.0 name
  and signature stays unchanged (additive semver only).
- **Secret boundary** — no secretcrypto type in the exported surface; the
  keyring is resolved inside `internal/core/auth` from `Getenv`, and an
  unset or malformed DEK fails `BuildAuthWiring` as it fails core-api. The
  module links secretcrypto transitively, so never export a type that holds
  the provider-config keyring.
- **Tests use the exported surface only** — `surface_guard_test.go` fails
  any test file that imports an `/internal/` path, because eshu-api cannot.
- **Observability** — this package defines no metric, span, or log of its
  own. A pool opened over `NewBoundedConnector` emits core's existing
  `postgres.store.error` record once per bounded failure on the caller's
  logger, except a caller-canceled request, which logs nothing. Timeouts
  and SQLSTATE class 22 and 23 log at WARN, the rest at ERROR. That record
  keeps the driver detail the client text drops.
- **Per-process state** — the OIDC rate limiter budget is per binary; the
  tracer is the `otel` global. Do not paper over either here.
- **No replace directives** — `go.mod` carries none. The parent require
  pins the pseudo-version of the Leaf A merge commit `78c0eae629d2`; no
  parent `go/v*` tag is cut. Consumers pin the `go/coreserve/vX.Y.Z` tag.
- **Docs travel with the contract** — `doc.go`, `README.md`, and this
  file stay aligned on every change; the package-docs gate fails the
  tree when any one is missing.

## Common changes and how to scope them

- **Widen the surface (new alias or forwarder)** → add the `=` alias in
  `types.go` or `handlers.go`, or the one-line forwarder in `auth.go` or
  `cookie.go`, record the version move in `doc.go` and `README.md`,
  then run the verification block below. Never copy the parent type or
  wrap it.
- **Parent seam moved** → update the alias target only; no logic follows
  it here. Confirm with `go build ./...` and `go vet ./...` from this
  directory plus `go test ./internal/query -count=1` from `go/`.
- **Version roll** → bump the parent require to the new pseudo-version
  (never a parent tag: none is cut), bump the `go/apilib` require to the tag whose
  tree matches that parent commit's `go/apilib`, run `go mod tidy`,
  confirm no `replace` lines appear and the fork indirect line stays as
  documented, then run the verification block below (it disables any
  workspace file).

## Verification

```bash
cd go/coreserve && GOWORK=off go build ./... && GOWORK=off go vet ./... && GOWORK=off go test ./... -count=1
cd go && go test ./internal/runtime/ -run TestRepositoryDocumentationStandardsAreEnforced -count=1
bash scripts/verify-doc-claims.sh go/coreserve
```

## Failure modes and how to debug

- Symptom: `go mod tidy` wants to add unexpected requirements → likely
  cause: the parent require drifted from the pinned merge commit; re-pin
  before tidying.
- Symptom: a workspace-free `go build ./...` fails on undefined
  `apilibadmin` symbols inside the parent module → likely cause: the `go/apilib`
  require lags the pinned parent commit (the parent's own `replace` is
  invisible here); require the matching `go/apilib` tag.
- Symptom: a consumer build fails on a missing field → likely cause: the
  field is outside the frozen v0.2.0 surface; check the surface limits in
  `doc.go` before reaching for a fork.
- Symptom: the package-docs gate names this directory → likely cause:
  `doc.go`, `README.md`, or `AGENTS.md` is missing or renamed; restore
  the exact filenames.

## Anti-patterns specific to this package

- **Defining behavior here** — handler logic, middleware, or route
  registration belongs in `internal/query`, and auth adapters in
  `internal/core/auth`, not in this module.
- **Constructing or wrapping parent values** — alias the type; do not
  build, wrap, or convert parent values.
- **Adding a `replace`** — local pins via `replace` break the
  tag-consumption model; re-pin the require instead.
- **Grounding prose in test files** — the doc-claims gate excludes
  `*_test.go` from its source check, so identifiers cited in `README.md`
  and here must appear in non-test files.
