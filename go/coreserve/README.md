# go/coreserve — versioned shared auth serving library

Nested module `github.com/eshu-hq/eshu/go/coreserve` (eshu-hq/eshu#11618):
the core serving seam (`CoreServeDeps`, `CoreAuthWiring`,
`NewCoreServeMux` plus the auth-family handler and field types) as
identity aliases over `go/internal/query`, plus (v0.2.0) the auth
builders as one-line forwarders over `go/internal/core/auth`, so eshu-api
and core-api consume the same implementation and exactly one binary
computes a given auth family.

- No copied query tree, no conversion layer, no per-leaf handler forks.
  Aliases and one-line forwarders only, no logic.
- `NewCoreServeMux` delegates to `query.NewCoreServeMux` (pure
  delegation, no new runtime path — see the no-observability-change note
  in `doc.go`).
- No secretcrypto type appears in the exported surface: `BuildAuthWiring`
  resolves the provider-config keyring inside `go/internal/core/auth` from
  `AuthWiringDeps.Getenv`. An unset or malformed DEK fails
  `BuildAuthWiring` with `configure provider secret keyring`, the same
  startup failure core-api has.
- With a nil `AuthWiringDeps.DB`, every handler is still built and the
  DB-backed routes fail closed at request time: session and login routes
  answer 503, and setup routes answer 500, as core-api does.
- v0.2.0 adds `BuildAuthWiring`, `AuthWiringDeps`, `BuildScopedTokenAuth`,
  `ScopedTokenDeps`, `ScopedTokenAuth`, `NewBrowserSessionResolver`,
  `NewOIDCRateLimiter`, `LoadAuthBootstrapMode`, `NewGovernanceAuditStore`,
  `NewGovernanceAuditAppender`, `NewInstruments`,
  `GovernanceStatusConfigFromEnv`, the cookie-secure
  constants `CookieSecureAuto`, `CookieSecureAlways`, `CookieSecureModeEnv`
  with `ValidateCookieSecureMode`, and the value aliases
  `SignInPolicy`, `SignInPolicyUpdateRequest`, `AuthContext`, `AuthMode`
  (with `AuthModeShared`, `AuthModeScoped`, `AuthModeBrowserSession`),
  `BrowserSessionListItem`, `SetupOwner`, `LocalIdentityPasswordReset`,
  `SAMLProviderConfig`, `SAMLPrincipal`, `GovernanceAuditEvent`,
  `GovernanceAuditSummaryReader`, `GovernanceAuditSummary`,
  `OIDCRateLimiter`, and `Instruments`.
  Every v0.1.0 name and signature is unchanged (additive minor bump).
- Derive `CoreServeDeps.Governance` from `GovernanceStatusConfigFromEnv`
  (as core-api does), never leave it zero: the zero value selects the
  permissive all-scope admission policy, so a consumer that omits it admits
  tenant-bound all-scope bearers in a multi-tenant mode where core-api
  refuses them.
- v0.2.0 does NOT export `component.Policy`,
  `status.AnswerNarrationStatus`, `APIRouter`, `ExtraMounts`, the
  first-admin seed, or the OIDC session refresh worker: external callers
  leave the first three `CoreServeDeps` fields zero (nil/empty), and
  exactly one binary (core-api) runs startup writes and the refresh.
- The next minor tag (pending; no tag is cut for this change) adds
  `NewBoundedConnector` in `postgres.go`, a one-line forwarder over core's
  bounded Postgres connector (`go/internal/storage/postgres/boundederr`),
  the wrapper core's writer pool uses. Pass it a pgx stdlib connector and
  hand the result to `sql.OpenDB`: each driver failure reaches the caller
  as one fixed text per failure class (no user, database, or host), and
  the driver error stays behind `Unwrap` for `errors.Is` and `errors.As`.
  A nil logger uses `slog.Default`. The caller owns DSN parsing and pool
  sizing. The pool emits core's existing `postgres.store.error` record
  once per bounded failure on that logger, except a caller-canceled
  request, which logs nothing; timeouts and SQLSTATE class 22 and 23
  errors log at WARN and the rest at ERROR. This module defines no new
  signal. `github.com/jackc/pgx/v5` is a direct require because the tests
  drive the real pgx connector.
- The OIDC rate limiter is per process, so each binary has its own budget,
  and traces use the `otel` global tracer.

## Versioning

Tag sequence (coordinator cuts the tag; this branch creates neither tags
nor the PR):

1. Land the parent-module leaf first (`go/internal/core/auth`, #11709
   leaf A, merged as `78c0eae629`). This module's parent require pins the
   pseudo-version of that merge commit
   (`v0.0.0-20261128230627-78c0eae629d2`), so it builds in a plain
   checkout with no workspace file. The parent module resolves `go/apilib`
   through a `replace` that dependents never see, so this module also
   requires `github.com/eshu-hq/eshu/go/apilib v0.4.0`, the tag whose tree
   matches that commit's `go/apilib`. Without it, `go build` fails on
   undefined `apilibadmin.DeltaUnion*` symbols from the stale `v0.1.0`
   that the parent `go.mod` names. Re-check the apilib tag on every
   parent re-pin.
2. The parent pseudo-version pin stays, pinned to the Leaf A merge commit
   `78c0eae629d2`. NO parent `go/v*` tag is cut: it would be irreversible
   and was never part of the plan, and no `go/v0.1.0` tag was ever cut
   for v0.1.0 either.
3. Tag `coreserve` only as `go/coreserve/vX.Y.Z` (for this change,
   `go/coreserve/v0.2.0`), an annotated tag on the merge commit of the
   PR. Consumers add
   `require github.com/eshu-hq/eshu/go/coreserve v0.2.0`.
   Committed `go.mod`/`go.sum` carry NO `replace` directives.

## Verification

```bash
cd go/coreserve && GOWORK=off go build ./... && GOWORK=off go vet ./... && GOWORK=off go test ./... -count=1
cd go && go test ./internal/core/auth/... ./internal/query/... ./cmd/core-api/... -count=1
```

`rg -n replace go/coreserve/go.mod` must print nothing in the committed
tree. The eshu-api RED consumer (`coreserveconsumer`) turns green only
post-tag; it is not claimed in this step.
