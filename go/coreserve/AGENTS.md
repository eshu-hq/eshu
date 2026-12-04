# AGENTS.md — coreserve guidance for LLM assistants

## Read first

1. `doc.go` — package contract: alias and forwarder discipline, surface
   limits, the shared-principal duty, the probe-versus-pin note, module
   discipline, and the observability note.
2. `README.md` — ownership, the v0.3.0 through v0.8.1 surfaces, tag
   sequence, and verification commands. The v0.3.0 surface is in
   `release-v0.3.0.md`.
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
   `GovernanceStatusConfigFromEnv`, plus the v0.3.0 context forwarders
   `ContextWithSharedAuthContext` and `AuthContextFromContext`. One-line
   forwarders over `internal/core/auth` and `internal/query`. Consumers
   derive `CoreServeDeps.Governance` from `GovernanceStatusConfigFromEnv`,
   never zero: the zero value admits tenant-bound all-scope bearers that
   core refuses in a multi-tenant mode.
7. `cookie.go` — v0.2.0 cookie-secure constants `CookieSecureAuto`,
   `CookieSecureAlways`, `CookieSecureModeEnv` and the
   `ValidateCookieSecureMode` forwarder.
8. `postgres.go` — `NewBoundedConnector` (v0.3.0), a
   one-line forwarder over core's bounded Postgres connector
   (`internal/storage/postgres/boundederr`), the wrapper core's writer
   pool uses. Inner must yield pgx stdlib connections, a nil logger uses
   `slog.Default`, and the driver error stays behind `Unwrap`. The caller
   owns DSN parsing and pool sizing; this package opens no pool. Each
   bounded failure emits one `postgres.store.error` record on the
   caller's logger, except a caller-canceled request, which logs nothing.
   Its level and detail follow `internal/storage/postgres/boundederr` at
   the pinned parent commit; do not restate them here.
9. `mutation.go` (v0.3.0, widened in v0.4.0) — the admin mutation
   surface over `internal/core/admin/mutation`: `AdminMutationDeps`,
   `AdminMutationGrant`, `AdminMutationPrivilege` (five constants; v0.4.0
   adds the table-level `AdminMutationPrivilegeDelete`, whose rows name no
   columns), `AdminMutationObjectKind` (three constants: schema, table,
   and the v0.5.0 sequence kind, whose row carries the sequence name,
   grants only USAGE, and names no columns),
   `AdminMutationOperation`, `AdminMutationOperationID`,
   `AdminMutationOperations`, `GovernanceAuditAppendGrants`, and eleven
   operations in registry order, each an ID constant plus a mount:
   `AdminMutationWorkflowRetireUnclaimed` /
   `MountAdminWorkflowRetireUnclaimed`,
   `AdminMutationCollectorFailuresAcknowledge` /
   `MountAdminCollectorFailuresAcknowledge`, `AdminMutationReplay` /
   `MountAdminReplay`, `AdminMutationReopen` / `MountAdminReopen`, and
   (v0.4.0) `AdminMutationRefinalize` / `MountAdminRefinalize`,
   `AdminMutationRecoverGenerations` / `MountAdminRecoverGenerations`,
   `AdminMutationBackfill` / `MountAdminBackfill`,
   `AdminMutationDeadLetter` / `MountAdminDeadLetter`,
   `AdminMutationSkip` / `MountAdminSkip`, `AdminMutationReindex` /
   `MountAdminReindex`, and (v0.5.0) `AdminMutationRepositoryRetirements` /
   `MountAdminRepositoryRetirements`. One naming rule: core `X` is
   `AdminMutation<X>`, core `Mount<X>` is `MountAdmin<X>`.
10. `code_cypher.go`, `code_dead_code.go`, `code_divergence.go`,
    `code_graph.go`, `code_graph_scan.go`, `code_secrets.go`,
    `code_investigation.go`, `code_relationships.go`, `code_search.go`,
    `code_language.go`, `code_content.go`, `code_rank.go` (v0.8.0) —
    the remaining merged code mount seams: ten deps aliases plus one
    mount forwarder per route (24 mounts), `NewCodeContentReader` (a
    literal nil for a nil pool), `NewCodeContentRelationshipBuilder`
    (always present), and `NewCodeHybridRankerFromEnv` (nil when the
    embedder config is disabled or invalid), plus (part 2) the
    `CodeGraph` handle alias with its `OpenCodeGraph` one-line
    forwarder, the `GraphBackendNeo4j`/`GraphBackendNornicDB` constants
    (in `types.go`), and `CodeContentReadGrants` with its
    `AdminMutationPrivilegeExecute`/`AdminMutationObjectFunction`
    constants (in `mutation.go`). The manifest-free
    discipline holds: no file here carries a grant literal but
    `code.go` and `code_content.go`, and no mount adds SQL, auth, or telemetry.
