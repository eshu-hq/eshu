# go/coreserve v0.9.0 – v0.9.15 (tagged)

Moved out of [README.md](README.md) to keep that file under 500 lines.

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

## v0.9.2 (tagged)

`go/coreserve/v0.9.2` is the annotated tag on merge commit `8be9c8f69c`
(eshu-hq/eshu#12193). v0.9.2 adds 4 names over `v0.9.1` (189 in `v0.9.1`,
193 here) and changes no earlier name or signature, keeping the
`4670f146b535` parent pin and `go/apilib v0.5.0` without re-pinning core.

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

## v0.9.3 (tagged)

`go/coreserve/v0.9.3` is the annotated tag on merge commit `24e44226c9`
(eshu-hq/eshu#12200). v0.9.3 adds no names (193 here, same as `v0.9.2`) and changes no earlier
name or signature: parent re-pin only, carrying the runtime, query, and
storage fixes below. The parent pin moves from main commit `4670f146b535`
to main commit `17d640193f8d` (`v0.0.0-20261206054943-17d640193f8d`).
`go/apilib` was re-checked at the pinned commit and stays `v0.5.0`;
committed `go.mod`/`go.sum` carry no `replace` directives.

- Probe follows the pin: the new pin embeds 449 migration ledger rows
  (unchanged from `v0.9.1`/`v0.9.2`; zero migrations added or modified).
  Admin mutation and reader grant manifests are unchanged. A database
  behind `17d640193f8d` probes incompatible for every operation, and one
  bootstrapped by a newer core probes unknown.
- Streaming dead-IaC reachability & narrow content queries (`#12198`):
  `POST /api/v0/iac/dead` streams fallback file analysis incrementally via
  `iacreachability.StreamAnalyzer` without retaining `File.Content` across
  batches, and adds index-only `ListPathsStatement` (`ListRepoFilePaths`)
  plus 2-column `GetFileBodiesStatement` (`GetFileBodies`) with fallback
  compatibility for existing `ContentStore` implementations.
- Readiness advisory query plan (`#12196`, `#12192`): splits
  `vulnerability_advisory` in `ListReadinessQuery` into a materialized
  `target_advisory_packages` CTE and four disjoint index-anchored
  `UNION ALL` arms (CVE lookup, 5-kind package lookup,
  `vulnerability.affected_package` lookup, and unanchored fallback), with
  zero migrations.
- Producer activation lock order (`#12195`, `#11923`): aligns
  `SettleClaimedProducerActivation` with L1/L2 lock ordering (canonical
  consumer-domain order, ascending byte-ordered work-item IDs, and
  hoisting `DELETE FROM aws_drift_reopen_fingerprints` after all drift
  `fact_work_items` reopens complete) to avoid 40P01 deadlock cycles.
- Module closure holds at 1146 packages (`GOWORK=off go list -deps .`, or
  1148 with `go list -deps ./...`), with 0 new third-party modules.

## v0.9.4 (tagged)

v0.9.4 adds 2 names over `v0.9.3` (193 in `v0.9.3`, 195 here; `#12215`) and
changes no earlier name or signature, and moves the parent pin from main commit
`17d640193f8d` to main commit `31b6dc7a9fb7`
(`v0.0.0-20261206140145-31b6dc7a9fb7`). `go/apilib` was re-checked at the
pinned commit and stays `v0.5.0`; committed `go.mod`/`go.sum` carry no
`replace` directives. No tag is cut by a PR; see Versioning.

- `answer_quality.go`: exports `MountAnswerQualityScore(mux *http.ServeMux) error`.
  Delegates to core's `(&support.Handlers{}).Mount` on a private inner
  `*http.ServeMux` and registers ONLY `POST /api/v0/answer-quality/score`
  (`GET` answers 405 with `Allow: POST`; sibling CLI-support routes such as
  `POST /api/v0/service/report/compose`, report bundle routes, packet render,
  `/readyz`, and `/api/v0/surface-inventory` stay 404). Pure function of the
  request body (zero DB, graph, auth middleware, or telemetry additions):
  strict single-object JSON decode (400 on empty/malformed/invalid evidence,
  unknown fields, or trailing values), 413 past 1 MiB, 200 scored verdict,
  and `Accept` negotiation between plain JSON and
  `application/eshu.envelope+json`. Nil `mux` returns a non-nil error and
  registers nothing; mounting twice on one `mux` panics.
- `auth.go`: exports `WrapCoreAuth(next http.Handler, deps CoreServeDeps) http.Handler`,
  a one-line identity forwarder to `query.WrapCoreAuth(next, deps)`. Wraps
  any standalone handler or mux in core's production auth middleware chain
  (shared API key, `ScopedTokenResolver`, `BrowserSessionResolver`,
  `AuthEnforcementConfigured`, `GovernanceAudit`, `Governance` route policy,
  and public path bypass including `/health` and `/readyz`).
- Probe follows the pin: the new pin embeds 456 migration ledger rows (449 at
  `v0.9.3`, plus adds-only migrations 427 through 433, ending at
  `433_fact_work_items_supply_chain_stage2b1_backfill_active_idx.sql`, with no
  modifications). Admin mutation and reader grant manifests are unchanged. A
  database behind `31b6dc7a9fb7` probes incompatible for every operation, and
  one bootstrapped by a newer core probes unknown.
- Live `KubernetesNamespace` environment attribution (`#12203`, `#12160`):
  attributes supply-chain impact environments from live `KubernetesNamespace`
  facts via bounded LATERAL digest lookups and empty-environment generic plan
  short-circuiting (migrations 427–428).
- Default-on winners read (`#12199`, `#12095`): defaults
  `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ` to `true` when unset or
  whitespace-only, wires `AdvisoryEvidence` to
  `NewPostgresEvidenceStoreWithReadModel`, and emits a once-per-process
  startup WARN when explicitly disabled.
- Stage 2B-1 catalog/asset indexes & asset-owned evaluation (`#12213`,
  `#11943`): adds catalog/asset key index tables and Stage 2B-1 backfill
  indexes (migrations 429–433), asset-owned evaluation, winners contract v11,
  and default-false cutover flags
  (`ESHU_SUPPLY_CHAIN_IMPACT_ASSET_INDEX_BACKFILL_ENABLED`,
  `ESHU_SUPPLY_CHAIN_IMPACT_ASSET_OWNED_EVALUATION_ENABLED`, and fail-closed
  `ESHU_SUPPLY_CHAIN_IMPACT_VULN_INTEL_CUTOVER_ENABLED`).
- Module closure holds at 1146 packages (`GOWORK=off go list -deps .`, or
  1148 with `go list -deps ./...`), with 0 new packages and 0 new third-party
  modules.

## v0.9.5 (re-pin)

Parent re-pin to main commit `828c009e9af9`
(`v0.0.0-20261206184725-828c009e9af9`), keeping the exact 195 exported names,
`go/apilib v0.5.0`, exact 456 migration ledger rows (zero schema migrations
added), unchanged admin/reader grant manifests, and 0 new third-party modules:

- **Scoped-caller incident reads (#11852, #11853, #11871, #11877; #12243):**
  pre-LIMIT SQL grant filtering and unified scope-grant authorizer/anchor
  selection so scoped callers do not lose authorized incident results or
  review-stage evidence.
- **Auth, SAML, and OIDC bearer hardening (#11863, #11802, #11945; #12245):**
  SAML non-admin ACS closes its cursor before nested role and grant queries so
  single-connection pools never deadlock; PG identity-store connect outages
  classify as retryable 503 (`ErrIdentityStoreUnavailable`) instead of 401;
  `ScopedTokenDeps.HTTPClient` injects the OIDC bearer discovery/JWKS client
  and fails closed at startup if `DB` or `HTTPClient` is nil when
  `ESHU_AUTH_RESOURCE_URI` is set (never falling back to `http.DefaultClient`).
- **Content range panic and store-audit census (#12041, #11960; #12240):**
  `GetFileLines` guards `endLine < startLine` (returning empty `Content` with
  `LineCount: 0` instead of panicking), and the store-audit census walks
  non-first `FROM` comma items behind recognized non-store SQL sources.
- **Admin mutations and replay-ledger metrics (#11949, #11778, #11779; #12246):**
  bounded retirement 409/resume proofs, atomic single-tx keyed backfill mapping
  unknown `scope_id`/`generation_id` FK `23503` to 404 without stranding
  `in_progress` ledger keys, and `eshu_dp_admin_replay_ledger_outcomes_total`
  across all eight ledger-backed admin operations.

## v0.9.6 (re-pin)

Parent re-pin to main commit `097414b9d2f8`
(`v0.0.0-20261207000314-097414b9d2f8`), keeping the exact 195 exported names,
`go/apilib v0.5.0` (verified unchanged in `097414b9d2f8`), unchanged
admin/reader grant manifests, and 0 new third-party modules:

- **Code-reader schema-probe shapes (#12261):** populates all 44 missing
  canonical column shapes (`253 -> 297`) in `shapes_generated.go` covering
  `CodeFlowReadGrants()` and `CodeContentReadGrants()`, unblocking live
  `ProbeAdminMutationSchema` boot checks for the `code-flow` and `code-content`
  reader roles.
- **Migration ledger (`456 -> 465` rows, +9):** embeds migrations `400`, `401`,
  and `434`–`440`. A database behind `097414b9d2f8` probes
  `AdminMutationSchemaIncompatible` (`AdminMutationFindingMigrationMissing`), so
  any host moving to `go/coreserve/v0.9.6` must migrate core's database to
  `097414b9d2f8` before or alongside booting `v0.9.6`.

## v0.9.7 (re-pin)

Parent re-pin to main commit `db6deb4e5fa1` (`v0.0.0-20261207114903-db6deb4e5fa1`),
keeping the exact 195 exported names, `go/apilib v0.5.0`, unchanged grant
manifests, and 0 new third-party modules:

- **Degraded nil-keyring startup without a DEK (#12273):** an unset
  `ESHU_AUTH_SECRET_ENC_KEY(_FILE)` builds wiring with no error and the host
  starts degraded (provider-config secret writes, TOTP, and DB-backed
  OIDC/GitHub/SAML login fail closed until a DEK is set; env-file providers keep
  working). A malformed DEK still fails with `configure provider secret keyring`;
  only core-api's unexported generated-mode seed still needs a DEK.
- **Strict JSON request decoding (#12278):** admin and query-route decoders fail
  closed with 400 on unknown fields and trailing data.
- **Migration ledger (`465 -> 471` rows, +6):** embeds migrations `441`–`446`
  (tfstate multicloud/ECS indexes, AWS target-key/scope indexes, and vuln-intel
  `workflow_runs` index; #12267, #12271, #12288). A database behind `db6deb4e5fa1`
  probes `AdminMutationSchemaIncompatible`, so core's database must migrate to
  `db6deb4e5fa1` before or alongside booting `v0.9.7`.
- **`go/apilib` stays `v0.5.0`:** main carries untagged apilib changes since
  `v0.5.0` (#12272, #12278), so the require stays at the newest published tag.

## v0.9.8 (tagged)

`go/coreserve/v0.9.8` is the annotated tag on merge commit `32db02a827`
(eshu-hq/eshu#12352). Parent re-pin to main commit `887822079957`
(`v0.0.0-20261207181353-887822079957`), keeping the exact 195 exported names,
`go/apilib v0.5.0`, unchanged grant manifests, and 0 new third-party modules:

- **Multi-cloud DNS record serving (#12224):** materializes AWS, GCP, and
  Azure DNS records into the bounded `dns_records_current` read model
  (migration `448`) and serves `GET /api/v0/cloud/dns-records` with keyset
  pagination, active-generation filtering, and scoped-grant enforcement.
- **Enriched cloud/IaC resource listing (#12269, #12223):** extends
  `GET /api/v0/cloud/resources` with service-kind, state, management-origin,
  owning-repo, and `q` filters over the trigram owner-search index (migration
  `447`), adds `GET /api/v0/cloud/resources/summary`, and hydrates
  `GET /api/v0/iac/resources` with module source/version and state-resource
  kinds.
- **Advisory-evidence detail projection (#12331):** adds
  `detail=summary|handles|full` projection to `list_advisory_evidence`,
  so default MCP pages stay within the response byte budget (HTTP defaults
  to `full`).
- **Migration ledger (`471 -> 475` rows, +4):** embeds migrations `447`–`450`
  (cloud owner-search trigram index, DNS records read model, widened
  cross-scope completion consumer index with the superseded `v2` index
  dropped; #12223, #12224). A database behind `887822079957` probes
  `AdminMutationSchemaIncompatible`, so core's database must migrate to
  `887822079957` before or alongside booting `v0.9.8`.
- **`go/apilib` stays `v0.5.0`:** main carries untagged apilib changes since
  `v0.5.0` (#12272, #12278) with no further `go/apilib` change in this pin
  range, so the require stays at the newest published tag.

## v0.9.9 (tagged)

`go/coreserve/v0.9.9` is the annotated tag on merge commit `9f4dc03f25`
(eshu-hq/eshu#12353). Parent re-pin from `887822079957` to `b0ace498de8c`
(`v0.0.0-20261207193737-b0ace498de8c`, 476 migration rows, +1: `451`), adding
dynamic `RouteWinners` SQL (#12313, #12338), `search_file_content` trigram
prefilter/unordered fast path (`ContentSearchReadAdmission` `v0 -> v1`; #12314,
#12337), and `CloudResource` parity in `resolve_entity` (#12315, #12334), with
exact 195 exported names, `go/apilib v0.5.0`, unchanged grants, and 0 new
third-party modules.

## v0.9.10 (tagged)

`go/coreserve/v0.9.10` is the annotated tag on merge commit `78eccdffaf`
(eshu-hq/eshu#12369). Parent re-pin from `b0ace498de8c` to `9f4dc03f254b`
(`v0.0.0-20261207234405-9f4dc03f254b`, 477 migration rows, +1: `452`), adding
index-ordered `CloudResource` seeks (#12363), Terraform catalog declarations
(#12225, #12342), KEV/reachability filters (#12350), and Cloudflare/Ansible/Packer
registry support, with exact 195 exported names, `go/apilib v0.5.0`, unchanged
grants, and 0 new third-party modules.

## v0.9.11 (tagged)

`go/coreserve/v0.9.11` is the annotated tag on merge commit `bb7afe814e`
(eshu-hq/eshu#12392). Parent re-pin from `9f4dc03f254b` to `fe7412f880ed`
(`v0.0.0-20261208055543-fe7412f880ed`, 486 migration rows, +9: `453`–`461`),
adding deployed-infrastructure tracing (#12222, #12368), deployment-config
inventory (#12308, #12357), Phase 2 correlation/SSM/VPC/GLAD removal (#12354–#12391),
exact 195 exported names, `go/apilib v0.5.0`, unchanged grants, and 0 new modules.

## v0.9.12 (tagged)

`go/coreserve/v0.9.12` is the annotated tag on merge commit `df64f3773b67`
(eshu-hq/eshu#12399). Parent re-pin from `fe7412f880ed` to `b6c9244e4a0b`
(`v0.0.0-20261208100949-b6c9244e4a0b`, 490 migration rows, +4: `462`–`465`),
enabling Cloudflare inventory/DNS (#12303, #12372) and mounting graph-only
`GET /api/v0/security/toxic-combinations` and `POST /api/v0/impact/host-blast-radius`
(#12306, #12396), with exact 195 exported names, `go/apilib v0.5.0`, unchanged
grants, and 0 new third-party modules.

## v0.9.13 (tagged)

`go/coreserve/v0.9.13` is the annotated tag on merge commit `01cf9e92ad48`
(eshu-hq/eshu#12411). Parent re-pin from `b6c9244e4a0b` to `9759df51a618`
(`v0.0.0-20261208233242-9759df51a618`, 490 migration rows, +0), mounting
graph-only `GET /api/v0/security/findings` and adding the 7th
`active_security_findings` section to `POST /api/v0/impact/host-blast-radius`
(#12405, #12406), with exact 195 exported names, `go/apilib v0.5.0`, unchanged
grants, and 0 new third-party modules.

## v0.9.14 (tagged)

`go/coreserve/v0.9.14` is the annotated tag on merge commit `9cca049a9c6d`
(eshu-hq/eshu#12435). Parent re-pin from `9759df51a618` to `5bbb7e7a89bd`
(`v0.0.0-20261209170812-5bbb7e7a89bd`, 498 migration rows, +8: `466`–`473`),
adding canonical pagination (#12416), findings summary and CVE correlation
(#12417), DevSecOps posture and top-remediation routes (#12418), live
Kubernetes reads (#12232), and cloud-count/coverage/reconciler updates (#12419,
#12420, #12427–#12429), updating `repository_retirements` admin grants
(`106 -> 108` rows for `repository_content_coverage_summaries`), with exact 195
exported names, `go/apilib v0.5.0`, unchanged reader grants, and 0 new
third-party modules.

## v0.9.15 (tagged)

Re-pinned `5bbb7e7a89bd -> a785f747707b` (`500` migration rows: `474`–`475`),
adding observability/PagerDuty/incident read models (#12235, #12440), CVE
correlation batching/degradation (#12439, #12442), Neo4j unscoped cloud summary,
single-pass winners `GROUPING SETS`, and coverage backfill (#12415, #12441),
with exact 195 exported names and `go/apilib v0.5.0`.
