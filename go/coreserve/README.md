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
- Default tenant and SAML switch (#12774): `BuildAuthWiring` reads
  `ESHU_DEFAULT_TENANT_ID` (default `default`) and `ESHU_AUTH_SAML_ENABLED`
  from `AuthWiringDeps.Getenv`, so a standalone host gets the same
  single-tenant provider discovery, branded labels, and DB-only SAML as
  core-api with no extra wiring.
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

## v0.9.0 – v0.9.15 (tagged)

The v0.9.0 through v0.9.15 surface (the service-report compose mount, ask wiring, investigation packet render, Prometheus metrics source, service-intelligence report and report-bundle mounts, answer-quality score and auth middleware wrappers, and re-pins through `a785f747707b`) is in [release-v0.9.0.md](release-v0.9.0.md).

## v0.9.17 – v0.9.22 (tagged)

| Tag | Merge commit (PR) | Core pin | Migrations | Key changes |
| --- | --- | --- | --- | --- |
| `v0.9.17` | `0a95f1f9b700` (#12451) | `f53e709c884c` | 504 (`476`–`479`) | Runtime-context/EPSS partial indexes, cloud summary owner liveness, posture aggregates (#12415–#12449); 195 exports, `go/apilib v0.5.0`. |
| `v0.9.18` | `53b14424aa54` (#12473) | `ea3186af0e61` | 506 (`480`–`481`) | Neo4j observability/PagerDuty topology and 7 fleet endpoints/enrichers (#12236–#12237, #12452, #12466). |
| `v0.9.19` | `cd1e1a02e6e6` (#12497) | `ca144f438a77` | 509 (`482`–`484`) | Cloud vulnerability posture/Trusted Advisor, longitudinal diff & Jira, resource ownership (#12454–#12480). |
| `v0.9.20` | `7e0600e52294` (#12515) | `287771d6d959` | 512 (`485`–`487`) | Raw `n.uid` impact anchoring, cloud `management_origin`, Go `1.26.12` (#12444, #12455–#12513). |
| `v0.9.21` | `f41da4e9c85e` (#12539) | `7f5819033046` | 513 (`488`) | Stamped `group_by=management_origin`, cloud/Cloudflare surfaces, reducer retraction & AWS freshness (#12458–#12534). |
| `v0.9.22` | `5e9443863351` (#12807) | `40e6120c7afb` | 526 (`489`–`500b`) | Auth/setup Wave 1–2 (#12774–#12783) and `go/apilib v0.5.1` (#12760). |

## v0.9.23 (tagged)

Parent re-pin from `40e6120c7afb` to main commit `79ea024dea43`
(`v0.0.0-20261218160029-79ea024dea43`), keeping `196` exported names (195 in
`v0.9.22` plus `SecurityFindingsCoverageReadGrants` from #12851/#12860) and
`go/apilib v0.5.1`:

- **`fact_records.domain_family` reader grants (#12920, #11944):** adds
  `domain_family` to `fact_records` SELECT columns in `CodeFlowReadGrants`,
  `CodeContentReadGrants`, and `go/internal/core/admin/mutation`'s
  `contentProbeShapeGrants`/`shapes_generated.go` so partition-pruned code-flow
  and content reads succeed under least-privilege roles on post-`524`
  LIST-partitioned `fact_records`. `SecurityFindingsCoverageReadGrants` is
  unchanged (neither `security/coverage` nor `security/cloudtrail` reads
  `domain_family`). Grant `SELECT (domain_family) ON public.fact_records` to
  the code-flow and code-content reader roles before deploying a consumer at
  `v0.9.23`.
- **Narrowed `repository_retirements` manifest (`108 -> 105` rows, `42 -> 40` DELETE rows):**
  drops table-level DELETE on `fact_work_items` (#12937 per-scope `FOR NO KEY
  UPDATE` row-lock fence) and `fact_work_item_leases` SELECT/DELETE (#12944,
  #12918 dual-write removal).
- **Partitioned `fact_records`, reader pruning, and Goal 5 read models:**
  carries Goal 5 read models (`501`–`505`), `fact_records.domain_family`
  NOT NULL + LIST partition cutover (`506`–`524`, #11944, #12898, #12927) and
  partition-pruned readers (#12920), finding-anchored CloudTrail activity
  lookup (#12858, #12870), collector evidence materialization (`519`–`523`),
  source-only content search partial GIN indexes (`525`–`526`, #12987), and
  cloud resource owner attribute filtering (`527`–`528`, #12984).
- **Migration ledger (`555` rows, +29 over `v0.9.22`: `501`–`528`, including `517b` and `523b`, no `518`):**
  databases behind `79ea024dea43` probe `AdminMutationSchemaIncompatible`.

## v0.9.24 (tagged)

Parent re-pin from `79ea024dea43` to main commit `2d6bff996b37`
(`v0.0.0-20261220140249-2d6bff996b37`), with `198` exported names (196 in
`v0.9.23` plus the scope-retirements pair from #13073) and
`go/apilib v0.5.2` (clean tag carrying `DeltaUnionCapError.AtLeast` from
#13051):

- **Standalone collector scope retirements (#13057, #12770):** adds
  `AdminMutationScopeRetirements` with `MountAdminScopeRetirements`
  (POST `/api/v0/admin/scope-retirements` plus GET
  `/api/v0/admin/scope-retirements/{id}`), the twelfth admin mutation
  operation. The route is Postgres-only: dry-run previews return Postgres
  counts, and confirmed requests mark and fence `scope_retirements`
  tombstones for the reducer lease runner; the API never writes to the
  graph, so `AdminMutationDeps` gains no graph field.
- **Cloud, exposure, KEV, and login hardening (#13048, #13052, #13059,
  #13061, #13062, #13063, #13064):** rides `NewCoreServeMux` with zero new
  exports (`GET /api/v0/cloud/resource-types`,
  `GET /api/v0/cloud/security-groups/rules`,
  `GET /api/v0/cloud/resources/{id}/relationships`, KEV-first canonical
  winners, scanning-alert coverage verdicts, and stored `envelope_present`).
- **Migration ledger (`555 -> 576` rows, +21 over `v0.9.23`: `529`–`539`,
  including `532a`–`532k`):** databases behind `2d6bff996b37` probe
  `AdminMutationSchemaIncompatible`.

## v0.9.25 (tagged)

Parent re-pin from `2d6bff996b37` to main commit `cd94a04f39a6`
(`v0.0.0-20261221152705-cd94a04f39a6`), with `198` exported names (unchanged
from `v0.9.24`) and `go/apilib v0.5.2`:

- **OS package target resolution for image-anchored readiness (#13075):**
  resolves OS package targets for image-anchored readiness so impact reads
  anchor on the right package.
- **tfstate `domain_family` pruning (#13119):** prunes cross-stack and drift
  evidence `fact_records` scans by `domain_family`.
- **Gen-1 backfill and readiness-gate retirement (#13107, #13116):** retires
  the Gen-1 supports backfill, dirty fence, and readiness gate, and migration
  `545` drops the retired `supply_chain_impact` dirty and audit tables. With
  `ReadImpactFromWinners`, `MountServiceIntelligenceReport` no longer probes
  `supply_chain_impact_finding_supports_backfill`.
- **Advisory group members (#13092):** widens advisory filters over
  `advisory_group_members`.
- **ClaimBatch single-detoast (#13099):** collapses `ClaimBatch` keys with a
  single detoast, avoiding `work_mem` spills.
- **Runtime-admin OpenAPI Slice 3 (#13083):** completes the Slice 3
  runtime-admin OpenAPI contracts and tests.
- **Migration ledger (`576 -> 582` rows, +6 over `v0.9.24`: `540`–`545`):**
  `540` fences unbackfilled repos for infra resource entities, `541`/`543`
  reset the cross-scope ack trigger replay baseline while preserving dead
  letters, `542`/`544` add security-alert scanning coverage
  (`domain_family` plus the active index), and `545` drops the retired
  supply-chain impact dirty/audit tables. Databases behind `cd94a04f39a6`
  probe `AdminMutationSchemaIncompatible`.

## v0.9.26 (tagged)

Parent re-pin from `cd94a04f39a6` to main commit `6ab398003d53`
(`v0.0.0-20261221201838-6ab398003d53`), with `200` exported names (198 in
`v0.9.25` plus `AdminMutationNVDBaselineTripClose` and
`MountAdminNVDBaselineTripClose` from #11135) and `go/apilib v0.5.2`:

- **NVD baseline trip close (#11135, #13131):** adds
  `AdminMutationNVDBaselineTripClose` with `MountAdminNVDBaselineTripClose`
  (`POST /api/v0/admin/nvd-baseline-trip/close`), the thirteenth admin
  mutation operation. The manifest holds 3 rows (19 units: schema `USAGE`,
  column `SELECT` on 9 columns excluding `updated_at`, and column `UPDATE`
  on 9 columns excluding `baseline_run_id` on
  `vulnerability_nvd_baseline_trip_latches`; no `INSERT`, no `DELETE`, no
  `admin_replay_requests`). Close enforces the six-quiet-hour re-enable
  gate, persists the cleared latch via `revision` compare-and-swap, audits
  through `Deps.Audit`, and emits
  `eshu_dp_nvd_baseline_trip_transitions_total` through `Deps.Instruments`.
- **`fact_records` `domain_family` scan pruning (#13121, #13123–#13125,
  #13127):** prunes owned-package target, container-image identity
  epoch/page, producer-activation, and generation-retention `fact_records`
  scans by `domain_family`.
- **Migration ledger (`582` rows, unchanged from `v0.9.25`):** zero new
  migrations; databases behind `6ab398003d53` probe
  `AdminMutationSchemaIncompatible`.

## v0.9.27 (tagged)

Parent re-pin from `6ab398003d53` to main commit `410c937a7830`
(`v0.0.0-20261222012913-410c937a7830`), with `200` exported names (unchanged
from `v0.9.26`) and `go/apilib v0.5.2`:

- **Image-ref `$14` advisory gate & `v1` `component_config` unwrap (#13150, #13144):**
  gates image-ref advisory arms on `$14` and unwraps `eshu.component.instance.v1`
  `component_config` for `vulnerability_intelligence`.
- **Wait-free search-index retention batch (#13151):** makes search-index
  retention batches wait-free.
- **Postgres & coordinator hardening (#13141, #13140, #13129, #13133):**
  hoists producer-activation settle reads outside write transactions (#13141),
  isolates steady-state reaping from derived-scope planning (#13140), and
  prunes `retentionRepositoriesSQL` (#13129) and cloud inventory / AWS drift
  ARN `fact_records` scans (#13133) by `domain_family`.
- **Migration ledger (`582 -> 583` rows, +1 over `v0.9.26`: `546_relationship_generations_active_idx.sql`, #13147):**
  adds a concurrent partial covering index on `relationship_generations`
  (`(generation_id, scope) WHERE status = 'active'`) with zero table, column,
  or grant deltas. Databases behind `410c937a7830` probe
  `AdminMutationSchemaIncompatible`.

## v0.9.28 (tagged)

Parent re-pin from `410c937a7830` to main commit `569125d3186e`
(`v0.0.0-20261222160311-569125d3186e`, merge commit `8af03c9a94b2`, #13176),
with `200` exported names (unchanged from `v0.9.27`) and `go/apilib v0.5.2`:

- **Pure image consumption-key fence gating (#13145, #13167):** skips
  consumption-key readiness and ownership fences on pure image queries.
- **Supply-chain readiness & semver precision (#13146, #13172, #13170):**
  disables Postgres JIT transaction-locally (`setJITOff`), fixes both-anchor
  plan blowups in readiness queries (#13172), and classifies release-verified
  OS and Go semver range reasons as `precise` (#13170).
- **`fact_records` pruning & Postgres/reducer throughput (#13160, #13161, #13152, #13154, #13153, #13156, #11941, #13171):**
  prunes `package_manifest_consumption_backfill` (#13160, #13161) and
  drain/backstop/CI/ArgoCD config (#13152, #13154) `fact_records` scans by
  `domain_family`, defers `ClaimBatch` stale payload probes while optimizing
  `source_heads` (#11941, #13171), and hoists tombstone key lookup in
  `producerOwedOCIKeysQuery` (#13153, #13156).
- **Delta-active tfstate overlay, Stage 2B-1 & retention (#13173, #12921, #13164, #13162, #13168):**
  overlays remaining tfstate discovery reads for delta-active scopes (#13173),
  promotes Stage 2B-1 flags to default on while closing suppression/drain gaps
  (#12921, #13164), adds the `resolved_relationships` Rule A retention deleter
  (#13162), and excludes open repository retirements from deferred backfill
  source selection (#13168).
- **Migration ledger (+4 migrations over `v0.9.27`: `547`–`550`, #11941, #13163):**
  pure concurrent `fact_work_items` / `ingestion_scopes` active-queue index
  migrations (`547` reducer active claim partial index, `548` reducer live
  fence partial index, `549` active-generation covering index, `550` drop
  dead conflict claim index) with zero table, column, or grant deltas.
  Databases behind `569125d3186e` probe `AdminMutationSchemaIncompatible`.

## v0.9.29 (tag pending)

Parent re-pin from `569125d3186e` to main commit `495ec0002259`
(`v0.0.0-20261224135937-495ec0002259`), with `202` exported names (+2 over
`v0.9.28`: `AdminMutationFindingIncompatibleFloor` and
`AdminMutationIncompatibleFloorVariant` from #13259) and `go/apilib v0.5.2`:

- **Minimum-version schema compatibility (#13259, #13265):** replaces exact
  migration-count equality in `ProbeAdminMutationSchema` with minimum-version
  compatibility under the closed ledger-variant allowlist (`full`, `deferred`,
  `incompatible_floor`), allowing newer additive migrations while failing
  closed on missing required migrations, unembedded `incompatible_floor`
  markers, or unrecognized variants.
- **`go/internal/mcp` & stranded collector retirements (#13258, #13255–#13257):**
  retires the in-tree `go/internal/mcp` transport after `eshu-mcp` extraction
  (query keeps `toolcatalog` and `resultshape`, shrinking the transitive
  closure) and removes stranded in-tree collector trees (`awscloud`,
  `gcpcloud`, `kuberneteslive`, `terraformstate`, and `collector-cicd-run`).
- **Repository retirement S5 cutover (#10822, #13242):** enables the reducer
  retirement runner by default, switches the API route to mark+fence handoff
  (`202 retiring`), and slims the `repository_retirements` grant manifest from
  `105 -> 17` rows (`40 -> 1` DELETE row, retaining only
  `repository_reindex_requests`).
- **NVD baseline controls & runtime hardening (#13252, #13253, #10829, #13174, #13213, #13243–#13249):**
  adds configurable NVD baseline `trip_rate_per_hour`, raises
  `max_in_flight_years`, adds pause/resume controls, bounds HTTP server
  timeouts across `core-api` listeners, serializes auth role upserts with
  per-role advisory locks, and shards derived EPSS findings across 64 buckets.
- **Additive migrations (+3 over `v0.9.28`: `551`–`553`):** `551` NVD baseline
  controls (#13174), `552` repository retirement runner claim (#13180), and
  `553` supply-chain impact winners enrichment-first carry anchor (#13221).
  Databases behind `495ec0002259` or past an unembedded `incompatible_floor`
  marker probe `AdminMutationSchemaIncompatible`.

## Security findings coverage grants (included in v0.9.23)

`SecurityFindingsCoverageReadGrants` (#12851) is the three-row manifest
(schema USAGE plus column SELECT on `ingestion_scopes` and
`fact_records`) for the coverage warning queries behind
`/security/findings` and `/security/summary`. Those routes run on the
impact lane in eshu-api, so a consumer unions this manifest into the
impact reader role (`eshu_api_impact_read`), not into
`eshu_api_findings_read` and not through `CodeContentReadGrants`.

Run the operator grants before deploying a consumer that unions it:

```sql
GRANT SELECT (source_system, status) ON public.ingestion_scopes TO eshu_api_impact_read;
GRANT SELECT (observed_at) ON public.fact_records TO eshu_api_impact_read;
```

Grant first, deploy second: a widened census makes the boot probe
report incompatible, and the Postgres-legged impact routes then serve
503 until the grants land. No SQL migration ships with the manifest;
role grants belong to the operator and the consumer's boot probe.

## Expand-and-contract migration compatibility

Core (`eshu`) and `eshu-api` release independently under an expand-and-contract
database migration contract (#13259):

- **Closed ledger-variant allowlist (`full`, `deferred`, `incompatible_floor`):**
  Only `variant IN ('full', 'deferred')` satisfies applied migration receipts.
  Any ledger row outside `{'full', 'deferred', 'incompatible_floor'}` (including
  empty, whitespace, or misspelled markers) never satisfies a receipt and fails
  closed with `AdminMutationFindingMigrationUnrecognized`
  (`AdminMutationSchemaUnknown`, or `AdminMutationSchemaIncompatible` if an
  embedded migration lacks an applied receipt).
- **Minimum-version floor (`>= min_version`):** `ProbeAdminMutationSchema`
  requires an applied `full`/`deferred` receipt for every migration embedded at
  the pinned parent commit (plus catalog shape and privilege checks). A DB
  behind the pin fails closed (`AdminMutationFindingMigrationMissing`).
- **Additive forward compatibility:** Newer additive migrations applied under
  `full` or `deferred` (new tables, nullable/defaulted columns, concurrent
  indexes) stay `AdminMutationSchemaCompatible`; `MigrationsUnrecognized`
  counts extra paths for observability without returning `unknown` or 503.
- **Explicit breaking-DDL floor (`incompatible_floor`):** For rare destructive
  DDL bumps, the migration inserts a floor marker row into
  `public.eshu_schema_migrations` with `variant = 'incompatible_floor'`
  (`AdminMutationIncompatibleFloorVariant`) naming its path:
  `INSERT INTO eshu_schema_migrations (path, variant, checksum_sha256) VALUES ('go/internal/storage/postgres/migrations/<NNN>_<name>.sql', 'incompatible_floor', 'breaking-ddl') ON CONFLICT (path, variant) DO NOTHING;`
  Consumers that do not embed that path fail closed with
  `AdminMutationFindingIncompatibleFloor`; consumers at or past it stay
  compatible. Uses existing `path`/`variant` grants (zero new DB grants).
- **Residual contract boundary:** Mechanical enforcement covers missing
  required migrations, `incompatible_floor` markers, unrecognized variants, and
  probed object shapes/privileges. Breaking DDL that omits an
  `incompatible_floor` marker without altering probed shapes or variants relies
  on expand-and-contract author discipline and cannot be detected from the
  ledger alone.

## Versioning

`ProbeAdminMutationSchema` enforces minimum-version compatibility against the
pinned parent commit's embedded migrations: DBs behind the pin or past an
unembedded `incompatible_floor` marker fail closed (`incompatible`),
unrecognized ledger variants fail closed (`unknown` or `incompatible`), and
newer additive migrations under `full`/`deferred` stay `compatible`. Re-pin
`go/coreserve` only for new core APIs, grant deltas, or a breaking floor —
never for additive migrations alone.

Tag sequence (coordinator cuts the tag; this branch creates neither tags
nor the PR):

1. This module's parent require pins main commit `495ec0002259`
   (`v0.0.0-20261224135937-495ec0002259`), supplying all exported mounts,
   builders, readers, `ScopedTokenDeps.HTTPClient`, nil-keyring startup
   (#12273), strict JSON (#12278), DNS/cloud/IaC/Phase 2/deployed-infra/
   Cloudflare/toxic-combo/security/k8s/DevSecOps/observability/posture/ownership
   (#12222–#12519), auth/setup Wave 1–2 (#12774–#12783), `fact_records`
   `domain_family` LIST partitioning and pruned readers (#11944, #12920–#13161),
   scope retirements (#13057, #13073), cloud/SG/KEV/OS-target/advisory-groups
   (#13048–#13092), `ClaimBatch` single-detoast and deferred stale probes
   (#13099, #11941/#13171), runtime-admin OpenAPI Slice 3 (#13083), Gen-1
   retirement (#13107/#13116), NVD baseline trip close/pause/config (#11135,
   #13131, #10829/#13174, #13252/#13253), image-ref `$14`/wait-free retention/
   readiness `setJITOff`/semver `precise`/Stage 2B-1/Rule A/tfstate overlay
   (#13140–#13173), repository retirement S5 cutover (#10822/#13242, slimming
   `repository_retirements` to 17 grant rows), minimum-version schema
   compatibility (#13259), stranded collector retirements (#13255–#13257),
   `go/internal/mcp` retirement (#13258), and additive migrations `551`–`553`,
   so it builds in a plain checkout with no workspace file. A database behind
   `495ec0002259` or past an unembedded `incompatible_floor` marker probes
   `AdminMutationSchemaIncompatible`. Because the parent resolves `go/apilib`
   via a `replace` that dependents never see, this module requires
   `github.com/eshu-hq/eshu/go/apilib v0.5.2` directly (clean tag at
   `4d6393b91e`, supplying `DeltaUnionCapError.AtLeast`).
2. NO parent `go/v*` tag is cut: it would be irreversible and was never
   part of the plan, and no `go/v0.1.0` tag was ever cut for v0.1.0
   either.
3. Tag `coreserve` only as `go/coreserve/vX.Y.Z` (for this change,
   `go/coreserve/v0.9.29`), an annotated tag on the merge commit of the
   PR, cut by the coordinator after the owner agrees. Before the tag,
   compare the pin's migration ledger with the ledger of the database
   the consumer boots against, and diff the pin against main over the
   migrations and the admin packages to record what is left out. A later
   main migration alone is no reason to re-pin. A ledger mismatch with
   the consumer's database means a re-pin PR first, because a tag never
   moves. Consumers add
   `require github.com/eshu-hq/eshu/go/coreserve v0.9.29`. Committed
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
`code_content_role_test.go`, `code_secrets_postgres_test.go`,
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