11. `reader.go` (v0.3.0) — `NewCollectorFailureReader`, core's read-only
    collector terminal-failure store (a literal nil for a nil pool), and
    `CollectorFailureReadGrants`, its role's four-row SELECT-only manifest.
12. `code.go` (v0.6.0; trio mounts v0.7.0) — the code-flow read
    surface: `CodeFlowCfgSummaryDeps`, `MountCodeFlowCfgSummary` (the
    cfg-summary route only), `CodeFlowDeps`, `MountCodeFlowPdgSummary`,
    `MountCodeFlowReachingDef`, `MountCodeFlowTaintPath` (each its own
    route only, all over the same admission), `NewCodeFlowReader` (a
    literal nil for a nil pool), and `CodeFlowReadGrants`, its role's
    four-row SELECT-only manifest over the read's tables. The manifest
    literal lives here: a grant-typed parent-side manifest would
    import-cycle (see `code.go`).
13. `probe.go` (v0.3.0) — the read-only schema probe:
    `ProbeAdminMutationSchema`, `AdminMutationSchemaProbeGrants`,
    `AdminMutationSchemaReport`, `AdminMutationSchemaFinding`,
    `AdminMutationSchemaVerdict` (three constants),
    `AdminMutationSchemaFindingKind` (nine constants), and
    `ErrAdminMutationSchemaProbeInput`.
14. `serve.go` in the parent `internal/query` package and the
    `internal/core/admin/mutation` package — the definitions this package
    aliases. Behavior changes land there, not here.

## Invariants this package enforces

- **Aliases and one-line forwarders, no logic** — every exported type is a
  `=` alias and every constant a re-declaration over `internal/query`,
  `internal/core/auth`, or `internal/core/admin/mutation`, and every
  function is a one-line forward to them or, for `NewBoundedConnector`, to
  `internal/storage/postgres/boundederr`, with no branching beyond the nil
  guards (`NewInstruments`, `NewCollectorFailureReader`, `NewCodeFlowReader`)
  and the manifest literals in `CodeFlowReadGrants` (see `code.go`) and
  `CodeContentReadGrants` (see `code_content.go`) for why they live here.
  The one exported variable,
  `ErrAdminMutationSchemaProbeInput`, is core's sentinel error value
  re-declared by identity. No structs, no conversion functions, no copied
  handler logic, no branching beyond the nil-provider guard in
  `NewInstruments`. A store written against these names satisfies the
  underlying query interfaces method-for-method.
- **Pure delegation** — `NewCoreServeMux` forwards to the parent
  constructor and adds no middleware, routes, or runtime path.
  Each of the eleven admin mutation mounts registers core's own route,
  guard, and store on the caller's mux and adds nothing, the cfg-summary
  mount registers core's own route, and `NewCollectorFailureReader` and
  `NewCodeFlowReader` return core's own store and admission. Do not add
  any. No bounded-class helper, ack-store constructor, or dispatcher by
  operation ID is exported: the readers and the mounts carry them.
- **Pinned surface** — `surface_guard_test.go` compares every exported
  top-level name with a sorted list of 177 entries. A tag that widens the
  surface edits that list on purpose; nothing else may change it. The
  names-mirror tests fail any name in `mutation.go` or `code.go` that is
  not core's own symbol in the pinned shape.
- **Frozen limits** — component policy, narration status, `APIRouter`,
  `ExtraMounts`, the first-admin seed, the OIDC session refresh worker,
  every bootstrap or migration function, and `ContextWithAuthContext`
  stay out. External callers leave the first three zero; exactly one
  binary (core-api) runs startup writes and the refresh. Widening needs a
  follow-up version, not a local fork. Every earlier name and signature
  stays unchanged (additive semver only).
