# go/coreserve — versioned shared auth serving library

Nested module `github.com/eshu-hq/eshu/go/coreserve` (eshu-hq/eshu#11618):
the core serving seam (`CoreServeDeps`, `CoreAuthWiring`,
`NewCoreServeMux` plus the auth-family handler and field types) as
identity aliases over `go/internal/query`, plus (v0.2.0) the auth
builders as one-line forwarders over `go/internal/core/auth`, so eshu-api
and core-api consume the same implementation and exactly one binary
computes a given auth family.

- No copied query tree, no conversion layer, no per-leaf handler forks.
  Aliases and one-line forwarders only, no logic (except the thin
  delegation wrappers in `ask.go`, `service_intelligence.go`, and
  `report_bundle.go`).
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
  migration function: external callers leave `ComponentPolicy` and
  `ExtraMounts` zero (and either pass `BuildAsk(...).NarrationPosture()`
  to `CoreServeDeps.NarrationPosture` or leave it nil), and exactly one
  binary (core-api) runs startup writes and the refresh.
- The OIDC rate limiter is per process, so each binary has its own budget,
  and traces use the `otel` global tracer.

## v0.3.0 (tagged)

The v0.3.0 surface (the bounded Postgres connector, the first admin
mutation mounts, the collector-failure reader, the schema probe, and the
shared-principal context) is in [release-v0.3.0.md](release-v0.3.0.md).

## v0.4.0 (tagged)

The v0.4.0 and v0.4.1 surface (six more admin mutation operations, the
provider connection-test probe client, and the re-pin to `ff8dd3c7b7a7`)
is in [release-v0.4.0.md](release-v0.4.0.md).

## v0.5.0 (tagged)

The v0.5.0 surface (the repository-retirement operation, sequence grants,
and the re-pin to `9673ef548772`) is in [release-v0.5.0.md](release-v0.5.0.md).

## v0.6.0 – v0.6.2 (tagged)

The v0.6.0 through v0.6.2 surface (the code-flow cfg-summary read mount, the OIDC/GitHub login HTTP client seam, and the re-pins through `8b87ff529ab3`) is in [release-v0.6.0.md](release-v0.6.0.md).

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

## v0.8.2 (tagged)

`go/coreserve/v0.8.2` is the annotated tag on merge commit `d798d26acc`
(eshu-hq/eshu#12140). v0.8.2 adds no names (177 here, same as v0.8.1) and changes no v0.8.1
name or signature: parent re-pin only, but the new pin changes grants and
behavior (below). The parent pin moves from main commit `6c4ebd579a0a`
to main commit `96d23482bb2d` (`v0.0.0-20261204204624-96d23482bb2d`).
`go/apilib` was re-checked at the pinned commit and stays `v0.5.0`, and
the indirect `eshu-sdk/factschema` require does not move. No tag is cut
by a PR; see Versioning.

- Probe follows the pin: the new pin embeds 446 migration ledger rows
  (439 at the v0.8.1 pin, plus adds-only 417-423 with no
  modifications). The pin was chosen to match the 446-row ledger of the
  consumer's database; main had no later migration when it was chosen.
  A database behind `96d23482bb2d` probes incompatible for every
  operation, and one bootstrapped by a newer core probes unknown.
- Refinalize and recover-generations keep `attempt_count`, the projector
  claim fence (eshu-hq/eshu#11185). The re-enqueue no longer resets it
  to 0. It sets `replay_attempt_baseline` to the kept count and zeroes
  the refund counters, so the row still gets a new row's retry budget. A
  projector worker that still holds the re-enqueued row is displaced, and
  its next heartbeat, fail, or ack is refused.
- Refinalize and recover-generations manifests: the row counts stay 18
  and 21, but one column moves in the `fact_work_items` rows. SELECT
  gains `attempt_count` and UPDATE loses it. A host provisioning either
  role grants SELECT on `fact_work_items.attempt_count` before it moves
  to this tag. Until then `ProbeAdminMutationSchema` for that role
  answers incompatible with `privilege_missing`. The probe does not
  report the UPDATE on `attempt_count` that is now surplus. Revoke it
  only after no v0.8.1 instance runs and rollback to v0.8.1 is ruled
  out: v0.8.1 still writes that column.
- `postgres.store.error` from `NewBoundedConnector` no longer carries
  driver text that can echo a bound value (eshu-hq/eshu#12068). A
  SQLSTATE class 22 message is withheld, and a failure that is neither a
  server error nor a connect error names its Go error types instead of
  its text. Log levels move too: a connect failure that did not time out
  is ERROR even for class 22 or 23. A statement that fails client-side,
  such as an argument pgx cannot encode, is WARN; a lost connection
  stays ERROR.
- `coreserve.Instruments`, an alias of core's `telemetry.Instruments`,
  gains 11 exported fields and 6 methods that record to them, and
  `NewInstruments` registers 11 more
  instruments on the host's meter provider: five
  `eshu_dp_relationship_reference_key_backfill_*`, four
  `eshu_dp_supply_chain_impact_owner_scope_fill_*`,
  `eshu_dp_advisory_group_projection_watermark_sweep_holds_total`, and
  `eshu_dp_projector_delta_base_missing_reindex_total`. No coreserve
  mount records them.
- `NewCoreServeMux` serves core's changed IaC routes. POST
  /api/v0/iac/dead answers 400 for a body over 1 MiB or more than 10
  repository selectors, and 422 when its content fallback needs more
  than 128 MiB of file content. POST
  /api/v0/iac/terraform-import-plan/candidates accepts an
  `aws:<account>:<region>` scope with an optional non-empty fourth part.
  At v0.8.1 it needed at least four parts; now a scope with five or more
  parts, or an empty account or region, yields no import scope.
- The module closure holds at 1092 packages at both pins, counted by
  `go list -deps ./...` in this module with the workspace off. Package contents changed, so a
  consumer that keeps a content-keyed closure golden regenerates it.

## v0.9.0 (tagged)

`go/coreserve/v0.9.0` is the annotated tag on merge commit `9caf0fef07`
(eshu-hq/eshu#12176). v0.9.0 adds 12 names (177 in the v0.8.2 tag, 189 here) and changes no
earlier name or signature. The parent pin moves from main commit
`96d23482bb2d` to main commit `2a7f38a1b7d7`
(`v0.0.0-20261205165236-2a7f38a1b7d7`). `go/apilib` stays `v0.5.0`, and
committed `go.mod`/`go.sum` carry no `replace` directives.

- `cli_support.go`: `MountServiceReportCompose(mux *http.ServeMux) error`
  is a one-line identity forwarder to
  `go/internal/cli/support.MountServiceReportCompose(mux)`, registering
  ONLY `POST /api/v0/service/report/compose` on `mux` (`GET` answers
  405; the other CLI-support routes plus `/readyz` and
  `/api/v0/surface-inventory` stay 404). A nil `mux` returns core's
  non-nil error and registers nothing; mounting twice on one `mux`
  panics. Request contract is a pure function of the request body (no
  SQL, graph, collector, or queue reads, and no auth guard of its own):
  strictly decodes one JSON object (`dossier` required; optional `truth`,
  `supply_chain`, `supply_chain_truth`), answers 400 on missing `dossier`,
  unknown fields, or trailing JSON values, answers 413 past 1 MiB, and
  negotiates plain JSON or `application/eshu.envelope+json` via `Accept`.
- `ask.go`: exports `AskDeps`, `AskResult`, and `BuildAsk` for
  `POST /api/v0/ask` (eshu-hq/eshu-api#338). `BuildAsk` delegates to
  `go/internal/askwiring`, installs the derived narration posture via
  `SetPosture` internally, and mounts `ask.Handler` on a dedicated
  `*http.ServeMux` (405 on non-POST, 404 on trailing slash or foreign
  paths). `AskResult.NarrationPosture()` assigns directly to
  `CoreServeDeps.NarrationPosture`.
- `packet_render.go`: `MountInvestigationPacketRender(mux *http.ServeMux) error`
  is a one-line identity forwarder to
  `go/internal/cli/support/packet/render.Mount(mux)`, registering ONLY
  `POST /api/v0/investigation/packet/render` on `mux` (`GET` answers
  405; sibling CLI-support and query routes stay 404). Pure function of
  the request body: strict single-object JSON decode requiring
  `packet.packet_id`, `> 1 MiB` -> `413`, unknown fields / trailing
  values / invalid format -> `400`, raw JSON/Markdown/HTML output.
- `metrics.go`: adds `MetricPoint`, `MetricsRangeQuery`,
  `PrometheusMetricsTimeSeriesConfig`,
  `NewPrometheusMetricsTimeSeriesSource`,
  `ResolvePrometheusMetricsTimeSeriesConfigFromEnv`,
  `NewPrometheusMetricsTimeSeriesSourceFromEnv`, and
  `NewPrometheusMetricsTimeSeriesSourceFromEnvWithClient` over
  `go/internal/query/metrics` and `go/internal/metrics/env` so a host
  can wire `CoreServeDeps.Metrics` for `GET /api/v0/metrics/timeseries`
  using its own HTTP client/TLS/redirect/SSRF policy.
- Probe follows the pin: the new pin embeds 447 migration ledger rows
  (446 at `v0.8.2`, plus adds-only migration 424,
  `424_container_image_identity_current_support_facts_index_anchored.sql`,
  with no modifications). A database behind `2a7f38a1b7d7` probes
  incompatible for every operation, and one bootstrapped by a newer core
  probes unknown.
- Observability: pure delegation; no new metric, span, log, status
  field, or env var is defined.
- Module closure grows from 1092 at `v0.8.2` to 1145 packages
  (`GOWORK=off go list -deps .`, or 1147 with `go list -deps ./...`), adding
  `go/internal/askwiring`,
  `go/internal/ask/{catalog,engine,governance,provider}`, the
  `go/internal/mcp*` tree, `go/internal/payloadusage`,
  `go/internal/cli/support`, `go/internal/cli/support/packet/render`,
  `go/internal/metrics/env`, `go/internal/serviceintel`,
  `go/internal/reportbundle`, `go/internal/answerquality`,
  `go/internal/answernarration`, and `go/internal/replay` (0 new
  third-party modules; excludes `go/internal/ask/sandbox`).

## v0.9.1 (tagged)

`go/coreserve/v0.9.1` is the annotated tag on merge commit `acee2affaf`
(eshu-hq/eshu#12191). v0.9.1 adds no names (189 here, same as `v0.9.0`)
and changes no `v0.9.0` name or signature: parent re-pin only, carrying
the runtime behavior changes below. The parent pin moves from main commit
`2a7f38a1b7d7` to main commit `4670f146b535`
(`v0.0.0-20261205232949-4670f146b535`). `go/apilib` stays `v0.5.0`;
committed `go.mod`/`go.sum` carry no `replace` directives.

- Probe follows the pin: the new pin embeds 449 migration ledger rows
  (447 at `v0.9.0`, plus adds-only migrations 425,
  `425_container_image_identity_scope_state_last_set_idx.sql`, and 426,
  `426_advisory_catalog_rollup_fact_kind_capture.sql`, with no
  modifications). Admin mutation and reader grant manifests are unchanged.
  A database behind `4670f146b535` probes incompatible for every
  operation, and one bootstrapped by a newer core probes unknown.
- Content search wiring (`#12171`, `#12043`, `#12069`): `NewCoreServeMux`
  parses `ESHU_CONTENT_SEARCH_BUDGET_MS` via `CoreServeDeps.Getenv`
  (defaulting when unset or when `Getenv` is nil, and failing closed with
  an error on invalid values), threads `CoreServeDeps.Logger` into
  unscoped search and `scoped_search_context_deadline` warning logs, and
  redacts snippet re-read errors on spans into a closed `error_class`
  plus validated SQLSTATE.
- IaC dead-code bounds & budget (`#12175`, `#12182`, `#12052`–`#12054`,
  `#12145`): `POST /api/v0/iac/dead` batches fallback content reads,
  honors request context cancellation in reachability analysis, and fails
  closed with HTTP 422 when fallback content exceeds 10,000 files per
  repository instead of silently truncating.
- Regional AWS scopes (`#12180`, `#12045`): IaC management access,
  replatforming selectors, and runtime drift reads accept 3-part
  `aws:<account>:<region>` scopes alongside existing 4-part scopes.
- Background/storage fixes carried by the pin (`#12169`, `#12172`,
  `#12183`, `#12186`, `#12189`): bounded `cmd/core-api` primary Postgres
  pool via `runtime.OpenBoundedPostgres` (external consumers already wrap
  their own pools via `NewBoundedConnector`), container-image support
  dedup/GC, advisory rollup fact-kind dirty capture, repository freshness
  JIT avoidance, and generation retention predrain fencing.
- Module closure holds at 1145 packages (`GOWORK=off go list -deps .`, or
  1147 with `go list -deps ./...`), with 0 new third-party modules.

## v0.9.2 (tag pending)

v0.9.2 adds 4 names over `v0.9.1` (189 in `v0.9.1`, 193 here) and changes
no earlier name or signature, keeping the `4670f146b535` parent pin and
`go/apilib v0.5.0` without re-pinning core. No tag is cut by a PR; see
Versioning.

- `service_intelligence.go`: exports `ServiceIntelligenceReportDeps` and
  `MountServiceIntelligenceReport(mux, deps) error` (`eshu-hq/eshu-api#280`),
  registering only `GET /api/v0/services/{service_name}/intelligence-report`
  over `serviceintelhttp.ReportHandler` and `entity.Handler` 1:1 with
  `core-api` (`DB` backs entity + incidents; optional `SupplyChainDB` backs
  impact aggregates with explicit `ReadImpactFromWinners`, defaulting to `DB`
  when nil; nil pools keep DB-backed sources nil; `GraphBackend` is preserved;
  `Profile` defaults to production; `Logger` defaults to `slog.Default()`).
  Nil `mux`, nil `deps.Graph`, or invalid `ESHU_CONTENT_SEARCH_BUDGET_MS`
  fails closed registering nothing; duplicate mount panics. Adds no auth
  middleware: callers MUST authenticate first and attach an `AuthContext`
  (`ContextWithSharedAuthContext` or resolved principal), because absent
  `AuthContext` runs unscoped (`AllScopes`).
- `report_bundle.go`: exports `MountReportBundleCapture(mux) error`
  (`eshu-hq/eshu-api#438`) and `MountReportBundleValidate(mux) error`
  (`eshu-hq/eshu-api#439`). Each delegates to core's
  `(&support.Handlers{}).Mount` on a private inner `*http.ServeMux` and
  registers ONLY its exact POST route (`POST /api/v0/report/bundle/capture`
  or `POST /api/v0/report/bundle/validate`; `GET` answers 405 with
  `Allow: POST`; sibling CLI-support and query routes stay 404). Pure
  functions of the request body (no SQL, graph, auth middleware, or
  telemetry): strict single-object JSON decode (400 on empty/malformed/
  unknown fields/trailing values/missing required fields), 413 past 8 MiB
  (capture) or 1 MiB (validate), 422 on capture credential/gate refusal
  without echoing secrets, 200 `{valid, message}` verdict on validate, and
  `Accept` negotiation between plain JSON and
  `application/eshu.envelope+json`. Nil `mux` fails closed registering
  nothing; duplicate mount panics.
- Module closure grows from 1145 at `v0.9.1` to 1146 packages
  (`GOWORK=off go list -deps .`, or 1148 with `go list -deps ./...`),
  adding `go/internal/serviceintelhttp` with 0 new third-party modules
  (`report_bundle.go` adds 0 packages).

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
   `4670f146b535` (`v0.0.0-20261205232949-4670f146b535`), which supplies
   the internal packages that every mount imports — all eleven admin
   mutations, the collector-failure reader, the
   `AuthWiringDeps.ProbeHTTPClient` and `LoginHTTPClient` seams, the
   code-flow mount seams and admission, the code mounts and `CodeGraph`
   handle, the eshu#11968 GitHub login state fix, function EXECUTE grants
   and content probe shapes, `go/internal/cli/support` (backing
   `MountServiceReportCompose`, `MountReportBundleCapture`, and
   `MountReportBundleValidate`), `BuildAsk`,
   `MountInvestigationPacketRender`, the Prometheus metrics builders,
   `go/internal/serviceintelhttp` (backing `MountServiceIntelligenceReport`),
   and 449 migration ledger rows (replacing the v0.9.0 pin `2a7f38a1b7d7`),
   so it builds in a plain checkout with no workspace file. The pinned
   commit must already be on main; a PR that adds exports over already-pinned
   internal packages (as `v0.9.2` does) needs no re-pin, whereas a PR that
   imports newly added internal packages carries the re-pin. The parent
   module resolves `go/apilib` through a `replace` that dependents never
   see, so this module also requires `github.com/eshu-hq/eshu/go/apilib v0.5.0`,
   the version the pinned parent commit's `go.mod` requires, as a direct
   require because `reader.go` returns an apilib type. Without it, `go build`
   fails on undefined `apilibadmin` symbols from a stale `go/apilib`.
   Re-check the apilib version on every parent re-pin.
2. NO parent `go/v*` tag is cut: it would be irreversible and was never
   part of the plan, and no `go/v0.1.0` tag was ever cut for v0.1.0
   either.
3. Tag `coreserve` only as `go/coreserve/vX.Y.Z` (for this change,
   `go/coreserve/v0.9.2`), an annotated tag on the merge commit of the
   PR, cut by the coordinator after the owner agrees. Before the tag,
   compare the pin's migration ledger with the ledger of the database
   the consumer boots against, and diff the pin against main over the
   migrations and the admin packages to record what is left out. A later
   main migration alone is no reason to re-pin. A ledger mismatch with
   the consumer's database means a re-pin PR first, because a tag never
   moves. Consumers add
   `require github.com/eshu-hq/eshu/go/coreserve v0.9.2`. Committed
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
