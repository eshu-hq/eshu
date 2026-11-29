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
  delegation, no new runtime path — see the `Observability:` paragraph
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
- The surface does NOT export `component.Policy`,
  `status.AnswerNarrationStatus`, `APIRouter`, `ExtraMounts`, the
  first-admin seed, the OIDC session refresh worker, or any bootstrap or
  migration function: external callers leave the first three
  `CoreServeDeps` fields zero (nil/empty), and exactly one binary
  (core-api) runs startup writes and the refresh.
- The OIDC rate limiter is per process, so each binary has its own budget,
  and traces use the `otel` global tracer.

## v0.3.0 (tag pending)

v0.3.0 adds 38 names (63 in the v0.2.0 tag, 101 here; 64 on main before this
change, which already carried `NewBoundedConnector`) and changes no v0.2.0
name or signature.
No tag is cut by the PR; see Versioning.

- `postgres.go`: `NewBoundedConnector`, a one-line forwarder over core's
  bounded Postgres connector (`go/internal/storage/postgres/boundederr`),
  the wrapper core's writer pool uses. Pass it a pgx stdlib connector and
  hand the result to `sql.OpenDB`: each driver failure reaches the caller
  as one fixed text per failure class (no user, database, or host), and
  the driver error stays behind `Unwrap` for `errors.Is` and `errors.As`.
  A nil logger uses `slog.Default`. The caller owns DSN parsing and pool
  sizing. The pool emits core's existing `postgres.store.error` record
  once per bounded failure on that logger, except a caller-canceled
  request, which logs nothing; timeouts and SQLSTATE class 22 and 23
  errors log at WARN and the rest at ERROR. `github.com/jackc/pgx/v5` is
  a direct require because the tests drive the real pgx connector.
- `mutation.go`: the admin mutation foundation over
  `go/internal/core/admin/mutation`. Types `AdminMutationDeps`,
  `AdminMutationGrant` (its `Statement` method renders one GRANT and runs
  no SQL), `AdminMutationPrivilege`, `AdminMutationObjectKind`,
  `AdminMutationOperation`, `AdminMutationOperationID`; the privilege and
  object-kind constants; `AdminMutationWorkflowRetireUnclaimed`;
  `AdminMutationOperations` (one row in v0.3.0: POST
  /api/v0/admin/workflow-retire-unclaimed, eshu-hq/eshu-api#336);
  `GovernanceAuditAppendGrants`; and
  `MountAdminWorkflowRetireUnclaimed`, which registers core's own route
  on the caller's mux behind core's shared-principal guard.
- `probe.go`: `ProbeAdminMutationSchema`, `AdminMutationSchemaProbeGrants`,
  `AdminMutationSchemaReport`, `AdminMutationSchemaFinding`,
  `AdminMutationSchemaVerdict`, `AdminMutationSchemaFindingKind`, their
  constants, and `ErrAdminMutationSchemaProbeInput` (core's own error
  value, so `errors.Is` matches either name). The probe compares the
  database with the migrations embedded at the pinned parent commit: a
  database bootstrapped by a newer core probes unknown, and one behind
  the pin probes incompatible.
- `auth.go`: `ContextWithSharedAuthContext` and `AuthContextFromContext`.
  `ContextWithSharedAuthContext` grants the all-scope shared admin
  principal and checks nothing: the host must authenticate the shared
  token first. `ContextWithAuthContext` is not exported, so a host cannot
  inject an arbitrary principal.

Build `AdminMutationDeps` from this package alone: `DB` through
`NewBoundedConnector`, `Audit` through `NewGovernanceAuditAppender` over
`NewGovernanceAuditStore` (a literal nil or a working appender, never a
typed nil), and `Instruments` through `NewInstruments`. The existing
`eshu_dp_workflow_unclaimed_retired_total` counter reaches the host's
meter provider that way; core's retire log line goes to `slog.Default`.
No new signal is defined. Later admin operations ship with later tags.

## Versioning

Tag sequence (coordinator cuts the tag; this branch creates neither tags
nor the PR):

1. This module's parent require pins the pseudo-version of the schema
   probe merge commit `ba29431fd7e6`
   (`v0.0.0-20261129101939-ba29431fd7e6`, eshu-hq/eshu#11812), replacing
   the earlier pin `78c0eae629d2`, so it builds in a plain checkout with
   no workspace file. The parent module resolves `go/apilib` through a
   `replace` that dependents never see, so this module also requires
   `github.com/eshu-hq/eshu/go/apilib v0.5.0`, the version the pinned
   parent commit's `go.mod` requires. Without it, `go build` fails on
   undefined `apilibadmin` symbols from a stale `go/apilib`. Re-check the
   apilib version on every parent re-pin.
2. NO parent `go/v*` tag is cut: it would be irreversible and was never
   part of the plan, and no `go/v0.1.0` tag was ever cut for v0.1.0
   either.
3. Tag `coreserve` only as `go/coreserve/vX.Y.Z` (for this change,
   `go/coreserve/v0.3.0`), an annotated tag on the merge commit of the
   PR, cut by the coordinator after the owner agrees. Consumers add
   `require github.com/eshu-hq/eshu/go/coreserve v0.3.0`.
   Committed `go.mod`/`go.sum` carry NO `replace` directives.

## Verification

```bash
cd go/coreserve && GOWORK=off go build ./... && GOWORK=off go vet ./... && GOWORK=off go test -race ./... -count=1
cd go && go test ./internal/core/auth/... ./internal/core/admin/mutation/... ./internal/query/... ./cmd/core-api/... -count=1
```

`rg -n replace go/coreserve/go.mod` must print nothing in the committed
tree. The consumer live test runs only with `ESHU_POSTGRES_DSN` pointing
at a database bootstrapped by core at the pinned commit and the
disposable opt-in set; CI runs the hermetic tests only. The eshu-api
consumer (`coreserveconsumer`) turns green only post-tag; it is not
claimed in this step.
