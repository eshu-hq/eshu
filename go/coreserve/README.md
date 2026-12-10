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
  delegation wrappers in `ask.go`, `service_intelligence.go`,
  `report_bundle.go`, and `answer_quality.go`).
- `NewCoreServeMux` delegates to `query.NewCoreServeMux` (pure
  delegation, no new runtime path — see the `Observability:` paragraph
  in `doc.go`).
- No secretcrypto type appears in the exported surface: `BuildAuthWiring`
  resolves the provider-config keyring inside `go/internal/core/auth` from
  `AuthWiringDeps.Getenv`. An unset DEK builds nil-keyring wiring with no
  error and the host starts degraded: provider-config secret writes, TOTP
  handling, and DB-backed OIDC/GitHub/SAML provider login fail closed until
  a DEK is set, while env-file providers keep working. A malformed DEK fails
  with `configure provider secret keyring`; only core-api's generated-mode
  seed (not exported here) still needs a DEK.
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

## v0.7.0 (tagged)

The v0.7.0 surface (the code-flow pdg-summary, reaching-def, and taint-path mounts and re-pin to `40ea787acb5d`) is in [release-v0.7.0.md](release-v0.7.0.md).

## v0.8.0 – v0.8.2 (tagged)

The v0.8.0 through v0.8.2 surface (the full code-read mounts, `CodeGraph` handle, content-reader grants, and re-pins through `96d23482bb2d`) is in [release-v0.8.0.md](release-v0.8.0.md).

## v0.9.0 – v0.9.2 (tagged)

The v0.9.0 through v0.9.2 surface (the service-report compose mount, ask wiring, investigation packet render, Prometheus metrics source, service-intelligence report and report-bundle mounts, and the re-pins through `4670f146b535`) is in [release-v0.9.0.md](release-v0.9.0.md).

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

## v0.9.15 (tag pending)

Parent re-pin from `5bbb7e7a89bd` to main commit `a785f747707b`
(`v0.0.0-20261210013224-a785f747707b`), keeping the exact 195 exported names
(zero new exported names or signature changes), `go/apilib v0.5.0`, unchanged
admin/reader grant manifests (`repository_retirements` stays at 108 rows),
indirect `github.com/eshu-hq/eshu-sdk/factschema` bumped to `v0.1.0-rc.21`, and
0 new third-party modules:

- **Observability, PagerDuty, and incident read models (#12235, #12440):**
  embeds migration `474` (`474_observability_pagerduty_read_models.sql`) adding
  `observability_assets_current`, `pagerduty_entities_current`, and
  `incidents_current` (`ON DELETE CASCADE` on `ingestion_scopes(scope_id)`),
  backed by `factschema v0.1.0-rc.21`.
- **CVE correlation batching & leg degradation (#12439, #12442):** batches
  container-image and SBOM-attestation lookup legs on
  `GET /api/v0/security/cve/{cve_id}/correlation`, classifies Postgres
  statement timeout `57014` as `store_timeout`, and degrades per leg instead of
  failing the whole response.
- **Cloud resource summary, posture counts, and coverage backfill (#12415, #12441):**
  serves unscoped `GET /api/v0/cloud/resources/summary` counts directly from
  Neo4j `:CloudResource` nodes (keeping scoped and Postgres-only predicates on
  `graph_node_owner`), collapses `GET /api/v0/security/posture` distinct
  affected repository and package counts into single-pass `GROUPING SETS` over
  winners, and embeds idempotent backfill migration `475`
  (`475_backfill_repository_content_coverage_summaries.sql`).
- **Migration ledger (`498 -> 500` rows, +2 over `v0.9.14`):** embeds
  migrations `474`–`475` in exact lockstep with `main` (`a785f747707b`). A
  database behind `a785f747707b` probes `AdminMutationSchemaIncompatible`, so
  core must migrate before or alongside booting `v0.9.15`.
- **`go/apilib` stays `v0.5.0`:** newest published tag is still `v0.5.0` (main
  carries untagged apilib changes since `v0.5.0`: #12272, #12278, #12328, #12349).

## v0.9.16 (tag pending)

Parent re-pin from `a785f747707b` to main commit `889343da8b62`
(`v0.0.0-20261210061208-889343da8b62`), keeping the exact 195 exported names
(zero new exported names or signature changes), `go/apilib v0.5.0`, unchanged
admin/reader grant manifests (`repository_retirements` stays at 108 rows),
and 0 new third-party modules:

- **Cloud summary liveness from owner stamps (#12438, #12443):**
  `count_cloud_resources` non-origin shapes prove liveness by joining
  CloudResource winning-row scope/generation stamps to the scope's active
  generation instead of joining `fact_records` per row, after the reducer's
  stamp backfill writes the completion marker (periodic 5-minute repair for
  post-marker unstamped rows). Management-origin determination still reads
  kind-filtered identity/tfstate facts (#12444). Accuracy is pinned by the
  live differential and the scaled-budget guard at production owner
  cardinality; deployed latency vs the 300 ms bar is measured post-deploy
  in #12415 check 6 (#12448 covers a miss).
- **Supply-chain index-anchored reads (#12445, #12447):** anchors
  runtime_context outside-closure reads on new partial indexes (migrations
  `476`–`477`) and removes the per-scope readiness loops.
- **Migration ledger (`500 -> 502` rows, +2 over `v0.9.15`):** embeds
  migrations `476`–`477` in exact lockstep with `main` (`889343da8b62`). A
  database behind `889343da8b62` probes `AdminMutationSchemaIncompatible`, so
  core must migrate before or alongside booting `v0.9.16`.
- **`go/apilib` stays `v0.5.0`:** newest published tag is still `v0.5.0`.

## Versioning

The parent pin follows the migration ledger of the database the consumer
boots against, not the head of main. `ProbeAdminMutationSchema` answers
incompatible for a database behind the pin and unknown for one that
records a migration the pin does not embed. The pin therefore lags main
on purpose: pinning a main migration that the consumer's database has not
applied would fail the consumer's boot probe.

Tag sequence (coordinator cuts the tag; this branch creates neither tags
nor the PR):

1. This module's parent require pins main commit `889343da8b62`
   (`v0.0.0-20261210061208-889343da8b62`), supplying all exported mounts,
   builders, readers, `ScopedTokenDeps.HTTPClient`, nil-keyring startup
   (#12273), strict JSON (#12278), DNS/cloud/IaC (#12224, #12269, #12331,
   #12261, #12313–#12315, #12363, #12225), Phase 2 (#12354–#12391),
   deployed-infra trace (#12222), Cloudflare (#12303), toxic-combo/blast-radius
   (#12306), security findings (#12405), live Kubernetes (#12232), DevSecOps
   (#12415–#12420, #12427–#12429, #12438, #12441–#12443, #12445, #12447),
   observability/PagerDuty/incident read models (#12235, #12440), and 502
   migration ledger rows (+2 over `v0.9.15`: `476`–`477`), so it builds in a
   plain checkout with no workspace file. A database behind `889343da8b62`
   probes `AdminMutationSchemaIncompatible`. Re-pins carry newly added
   internal packages or runtime fixes (`v0.9.3` through `v0.9.16`). Because the parent
   resolves `go/apilib` via a `replace` that dependents never see, this module
   requires `github.com/eshu-hq/eshu/go/apilib v0.5.0` directly.
2. NO parent `go/v*` tag is cut: it would be irreversible and was never
   part of the plan, and no `go/v0.1.0` tag was ever cut for v0.1.0
   either.
3. Tag `coreserve` only as `go/coreserve/vX.Y.Z` (for this change,
   `go/coreserve/v0.9.16`), an annotated tag on the merge commit of the
   PR, cut by the coordinator after the owner agrees. Before the tag,
   compare the pin's migration ledger with the ledger of the database
   the consumer boots against, and diff the pin against main over the
   migrations and the admin packages to record what is left out. A later
   main migration alone is no reason to re-pin. A ledger mismatch with
   the consumer's database means a re-pin PR first, because a tag never
   moves. Consumers add
   `require github.com/eshu-hq/eshu/go/coreserve v0.9.16`. Committed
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
   `coreserve-live-consumer: N/N live tests passed, 0 skipped, parent=<version>, migrations=<rows>, postgres=18.7, elapsed=<s>s`,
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
