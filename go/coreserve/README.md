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

## v0.3.0 (tagged)

The v0.3.0 surface (the bounded Postgres connector, the first admin
mutation mounts, the collector-failure reader, the schema probe, and the
shared-principal context) is in [release-v0.3.0.md](release-v0.3.0.md).

## v0.4.0 (tagged)

`go/coreserve/v0.4.0` (and `go/coreserve/v0.4.1`) is the annotated tag on
merge commit `a91900be2b` (eshu-hq/eshu#11869). v0.4.0 adds 13 names (109
in the v0.3.0 tag, 122 here) and changes no v0.3.0 name or signature. The
parent pin moves to `ff8dd3c7b7a7`, which carries the six operations core
merged after the v0.3.0 pin and the provider connection-test probe seam
below.

- `mutation.go`: `AdminMutationPrivilegeDelete` and six operations, each
  an ID constant plus a mount under one naming rule (core `X` is
  `AdminMutation<X>`, core `Mount<X>` is `MountAdmin<X>`).
  `AdminMutationOperations` lists ten rows, in the eshu-api adminwrite
  order. The six new rows:

  | Operation ID constant | Mount | Route | Manifest rows | Audits |
  | --- | --- | --- | --- | --- |
  | `AdminMutationRefinalize` | `MountAdminRefinalize` | POST /api/v0/admin/refinalize (eshu-hq/eshu-api#328) | 18 | no |
  | `AdminMutationRecoverGenerations` | `MountAdminRecoverGenerations` | POST /api/v0/admin/recover-generations (#327) | 21 | yes |
  | `AdminMutationBackfill` | `MountAdminBackfill` | POST /api/v0/admin/backfill (#318) | 5 | yes |
  | `AdminMutationDeadLetter` | `MountAdminDeadLetter` | POST /api/v0/admin/dead-letter (#323) | 6 | yes |
  | `AdminMutationSkip` | `MountAdminSkip` | POST /api/v0/admin/skip (#334) | 8 | yes |
  | `AdminMutationReindex` | `MountAdminReindex` | POST /api/v0/admin/reindex (#329) | 11 | yes |

- DELETE rows: `AdminMutationPrivilegeDelete` is table-level. A DELETE
  row is an `AdminMutationObjectTable` row with no columns, and
  `Statement` renders it as `GRANT DELETE ON TABLE "public"."<table>"`;
  it refuses a DELETE row that names columns and a column privilege that
  names none. Only the refinalize and recover_generations manifests carry
  DELETE rows, on `fact_work_items`, `graph_projection_phase_state`, and
  `shared_projection_acceptance`. Render every row through `Statement`
  and do not assume a table row has columns.
- Nil database: every new mount refuses a nil mux with core's error,
  answers 503 without an auth context and 405 to other methods, and
  panics when mounted twice on one mux. With a nil `DB` a shared
  principal gets 503: "admin store not configured" from backfill,
  dead-letter and skip; "recovery handler not configured" from
  recover-generations, and from refinalize after it validates the body
  (no `scope_ids` answers 400); "reindex handler not configured" from a
  workspace reindex and "repository reindex handler not configured" from
  a repository reindex. Reindex decodes the body strictly, so an unknown
  field answers 400. Refinalize appends no audit event and ignores
  `AdminMutationDeps.Audit`.
- Shared ledger: replay, reopen and recover-generations always, and
  backfill, dead-letter, skip and reindex when the optional
  `Idempotency-Key` header is sent, share `admin_replay_requests`, so a
  key one of them used answers 409 on another.
- Observability: two more of core's existing counters reach the host
  through `AdminMutationDeps.Instruments`:
  `eshu_dp_recovery_scopes_skipped_total` and
  `eshu_dp_recovery_delta_active_scopes_total`. Core logs each completed
  refinalize and recover-generations run to `slog.Default`, at WARN when
  a scope was skipped or re-enqueued through a delta generation. No new
  signal is defined.
- `auth.go`: `AuthWiringDeps.ProbeHTTPClient` carries the host client
  for provider connection-test probes (OIDC discovery/JWKS document
  fetch, SAML `metadata_url` fetch, and the GitHub API-root GET) through
  the existing alias, so no top-level name is added and the pinned
  surface stays 122. Login connectors do not use it. The host client owns
  timeout, redirect policy, TLS (it must enforce TLS >= 1.2), and
  dial/SSRF policy, and core uses it exactly as given. A nil client
  disables test-connection/enable, which then fail closed with the
  existing audited 503; core never falls back to `http.DefaultClient`.
- Probe follows the pin: the new pin embeds 403 migration ledger rows. A
  database behind `ff8dd3c7b7a7` probes incompatible for every operation,
  including the four v0.3.0 ones, so a host that moves to this tag needs
  core's database at or past that commit first.
- The eshu package closure grows from 482 to 484 packages
  (`go/internal/reducer/advisory/rollup` and
  `go/internal/storage/postgres/advisory/rollup`), from the re-pin alone;
  the forwarders add none. A consumer that keeps a closure golden
  regenerates it on the bump.

## v0.5.0 (tagged)

`go/coreserve/v0.5.0` is the annotated tag on merge commit `47849a69c52f`
(eshu-hq/eshu#11922). v0.5.0 adds 3 names (122 in the v0.4.x tags, 125
here) and changes no v0.4.x name or signature. The parent pin moves to
`9673ef548772` (`v0.0.0-20261201104524-9673ef548772`), which carries the
repository-retirement operation core merged after the v0.4.x pin. The
tag tree holds no `code.go`: the code-flow read surface below ships in
v0.6.0.

- `mutation.go`: `AdminMutationObjectSequence` and one operation, an ID
  constant plus a mount under the same naming rule (core `X` is
  `AdminMutation<X>`, core `Mount<X>` is `MountAdmin<X>`).
  `AdminMutationOperations` lists eleven rows, in the eshu-api adminwrite
  order. The new row:

  | Operation ID constant | Mount | Route | Manifest rows | Audits |
  | --- | --- | --- | --- | --- |
  | `AdminMutationRepositoryRetirements` | `MountAdminRepositoryRetirements` | POST /api/v0/admin/repository-retirements (eshu-hq/eshu-api#333) | 104 (106 from v0.8.1) | yes |

- Sequence rows: `AdminMutationObjectSequence` is sequence-level. A
  sequence row carries the sequence name, grants only USAGE, and names no
  columns, and `Statement` renders it as a GRANT USAGE ON SEQUENCE. Only
  the repository-retirements manifest carries one, the fence trigger's
  reset row. Render every row through `Statement` and do not assume a
  table row has columns.
- DELETE rows: the repository-retirements manifest carries forty DELETE
  rows (forty-one from v0.8.1) across the scope, purge, and purge-trigger
  tables, and none on the
  `repository_retirements` tombstone: the role must never erase one.
  `Statement` renders each as a GRANT DELETE ON TABLE.
- Tombstone idempotency: the retirement manifest holds no
  `admin_replay_requests` row; the tombstone is its own idempotency
  record, and a re-POST with the same `idempotency_key` resumes the open
  tombstone. A host provisioning the writer role adds the purge DELETE
  rows and the sequence USAGE row before mounting.
- Nil database: the new mount refuses a nil mux with core's error,
  answers 503 without an auth context and 405 to other methods, and
  panics when mounted twice on one mux, or on a mux that also carries
  core's full admin Mount. With a nil `DB` a shared principal gets 503
  ("repository retirement handler not configured") before core reads the
  body.
- Observability: one more of core's existing counters reaches the host
  through `AdminMutationDeps.Instruments`:
  `eshu_dp_repository_retirements_total`, the trigger outcome counter.
  Core's `admin_retirement_action` audit events reach the host audit
  store through `AdminMutationDeps.Audit`. Core's retirement trigger logs
  mark failures and fence refusals to `slog.Default` at WARN. No new
  signal is defined.
- Probe follows the pin: the new pin embeds 404 migration ledger rows. A
  database behind `9673ef548772` probes incompatible for every operation,
  including the ten v0.4.x ones, so a host that moves to this tag needs
  core's database at or past that commit first.
- The coreserve module closure holds at 1086 packages at both pins
  (`cd go/coreserve && GOWORK=off go list -deps ./... | wc -l` prints
  1086 at `ff8dd3c7b7a7` and at `9673ef548772`); the forwarders add none.
  A consumer that keeps a closure golden regenerates it on the bump.

## v0.6.0

v0.6.0 adds 4 names (125 in the v0.5.0 tag, 129 here), all from the
code-flow read surface below, and changes no v0.5.0 name or signature;
the login seam below adds no top-level name. The parent pin moves to
`294076df39ba` (`v0.0.0-20261201152459-294076df39ba`), which carries the
cfg-summary mount seam and admission (eshu-hq/eshu-api#383, core #11921)
that the code-flow read surface (core #11930) aliases, the OIDC and
GitHub login client seam (core #11917), and migrations 380 and 381.
v0.6.0 is the first tagged release carrying the code-flow surface,
which landed on main after v0.5.0 was tagged. No tag is cut by a PR;
see Versioning.

- Probe follows the pin: the new pin embeds 406 migration ledger rows. A
  database behind `294076df39ba` probes incompatible for every operation,
  including the eleven v0.5.0 ones, so a host that moves to this tag needs
  core's database at or past that commit first.
- The coreserve module closure holds at 1086 packages
  (`cd go/coreserve && GOWORK=off go list -deps ./... | wc -l` prints
  1086 at `ff8dd3c7b7a7`, at `9673ef548772`, at `624a72c15be6`, at
  `f7306cc36c72`, and at `294076df39ba`, and the sorted package lists at
  `9673ef548772` and at `294076df39ba` are identical). The forwarders add
  none. A consumer that keeps a closure golden regenerates it on the bump.

### Code-flow reads

`code.go` carries the code-flow read surface (eshu-hq/eshu-api#383):
`CodeFlowCfgSummaryDeps` (the narrow mount inputs), `MountCodeFlowCfgSummary`
(the POST /api/v0/code/flow/cfg-summary route only),
`NewCodeFlowReader` (core's read admission over a guarded read-only port; a
nil pool gives a literal nil), and `CodeFlowReadGrants`, the reader role's
manifest: schema USAGE plus column SELECT on `ingestion_scopes` (`scope_id`,
`active_generation_id`), `scope_generations` (`scope_id`, `generation_id`,
`ingested_at`, `status`), and `fact_records` (`scope_id`, `stable_fact_key`,
`fact_id`, `generation_id`, `fact_kind`, `observed_at`, `is_tombstone`,
`payload`). Those are exactly the columns the cumulative active code-flow
read names.

- Nil database: the mount refuses a nil mux with core's error and panics when
  mounted twice on one mux. With a nil reader a request gets the staying 503
  ("code-flow store is unavailable"); a backend failure answers the fixed
  500 ("code-flow read failed").
- The manifest literal lives in `code.go`, not in the parent query packages:
  both sit under the query root the admin mutation package imports, so a
  grant-typed manifest there would import-cycle, and this module compiles only
  against its pinned parent. The getter returns a fresh slice per call, so
  hosts share no backing array, exactly like the parent manifest getters.
- Observability: the mount defines no new signal. Reads serve through core's
  existing handler path. No new signal is defined.

- `auth.go`: `AuthWiringDeps.LoginHTTPClient` carries the host client for
  OIDC and GitHub login egress (OIDC discovery, JWKS fetches during
  ID-token verification, and the token exchange, plus the GitHub token
  exchange and its user, emails, org-membership, and teams calls) through
  the existing alias, so no top-level name is added. Connection-test
  probes do not use it. The host
  client owns timeout, redirect policy, TLS (it must enforce TLS >= 1.2),
  and dial/SSRF policy, and core uses it exactly as given. A nil client
  disables OIDC and GitHub login, which then fail closed (503) while
  every other route keeps working, with one Warn per enabled family
  (`auth.oidc.login_client_missing` and
  `auth.github.login_client_missing`); core never falls back to
  `http.DefaultClient`.

## v0.6.1

v0.6.1 adds no names (129 here, same as v0.6.0) and changes no v0.5.0
name or signature: parent re-pin only. The parent pin moves to
`daa8cadef078` (`v0.0.0-20261201231856-daa8cadef078`), which carries
migrations 382 through 390 on top of the v0.6.0 pin. No tag is cut by
a PR; see Versioning.

- Probe follows the pin: the new pin embeds 415 migration ledger rows
  (406 at the v0.6.0 pin, plus adds-only 382 and 383-390 with no
  modifications). A database behind `daa8cadef078` probes incompatible
  for every operation, including the eleven v0.5.0 ones, so a host that
  moves to this tag needs core's database at or past that commit first.
  The embedded set matches the live ledger paths exactly at 415
  rows.

## v0.6.2

v0.6.2 adds no names (129 here, same as v0.6.0) and changes no v0.5.0
name or signature: parent re-pin only. The parent pin moves to
`8b87ff529ab3` (`v0.0.0-20261202023614-8b87ff529ab3`), which carries the
GitHub login state adapter fix for eshu#11968 (CreateState now maps the
provider-key, issuer, and client-id hashes, so DB-backed GitHub login
start succeeds instead of failing 503 before any write) and adds-only
migration 404 on top of the v0.6.1 pin. No tag is cut by a PR; see
Versioning.

- Probe follows the pin: the new pin embeds 416 migration ledger rows
  (415 at the v0.6.1 pin, plus adds-only 404 with no modifications). A
  database behind `8b87ff529ab3` probes incompatible for every
  operation, including the eleven v0.5.0 ones, so a host that moves to
  this tag needs core's database at or past that commit first. The
  embedded set matches the live ledger paths exactly at 416 rows.

## v0.7.0

v0.7.0 adds 4 names (129 in the v0.6.2 tag, 133 here), all from the
code-flow read surface, and changes no earlier name or signature. The
parent pin moves to `40ea787acb5d`
(`v0.0.0-20261202141215-40ea787acb5d`), which carries the code-flow
pdg-summary / reaching-def / taint-path mount seams
(eshu-hq/eshu-api#384, #385, #386; core #11972) that this surface
aliases, the hardcoded-secrets and investigation mount seams behind
later code families (core #11975, #11973), the function EXECUTE
grant kind with content probe shapes (core #11979, #11981), and the
fact_records index drops with the retention row-count cache
(core #11984). No tag is cut by a PR; see Versioning.

- Probe follows the pin: the new pin embeds 427 migration ledger rows
  (416 at the v0.6.2 pin, plus adds-only 391-399 and 402-403 with no
  modifications). A database behind `40ea787acb5d` probes incompatible
  for every operation, so a host that moves to this tag needs core's
  database at or past that commit first. The module closure is 1087
  packages at `40ea787acb5d` (1086 at the v0.6.2 pin; the forwarders
  add none). A consumer that keeps a closure golden regenerates it.
- `code.go` adds `CodeFlowDeps` plus `MountCodeFlowPdgSummary`,
  `MountCodeFlowReachingDef`, and `MountCodeFlowTaintPath`, each only
  its own POST /api/v0/code/flow/* route. All three read through the
  cfg-summary admission (`NewCodeFlowReader`, `CodeFlowReadGrants`):
  the read is kind-parameterized over the same tables and columns, so
  one pool and role serve the family and the manifest does not widen.
  Nil-mux, nil-reader 503, backend-failure 500, and observability
  behavior match the cfg-summary mount exactly.

## v0.8.0

v0.8.0 adds 44 names (133 in the v0.7.0 tag, 177 here): the ten remaining code `Deps` aliases, one mount forwarder per merged route (cypher, dead-code, divergence, graph, graph-scan, secrets, investigation, relationships, search, language-query), plus `NewCodeContentReader`, `NewCodeContentRelationshipBuilder`, and `NewCodeHybridRankerFromEnv` (part 1, 37 names, 170 here), plus the lazy shared graph handle (`CodeGraph`, `OpenCodeGraph`), the backend constants (`GraphBackendNeo4j`, `GraphBackendNornicDB`), the content-reader manifest (`CodeContentReadGrants`), and its two grant-kind constants (`AdminMutationPrivilegeExecute`, `AdminMutationObjectFunction`) (part 2, 7 names).
The parent pin moves past `ea84c34ec8` (`v0.0.0-20261202215027-ea84c34ec864`) to the branch commit carrying the `CodeGraph` handle, `ee2db95fe2` (`v0.0.0-20261202222436-ee2db95fe2ec`); the per-file contract lives in `doc.go`, and no tag is cut by a PR (see Versioning). It changes no earlier name or signature.

## v0.8.1 (tagged)

`go/coreserve/v0.8.1` is the annotated tag on merge commit `8de5177c20`
(eshu-hq/eshu#12062). v0.8.1 adds no names (177 here, same as v0.8.0) and changes no v0.8.0
name or signature: parent re-pin only, but the new pin changes behavior
(below). The parent pin moves from the
v0.8.0 branch commit `ee2db95fe2ec` to main commit `6c4ebd579a0a`
(`v0.0.0-20261203190035-6c4ebd579a0a`), which carries migrations 405
through 416 on top of the v0.8.0 pin. `go/apilib` was re-checked at the
pinned commit and stays `v0.5.0`. No tag is cut by a PR; see
Versioning.

- Probe follows the pin: the new pin embeds 439 migration ledger rows
  (427 at the v0.8.0 pin, plus adds-only 405-416 with no
  modifications). A database behind `6c4ebd579a0a` probes incompatible
  for every operation, and one bootstrapped by a newer core probes
  unknown.
- The pin lags main on purpose (see Versioning). Main already carried
  migration 417 (440 ledger rows) when this pin was chosen. The pin was
  chosen to match the ledger of the consumer's QA environment, which had
  439 rows when queried read-only on 2026-12-04. An equal count is not
  proof of the same set: the consumer's boot probe checks the set and the
  checksums.
- `Reader` on a zero `coreserve.CodeGraph{}` now panics; at v0.8.0 it did
  not. The zero value is not usable. An unconfigured host passes a nil
  `*CodeGraph`, whose methods stay safe and whose `Reader` returns a
  literal nil interface. A nil reader does not make every mounted route
  safe: POST /api/v0/code/cypher panics on a valid request with one, at
  v0.8.0 and at this pin.
- Code search ranking changes. `CodeRankerIdentity` moves from v1 to v2,
  BM25 drops the same stopwords from documents and queries, and it keeps
  at most `MaxBodyTerms` (128) distinct body-only terms per document. Result
  order can differ on the code search mounts. A hybrid-order rank walk
  started under v0.8.0 answers 409 after the upgrade, and hybrid-order
  walks that cross versions during a mixed rollout answer 409 too.
- Scoped supply-chain impact reads match `owner_scope_id`. Only where the
  owner is empty do they fall back to the row's earlier scope column
  (`winner_scope_id` on the winners table, `scope_id` on the supports
  table), so a scoped host's results can change in either direction.
- Repository-retirements manifest: 106 rows (104 at v0.8.0). The purge
  now also deletes from `supply_chain_impact_asset_dirty_triggers`
  (migration 410), so the manifest adds column SELECT on
  `asset_scope_id` and table-level DELETE on that table, forty-one
  DELETE rows in all. A host provisioning the writer role adds both rows
  before it moves to this tag. Until then `ProbeAdminMutationSchema` for
  that role answers incompatible with `privilege_missing`, and a host that
  mounts the route anyway gets core's purge denied (SQLSTATE 42501) and a
  500.
- The module closure grows by one package over the v0.8.0 pin,
  `go/internal/storage/postgres/wake`. The forwarders add none. A
  consumer that keeps a closure golden regenerates it.
- That package also runs. Refinalize and recover-generations call it and
  send `pg_notify` inside their transaction when they enqueue projector
  work; if the notify fails, the operation fails. Their roles need
  PostgreSQL's default PUBLIC EXECUTE on `pg_notify`, which no manifest
  row grants. The replay and reopen mounts do not call it.

## Versioning

The parent pin follows the migration ledger of the database the consumer
boots against, not the head of main. `ProbeAdminMutationSchema` answers
incompatible for a database behind the pin and unknown for one that
records a migration the pin does not embed. The pin therefore lags main
on purpose: pinning a main migration that the consumer's database has not
applied would fail the consumer's boot probe.

Tag sequence (coordinator cuts the tag; this branch creates neither tags
nor the PR):

1. This module's parent require pins the pseudo-version of main commit
   `6c4ebd579a0a` (`v0.0.0-20261203190035-6c4ebd579a0a`), which carries
   all eleven mounts, the collector-failure reader, the
   `AuthWiringDeps.ProbeHTTPClient` probe seam, the
   `AuthWiringDeps.LoginHTTPClient` login seam, the code-flow mount
   seams and admission (cfg-summary plus the pdg-summary /
   reaching-def / taint-path trio), the code mounts and the `CodeGraph`
   handle, the eshu#11968 GitHub login state adapter fix, the function
   EXECUTE grant kind with content probe shapes, and 439 migration
   ledger rows, replacing the v0.8.0 pin `ee2db95fe2ec`, so it builds in
   a plain checkout with no workspace
   file. The pinned commit must already be on main; the PR that adds the
   exports carries the re-pin because the module compiles only against
   its pin. The parent module resolves `go/apilib` through a
   `replace` that dependents never see, so this module also requires
   `github.com/eshu-hq/eshu/go/apilib v0.5.0`, the version the pinned
   parent commit's `go.mod` requires, as a direct require because
   `reader.go` returns an apilib type. Without it, `go build` fails on
   undefined `apilibadmin` symbols from a stale `go/apilib`. Re-check the
   apilib version on every parent re-pin.
2. NO parent `go/v*` tag is cut: it would be irreversible and was never
   part of the plan, and no `go/v0.1.0` tag was ever cut for v0.1.0
   either.
3. Tag `coreserve` only as `go/coreserve/vX.Y.Z` (for this change,
   `go/coreserve/v0.8.1`), an annotated tag on the merge commit of the
   PR, cut by the coordinator after the owner agrees. Before the tag,
   compare the pin's migration ledger with the ledger of the database
   the consumer boots against, and diff the pin against main over the
   migrations and the admin packages to record what is left out. A later
   main migration alone is no reason to re-pin. A ledger mismatch with
   the consumer's database means a re-pin PR first, because a tag never
   moves. Consumers add
   `require github.com/eshu-hq/eshu/go/coreserve v0.8.1`. Committed
   `go.mod`/`go.sum` carry NO `replace` directives.

## Verification

```bash
cd go/coreserve && GOWORK=off go build ./... && GOWORK=off go vet ./... && GOWORK=off go test -race ./... -count=1
cd go && go test ./internal/core/auth/... ./internal/core/admin/mutation/... ./internal/query/... ./cmd/core-api/... -count=1
```

`rg -n replace go/coreserve/go.mod` must print nothing in the committed
tree. TestBoundedConnectorLive (in `postgres_test.go`) needs only
`ESHU_POSTGRES_DSN` pointing at a password-auth PostgreSQL; it skips
without the DSN and never checks the migration ledger. The live tests in
`mutation_postgres_test.go`, `replay_postgres_test.go`,
`collector_failure_postgres_test.go`, `code_postgres_test.go`,
`recovery_postgres_test.go`, and
`header_keyed_postgres_test.go` need `ESHU_POSTGRES_DSN` pointing at
a database bootstrapped by core at the pinned commit and
ESHU_POSTGRES_DISPOSABLE=1; each fails, not skips, when the migration
ledger is missing. The eshu-api consumer
(`coreserveconsumer`) turns green only post-tag; it is not claimed in
this step.

### Live consumer gate in CI

CI runs the live tests in the ruleset-required `go-core` job. The
`ci-go-core` composite action has an unconditional step that runs
`scripts/run-coreserve-live-consumer.sh`. The runner:

1. Refuses inherited PG* environment variables.
2. Pulls the digest-pinned `postgres-alpine` mirror named in
   `specs/ci-images.v1.json` (PostgreSQL 18, three attempts) and starts an
   owned container: labels plus a random token, tmpfs data, an ephemeral
   loopback port, and password (scram) auth.
3. Creates a fresh database and bootstraps it by running
   `internal/corebootstrap` with `-disposable` from this module with the
   workspace off and read-only modules. That applies
   `postgres.ApplyBootstrap` from the parent version `go.mod` pins. It
   then requires `eshu_schema_migrations` to hold rows.
4. Runs `go test -json -count=1 -timeout=4m .` for this package with
   `ESHU_POSTGRES_DSN` and the disposable opt-in set to 1.
5. Accounts the events in `scripts/lib/coreserve_live_consumer.py`. The
   expected set is every func Test...Live( declaration in this directory's
   `*_test.go`. Each must pass exactly once, no test or subtest may skip
   or fail, and the package must pass.
6. Prints one summary line, for example
   `coreserve-live-consumer: 6/6 live tests passed, 0 skipped, parent=<version>, migrations=<rows>, postgres=18.7, elapsed=<s>s`,
   and always removes its own container (never one it does not own).
7. Only after that line, runs core's whole admin mutation package from the
   parent module on the same fixture with the `/postgres` admin DSN,
   accounts it the same fail-closed way, and prints an
   `admin-mutation-live:` summary line (see
   `go/internal/core/admin/mutation/README.md`).

A new DSN-gated test joins the gate by its Test...Live name alone; a
Test...Live declared in a subdirectory fails the inventory closed because
the runner executes only this top-level package. Any
test in this package that skips on the fixture for any reason, DSN-gated
or hermetic, fails `go-core` by design. The plain `go test`
step in the same job still runs without a DSN, so the live tests skip
there; only the live consumer step counts them. The hermetic runner test
`scripts/test-run-coreserve-live-consumer.sh` (registry gate
`coreserve-live-consumer`) drives the skip, omit, duplicate, fail,
build-failure, malformed-event, bootstrap, pull-retry, PG* refusal, and
container-ownership paths with fake `docker` and `go`, checks the password
never reaches argv or output, and checks the step stays unconditional. Run the real thing locally with Docker:

```bash
bash scripts/run-coreserve-live-consumer.sh coreserve-local
```