- **Shared principal** — `ContextWithSharedAuthContext` grants the
  all-scope shared admin principal and checks nothing. The host must
  authenticate the shared token before calling it.
- **Probe follows the pin** — `ProbeAdminMutationSchema` compares the
  database with the migrations embedded at the pinned parent commit. A
  database bootstrapped by a newer core probes unknown; one behind the
  pin probes incompatible.
- **One role per pool** — each mount, the reader, and the audit appender
  take their own role's pool, and every pool keeps `search_path` at
  public. Hosts run `ProbeAdminMutationSchema` per role at boot: a
  misprovisioned role can fail after a durable write and strand its
  idempotency key, so the retry answers 409. Replay, reopen and
  recover-generations always, and backfill, dead-letter, skip and
  reindex when the optional `Idempotency-Key` header is sent, share
  `admin_replay_requests`, so a key one used answers 409 on another.
- **DELETE rows name no columns** — a host renders every manifest row
  through `Statement` and never assumes a table row has columns. A
  sequence row carries the sequence name, grants only USAGE, and names no
  columns; the probe checks it as a sequence privilege.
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
  logger, except a caller-canceled request, which logs nothing. Its level
  and detail are those of `internal/storage/postgres/boundederr` at the
  pinned parent commit; read its `README.md` there rather than restating
  them, so a re-pin cannot leave this file stale. Core's existing admin
  mutation counters (`eshu_dp_workflow_unclaimed_retired_total`,
  `eshu_dp_collector_terminal_failure_acknowledgements_total`,
  `eshu_dp_reducer_requeue_total`,
  `eshu_dp_superseded_generation_fence_total`,
  `eshu_dp_recovery_scopes_skipped_total`,
  `eshu_dp_recovery_delta_active_scopes_total`, and
  `eshu_dp_repository_retirements_total` (the retirement trigger outcome
  counter)) reach the host through
  `AdminMutationDeps.Instruments`; core's retire, acknowledgement, replay,
  reopen, refinalize, recover-generations, and retirement trigger log lines
  (mark failures and fence refusals at WARN) go to
  `slog.Default`. The retirement `admin_retirement_action` audit events reach
  the host audit store through `AdminMutationDeps.Audit`.
- **Per-process state** — the OIDC rate limiter budget is per binary; the
  tracer is the `otel` global. Do not paper over either here.
- **No replace directives** — `go.mod` carries none. The parent require
  pins the pseudo-version of main commit `6c4ebd579a0a`;
  no parent `go/v*` tag is cut. Consumers pin the `go/coreserve/vX.Y.Z`
  tag.
- **Docs travel with the contract** — `doc.go`, `README.md`, and this
  file stay aligned on every change; the package-docs gate fails the
  tree when any one is missing.

## Common changes and how to scope them

- **Widen the surface (new alias or forwarder)** → add the `=` alias or
  one-line forwarder in the file that owns its family (`types.go`,
  `handlers.go`, `auth.go`, `cookie.go`, `mutation.go`, `reader.go`,
  `code.go`, `probe.go`), add
  the name to the pinned list in `surface_guard_test.go`, record the
  version move in `doc.go` and `README.md`, then run the verification
  block below. Never copy the parent type or wrap it. Export only
  operations merged in the pinned parent commit.
- **Parent seam moved** → update the alias target only; no logic follows
  it here. Confirm with `go build ./...` and `go vet ./...` from this
  directory plus `go test ./internal/query -count=1` from `go/`.
- **Version roll** → bump the parent require to the new pseudo-version
  (never a parent tag: none is cut), bump the `go/apilib` require to the
  version the pinned parent commit's `go.mod` requires, run `go mod tidy`,
  confirm no `replace` lines appear and the fork indirect line stays as
  documented, then run the verification block below (it disables any
  workspace file). A re-pin that adds operations changes the registry
  test (eleven rows) and the pinned list on purpose, in the same PR: the
  module compiles only against its pin, so exports cannot precede it. The pin
  follows the migration ledger of the database the consumer boots against,
  not the head of main: a database behind the pin probes incompatible and
  one with a newer migration probes unknown. Before the tag, compare the
  two ledgers; a later main migration alone is no reason to re-pin. A tag
  never moves, so a late re-pin needs a patch
  version.

## Verification

```bash
cd go/coreserve && GOWORK=off go build ./... && GOWORK=off go vet ./... && GOWORK=off go test -race ./... -count=1
cd go && go test ./internal/runtime/ -run TestRepositoryDocumentationStandardsAreEnforced -count=1
bash scripts/verify-doc-claims.sh go/coreserve
```

TestBoundedConnectorLive needs only `ESHU_POSTGRES_DSN` pointing at a
password-auth PostgreSQL; it skips without the DSN and never checks the
migration ledger. The live tests in `mutation_postgres_test.go`,
`replay_postgres_test.go`, `collector_failure_postgres_test.go`,
`code_postgres_test.go`, `recovery_postgres_test.go`, and
`header_keyed_postgres_test.go` need
`ESHU_POSTGRES_DSN` pointing at a database bootstrapped by core at the
pinned commit plus ESHU_POSTGRES_DISPOSABLE=1; each skips without those
two variables and fails, not skips, when the migration ledger is missing.
None of these live tests is readiness-enrolled: the readiness runner executes the parent module
only. CI runs them in the `go-core` job through
`scripts/run-coreserve-live-consumer.sh`, which bootstraps a fresh owned
PostgreSQL 18 database with `internal/corebootstrap` at the pin and fails
on any skip, any fail, or any func Test...Live without exactly one pass.
After this package passes, the same runner and fixture run core's admin
mutation package (go/internal/core/admin/mutation) under the same rules.
Run it locally with Docker:

```bash
bash scripts/run-coreserve-live-consumer.sh coreserve-local
bash scripts/test-run-coreserve-live-consumer.sh
```

- Name every new DSN-gated test Test...Live: the runner's expected set
  is every func Test...Live( declaration in this directory, so the name
  alone enrols it. The runner executes only this top-level package, so a
  Test...Live in a subdirectory fails the inventory closed. A DSN-gated test that skips for any reason fails `go-core` by design;
  do not add a skip path to make CI green.
- Keep every test in this package green with a DSN set: the live step
  runs the whole package, so a hermetic test that skips or fails there
  also fails the gate.

## Failure modes and how to debug

- Symptom: `go-core` fails at the live consumer step with
  `coreserve live consumer failed: <Test>: skipped` (or `pass events=0`)
  → likely cause: a test skipped or was not run on the fixture; a
  DSN-gated test reached its skip branch or a hermetic test started
  skipping. Fix the test; the gate is fail-closed on purpose. Reproduce
  with `bash scripts/run-coreserve-live-consumer.sh coreserve-local`.
- Symptom: the step dies with `core bootstrap at the pinned parent failed`
  → likely cause: the pinned parent's migrations do not apply on a fresh
  PostgreSQL 18; the tail of the bootstrap log is printed above it.
- Symptom: `go mod tidy` wants to add unexpected requirements → likely
  cause: the parent require drifted from the pinned merge commit; re-pin
  before tidying.
- Symptom: a workspace-free `go build ./...` fails on undefined
  `apilibadmin` symbols inside the parent module → likely cause: the `go/apilib`
  require lags the pinned parent commit (the parent's own `replace` is
  invisible here); require the version that commit's `go.mod` names.
- Symptom: the surface pin test names a missing or unexpected export →
  likely cause: an alias was renamed, removed, or added without editing
  the pinned list; restore the name or record the version move.
- Symptom: the live probe reports unknown or incompatible → likely cause:
  the database was bootstrapped by a core other than the pinned commit;
  bootstrap from the pin.
- Symptom: a consumer build fails on a missing field → likely cause: the
  field is outside the exported surface; check the surface limits in
  `doc.go` before reaching for a fork.
- Symptom: the package-docs gate names this directory → likely cause:
  `doc.go`, `README.md`, or `AGENTS.md` is missing or renamed; restore
  the exact filenames.

## Anti-patterns specific to this package

- **Defining behavior here** — handler logic, middleware, or route
  registration belongs in `internal/query` or
  `internal/core/admin/mutation`, and auth adapters in
  `internal/core/auth`, not in this module.
- **Constructing or wrapping parent values** — alias the type; do not
  build, wrap, or convert parent values.
- **Adding a `replace`** — local pins via `replace` break the
  tag-consumption model; re-pin the require instead.
- **Grounding prose in test files** — the doc-claims gate excludes
  `*_test.go` from its source check, so identifiers cited in `README.md`
  and here must appear in non-test files.
