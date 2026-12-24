# Impact query read models

## Purpose

Reads the supply-chain vulnerability-impact surface from active reducer
facts in Postgres: the impact findings list and explanation
(`GET /api/v0/supply-chain/impact/*`, anchored to a CVE, advisory,
package, repository, digest, image, workload, or service), the impact
aggregates (counts and inventory rollups), the evidence-readiness
snapshots (per-family counts and freshness), the read-time
runtime-context and runtime-environment evidence joins, and the
scanner-filter and suppression-mutation adapters. Rows are
reducer-owned impact truth: what is affected, how urgently, and what
evidence is still missing.

## Ownership boundary

This package owns the read models: the findings/aggregates/readiness
store ports, their Postgres implementations, the bounded SQL texts, the
finding/explanation/aggregation builders, the finding-row and
remediation decoders, the family-local typed-decode seam for the SBOM,
package-registry, and service-catalog source-fact kinds, the
readiness families and normalization, the runtime filter SQL, the
suppression split SQL, the version-resolution and source-state models,
and the profile, limit, and vocabulary constants.

It does not own auth, the HTTP handlers, the response envelope,
capability registration, or the runtime probes that attach read-time
evidence to rows.

The supply-chain hub (`internal/query/supply/chain`, hub PR3, #6060)
keeps the handlers (`findings_handler.go`, `explain_handler.go`,
`findings_aggregates_handler.go`, `security_alerts.go`, the
investigation-packet files), the `Handler` struct, and the probes
(`*_probe.go`, `findings_scope.go`). Root package `query` keeps only the
capability matrix rows (`contract_supply_chain.go`) and the compatibility
alias file (`compat_supply_chain.go`, #6642) with the store types,
constructors, and read-model types `cmd/api`, `the MCP satellite`,
`internal/serviceintelhttp`, and `internal/cli`
still call as `query.NewPostgres*` / `query.SupplyChainImpact*`.
Root performs capability registration deliberately: root owns the
router and always links into the production binary.

## Exported surface

The store ports (`FindingStore`,
`AggregateStore`, `GroupedInventoryStore` (the service, workload, and
environment grouped inventory port, #9873), `ExplanationStore`,
`ReadinessStore`,
`VulnerabilitySuppressionMutationStore`) and the Postgres
implementations with their constructors
(`NewPostgresFindingStore` with its
`WithReadModel` and `WithReadStore` variants, `NewPostgresAggregateStore`
with its `WithReadStore` variant,
`NewPostgresGroupedInventoryStoreWithReadStore` (winners-sourced for unscoped calls, supports-sourced for scoped-token calls, gated by
`ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ`),
`NewPostgresReadinessStore`,
`NewPostgresReadinessStoreWithReadStore` (guarded read-only snapshots),
`NewPostgresVulnerabilitySuppressionMutationStore`) and queryer ports
(`FindingQueryer`,
`AggregateQueryer`,
`ReadinessQueryer`), the values crossing those ports
(filters, rows, results, envelopes, path hops, remediation,
provenance), the builder entry points
(`BuildExplanation` and its no-evidence/ambiguous
variants, which cut every evidence-derived list, and the evidence fact read
itself, to `ExplanationListLimit` and set `ExplanationResult.Truncated`, `BuildReadiness` and its unavailable
variant, `BuildFindingResult`), the SQL texts
(`ListFindingsQuery` and its winners and supports variants,
`ExplainFindingQuery`, the aggregates/readiness/
runtime/suppression texts), the request helpers the staying handlers
call (`RequestedProfile`, `FilterProfile`,
`RequiredFindingLimit`,
`ParseIncludeSuppressed`,
`IsSupportedSuppressionState`,
`ParseScannerSeverity`, the scanner-filter sets and
`RejectUnsupportedVulnerabilityScannerFilters`,
`FirstNonEmptyQueryParam`,
`TrimExplanationFilter`,
`ExplanationAmbiguousCandidateCount`,
`FindingReadinessScope`, `PriorityFilter` with its
bucket/score helpers, `ParseKEVFilter`/`ValidReachabilityState`/
`ParseReachabilityFilter` for the KEV and reachability rank filters,
`HasScope`/`HasBoundedScope`/`ReadinessScope`),
the decode entry points (`DecodeFindingRow`,
`DecodeRemediation`,
`NormalizeSort`, `ReadinessMissingContains`,
`AddRuntimeContextFact`,
`RecordRuntimeEnvironmentEvidence`), the profile, limit,
fact-kind, vocabulary, readiness-state, evidence-family, and
missing-evidence constants, and the relocated runtime-evidence types
(`RuntimeContext`, `RuntimeContextResult`,
`RuntimeEnvironmentEvidenceProbe`,
`RuntimeEnvironmentCandidate`,
`KubernetesRuntimeWorkloadRef`, `KubernetesRuntimeProbeMetadata`,
`VulnerabilitySuppressionMutationResult`).

For an explicit NVD CVE, the readiness SQL treats source state as health and
calls a target covered only when a complete, fresh, warning-free
active-generation source snapshot carries a matching versioned coverage
descriptor. The comparison uses the current configured selector (CVE ids
compared in upper case, as the collector matches them) and the endpoint
actually used, inside the same repeatable-read snapshot as target resolution.
Missing legacy metadata, stale or partial snapshots, and an in-place selector
change leave the target uncovered, which is the only source of
`nvd:committed_snapshot_missing`. A covered snapshot that counted records is
not a gap: the CVE's advisory fact decides between `ready_zero_findings` and
`evidence_incomplete`. Only a covered snapshot with `result_count = 0`
(`coverage_zero`, carried per state row and never exposed) certifies advisory
absence. A target that lists several CVEs therefore certifies none of them
absent once NVD returned any record for that target, and the target's
`source_states[]` row says so with `multi_cve_target: true` (#9322).
Source-state freshness ages by `last_success_at` only; the
collection window is reported, not aged. The window is
`vulnsource.DefaultFreshnessWindow` (14 days), the one window every writer
uses for OSV, NVD, KEV, and EPSS, and each read ages every row against
one cutoff (#9423). An unchanged
upstream answer stores no new generation (#9694), so the active
`vulnerability.advisory` and `vulnerability.exploitability` facts keep the
`observed_at` of the last real change. Fact age alone would call a fetched,
current source stale after the window, so `freshenFamiliesFromFetch` and
`freshenSnapshotsFromFetch` (`readiness_source_age.go`) label such a family or
an NVD snapshot fresh when every aged source state for its sources (OSV and NVD
for advisories, KEV and EPSS for exploitability) is a fresh success.
`latest_observed_at` still reports the fact time. One stale, partial, failed,
or missing state leaves the label stale, and `advisory_sources` is reported.
Both collectors mark an unproven fetch partial (the in-tree one before the
commit, the extracted one through a Partial status the host records after the
commit, even when the guard refuses the generation), so a refused shrink keeps
the state non-fresh and `advisory_sources` is reported. Known limit: a refusal
the collector did not flag leaves a fresh state over old facts. That is a
replay of stored cache facts (offline mode, or the `UseCachedOnFetchError`
fallback), or a custom provider that neither attests nor warns; the held-stale
gauge covers those cases, not readiness. Malformed CVE elements, duplicate
scope IDs, and window fields the collector's config parse refuses fail the
readiness lookup closed as `source_targets_malformed`, and the findings and
explain handlers log the fail-closed cause. Enabled `vulnerability_intelligence`
instances with `schema_version = "eshu.component.instance.v1"` unwrap
`component_config` via `readinessVulnerabilityInstanceConfigSQL` (replacing
top-level keys; absent/`null` reads `{}`; non-object fails closed as
`source_targets_malformed`; legacy keeps top-level, #13144). A `ghsa` target
(#9959) is well-formed and never a readiness candidate (no CVE selector,
ecosystem, or CVE key). Present `modified_start`/`modified_end` must be strict
RFC 3339 (`Z` or `+-hh:mm`, valid per `pg_input_is_valid`); `results_per_page`
must be a JSON integer `<= 999,999,999`. Each descriptor field casts inside a
guarded `CASE WHEN`, so malformed targets fail closed rather than `query_error`.

Rolling NVD windows (#9971) reach readiness through the latest planner run's
`requested_scope_set`, not through configured targets. `readinessNVDWindowScopesCTE`
takes one eligible row per planned `vuln-intel://nvd/_window/<start>-<end>`
entry whose bounds parse under the same guards as configured windows; a
malformed entry skips its row instead of aborting the read. The expected
descriptor is built from the planned entry's bounds (never the scope id) with
the shared endpoint-candidate set, and the committed match is the same
complete, warning-free snapshot descriptor equality the configured path uses,
so a committed window reads as covered and a missing one reads as
`nvd:committed_snapshot_missing`. With `derive_nvd_rolling_windows` enabled
the configured static anchor is superseded and excluded from configured
candidates (it is never claimed); rolling scopes count toward the same
200-candidate bound and overflow probe as configured scopes. A rolling fetch never attests
`TrustedDeletion`, so the twin rule applies unchanged: the window retracts
nothing and the successor guard treats the generation as subject to it.

Derived owned-package OSV scopes (#9227 F7) never reach readiness by scope-id
parsing. The collector writes each derived scope's package identities to
`vulnerability_source_state_packages` (canonical `packageidentity` ecosystem,
every consumption-key candidate) in the same statement as its source-state
upsert. `readinessDerivedSourceStateCTE` joins the request's keys to that table
by equality: package, CVE, and image requests use the resolved target keys,
and a repository-only request takes keys from the active consumption facts.
Per (instance, source, ecosystem, requested package, distro and release) the
newest state wins, so a package with several release scopes (Alpine, #9993) is
covered only when every release is fresh (#10015). A scope id's release only
labels and groups rows, and a scope with no release shares one group, so other
ecosystems keep one newest-wins scope. The instance's latest planner run supplies
the expected releases: a planned release with no state reads pending. The plan never
removes a state row, because it is one limit-sized window of the installed fleet and
what it leaves out says nothing about the fleet. One state-only rule removes a row:
a scope id with no `release=` parameter at all stops counting for a package and
distro once a real state row with a release exists for the same instance. A
non-fresh release that left the fleet retires once no active installed
package still carries it (#10135): the fleet probe reads fresh for a triple
neither name arm carries, named in `retired_releases`, never in
`incomplete_reasons`.
The distinct winners are aged by the read cutoff, and one aggregate
`SourceState` row (`Derived`, `derived://<source>/<ecosystem>`) reports the
worst state and the counts. A requested package with no matching scope makes
the row pending, so an enabled derived ecosystem with no coverage reads
`osv:pending`. When every unmatched package carries planner skip evidence
from the instance's latest `workflow_runs` row and every matched scope is fresh,
the aggregate reads `skipped` instead and reports `skipped_package_count` with the distinct planner
`skip_reasons` (#9612); the planner records canonical
(`packageidentity.ConsumptionKeys`) identities per skipped package, the same
shape the collector writes, so the join cannot drift. Configured targets keep
one row per scope. The 200-row bound
counts configured scopes plus aggregate rows. Known limitations: skip evidence names no release,
so a package matched on one release reads covered even when the planner skipped
it on another; Debian and Ubuntu scopes of one `os` package share one newest-wins
group, and so do two versions of one package on one release that landed in different
batches, so an older failed or unwritten one is hidden; a matched stale scope beside
a skipped package reads stale with `target_incomplete` true, where it read `skipped`
before #10015; a state written
before the key table existed matches nothing until its scope is collected
again, with no backfill, and a run written before per-package skip names
existed joins nothing, so those skipped packages keep reading `pending`. Swift derived keys join the key table like every
other ecosystem (proven by a live package-key join proof), and
OS-distribution derived scopes join through their distro spellings
(`alpine`, `debian`, `ubuntu`) to the canonical `os` keys the collector
writes; Rocky and AlmaLinux stay unmatched until `packageidentity` maps them
to a canonical ecosystem.

Historical #9227 F1/F5 measurement note: disposable PG 18.6 (50 instances,
10k configured NVD targets, 10k source-state rows, CVE-only) kept identical
plans (630 shared hits for 200/250 targets, 1,986 with 100 zero-result
snapshots, 0 reads/temp) with 200-target median 34.979→37.921 ms on a busy host
and ~0.9 ms per 10k CVE elements for `UPPER`; the 250-target overflow probe
still triggers before any state lookup.

Every export names a staying root caller, an external `query.X`
caller, or a carried pre-existing export. Do not export a new symbol
without a caller. See `doc.go` for the godoc-rendered contract.

## Dependencies

Internal packages, all of them leaves that never import root package `query`:

- `internal/query/querycontract` — `StringVal`, `BoolVal`, `IntVal`,
  `FloatVal`, `StringSliceVal` row-value decoders plus `QueryParam`
  and `WriteError` (root forwards to the same functions, so behavior
  is identical on both sides of the move).
- `internal/query/decode` — the classified decode failure the
  copied source-fact wrappers return via `decode.New`, plus the shared
  `DefaultSchemaMajorVersion` and `DerefString`.
- `internal/storage/postgres/array` — the array scan/build surface
  the stores read through.
- `internal/storage/postgres` — the suppression-mutation storage
  adapter.
- `internal/storage/postgres/facts/payload` — exact-int64 fact payload
  decoding (`payloadstore.UnmarshalFactPayload`).
- `internal/truth` — truth-vocabulary helpers the result model reads.

Plus `sdk/go/factschema` (typed SBOM, package-registry,
service-catalog, and vulnerability-suppression decode seams) and the
standard library.

The `compactStrings`/`firstNonEmptyString`/`appendUniqueString`/
`stringMapVal` payload helpers, the
`supplyChainFactDecodeInput` bundle, the `supplyChainSchemaEnvelope`
adapter,
the six source-fact decode wrappers, the
`decodeSupplyChainComponentEvidence` seam, the
`serviceCatalogCorrelationFactKind`/`cicdRunCorrelationFactKind`
literals, and the `supplyChainImpactFindingMaxLimit`/
`maxSupplyChainRuntimeEnvironmentCandidates` bounds are family-local
copies of trivial root values that cannot cross the package boundary;
each carries a provenance comment naming its root source.

## Telemetry

The impact stores record read-model and runtime-context telemetry directly onto
the caller's active trace/meter/logger alongside the root handler spans
(`telemetry.SpanQuerySupplyChainImpactFindings`,
`telemetry.SpanQuerySupplyChainImpactExplanation`,
`telemetry.SpanQuerySupplyChainImpactAggregate`, and
`eshu.query.freshness_state`):

- `read_route_telemetry.go` sets `eshu.supply_chain.impact.read_route` on the
  active span and records `eshu_dp_supply_chain_impact_read_route_total{route}`
  and `eshu_dp_supply_chain_impact_read_duration_seconds{route}` (notifying
  calling handlers via `WithReadRouteObserver`).
- `ListSupplyChainImpactRuntimeContext` (`runtime_context_store.go`) attaches
  `eshu.query.runtime_context_rows_workload_identity`,
  `eshu.query.runtime_context_rows_service_catalog`,
  `eshu.query.runtime_context_rows_platform_materialization`, and
  `eshu.query.runtime_context_rows_ci_cd_run` to the active span.
- `ListSupplyChainImpactKubernetesNamespaceEnvironments`
  (`runtime_environment_store.go`) attaches
  `eshu.query.runtime_context_rows_kubernetes_namespace_env` to the active span.
- `PostgresReadinessStore` attaches closed-set `eshu.query.readiness_mode`
  (`decomposed` | `monolithic_fallback`) and `eshu.query.readiness_groups`
  span attributes (never anchor values) once per readiness read (#13165).
- `PostgresGroupedInventoryStore` emits the structured WARN log event
  `supply_chain_impact.grouped_inventory_watermark_probe_failed` when the
  grouped-inventory winners watermark probe errors.

## Move evidence (#6060)

This package was created by moving thirty-five files out of root
package `query` (`git mv`, no logic changes), plus a
runtime-evidence types file for the five read-model declarations the
moved rows name, and seventeen paired unit-test files that test only
moved subjects. The two assertions below are structural rather than
promissory — each names what a reader can check.

## Gotchas / invariants

- The `vulnerability_source_state_candidates` CTE counts only rows whose
  collector instance is enabled and not deactivated (#9420), filtered before
  its `LIMIT 200`. A retired instance's rows stop updating, so without the
  filter its last `fresh` rows kept a target ready after the in-tree
  collector was cut over. `TestReadinessSourceScopeTableAgreesWithSharedSourceParser`
  keeps the scope-id to source table in step with `vulnsource.SourceForScopeID`.
  QA read replica EXPLAIN (576 rows): the `vulnerability_source_states` seq scan
  is unchanged; a hash join on the 30-row `collector_instances` table is added.
- Do not import root package `query`. Root's
  `compat_supply_chain.go` already imports this package, so the
  reverse import cycles.
- The capability is registered in ROOT (`contract_supply_chain.go`),
  not here — root owns the router and always links into production.
- `FindingFilter` must carry an anchor (`HasScope`);
  the store rejects anchorless reads before running SQL, and the
  handlers reject them before reaching the store. The page limit is
  bounded by `supplyChainImpactFindingMaxLimit` (family-local copy —
  keep byte-identical to root's `handler.go` value).
- A dropped decode contribution is a dead-lettered malformed fact
  (`input_invalid`), not missing data. The typed wrappers drop
  rather than zero-fill; reducer-derived kinds with no sdk struct yet
  stay on the raw path per the #4784 ADR note in
  `decode_helpers.go`.
- `ReadinessState*`, `EvidenceFamily*`, `MissingEvidence*`,
  `UnsupportedTargetKind*`, and `FreshnessLabel*` are closed
  vocabularies pinned by readiness tests on both sides of the move;
  adding a member means updating the normalization, the SQL legs, and
  both suites.
- `package.consumption` never treats fleet-wide manifest rows as evidence for
  a package, CVE, digest, or image anchor. Pure image requests (`subject_digest`
  or `image_ref` without `cve_id`, `package_id`, or `repository_id`)
  short-circuit all `package.*` consumer legs (`package_manifest_dependency`,
  `package_consumption_correlation`, `package_registry_scope_packages`,
  `package_registry_warning_active`, and `target_vulnerability_source_ecosystems`
  Arm 2) via top-level pseudoconstant gates (#12268) and skip both the
  consumption-key readiness check and the target-key ownership check (#13145),
  because they read neither `package_manifest_consumption_keys` nor
  `package_registry_identity_keys`. When `cve_id`, `package_id`, or
  `repository_id` is present, target-resolved reads fail coverage closed while
  the consumption sidecar is dirty, backfilling, or has ambiguous registry-key
  ownership; repository-only reads retain their active repository index path.
  A trusted default-registry PURL or package ID can use source manifest evidence
  without a registry owner row.
  `scanner_worker.*` and `package_registry.*` readiness CTEs narrow on
  `scope.collector_kind`, and `latest_vulnerability_planner_runs` is backed by
  migration 446's `workflow_runs_vuln_intel_latest_idx`.
- A central version pin (`central_version_declaration`, such as a NuGet
  `PackageVersion`) is never `package.consumption` evidence (#8824). The
  repository arm filters it with `storagepostgres.NotCentralVersionDeclarationSQL`
  after the index probe; the package-anchored arm reads the consumption
  sidecar, which never stores a pin. A repository with only pins therefore
  reports `owned_packages` missing. `package_dependency_gap_active` splices
  the same predicate into its probe, so a pip constraints direct-URL row
  (also `central_version_declaration`, #8821) never surfaces as a
  `dependency_source` unsupported target either (#9073).
- `package_manifest_active` (both payload shapes) and
  `package_dependency_gap_active` are repository-anchored only (#7088). Each
  starts from the repository's own scopes (`ingestion_scopes.source_key = $11`,
  which covers repository and `repository_ref` scopes) and probes
  `fact_records` once per scope through a LATERAL subquery. The `OFFSET 0`
  fence keeps that subquery unflattened, so the probe binds repository,
  scope and active generation in the Index Cond of migration 121's index
  (entity_metadata shape) or migration 159's (legacy top-level `config_kind`
  shape and the five gap kinds). Do not reintroduce a `$11 = '' OR` escape:
  under a generic plan it forces a probe of every active scope. Do not pin
  through `scope_id = 'git-repository-scope:' || $11`: that drops
  `repository_ref` scopes. Keep the gap `IN` list textually identical to
  migration 159's predicate, or the planner cannot prove the implication.
  PRECONDITION: the `source_key = $11` anchor reaches the same facts as the
  `repo_id` payload predicate only when every active git dependency-variable
  fact sits in a scope whose `source_key` equals the fact's payload `repo_id`.
  Collector-written scopes hold it (`buildScope` stamps both from `repo.ID`),
  and the gap CTE already relied on it (#7007); `scopestore.SourceKey` falls
  back to the scope id when scope metadata has no `source_key` and
  `parserfixture.Emitter` writes scopes with none, so such scopes drop out.
  On QA all 799 repository scopes satisfy it and a 50-scope sample of
  117,010 active `content_entity` rows had 0 violations (teammate-reported,
  2026-10-02); a fleet-wide fact-level count is NOT_CHECKED.
  Proof: `TestSupplyChainImpactReadinessRepoArmScopeLive` (scheduled, not run
  in CI) and the CI-run static guards in
  `readiness_repo_arm_static_guards_test.go`, which pin the three `OFFSET 0`
  fences, the `scope.source_key = $11` anchors, the absent `$11 = '' OR`
  escape, the three `generation_id` binds and `is_tombstone = FALSE` filters,
  the arm-1/arm-2 exclusivity, the empty-repository-implies-`$20` table test,
  and the match between both readers' predicates and the embedded
  migration's index predicate. `TestReadinessRepoArmExecutableTextIsPinned`
  also pins the full executable text of the three probes to
  `testdata/readiness_repo_arm_probes.golden`; a deliberate edit to either
  statement regenerates it with `-update-repo-arm-golden` and carries the plan
  proof. Evidence:
  (#7088).
- #12445: `exploitability_active` reads fact-first behind `OFFSET 0`: a
  CVE-anchored arm on `fact_records_vulnerability_active_cve_lookup_v2_idx`,
  and for unanchored reads a KEV arm and an EPSS arm on their kind-partial scan
  indexes (migration 477 adds the EPSS one). `vulnerability_source_snapshot_active`
  is `NOT MATERIALIZED`, so each keyed lateral probes only its target scope,
  and the `vulnerability.source_snapshot` family drives from the deduplicated
  configured, NVD-window, and GHSA-window scope set. `SelectRuntimeContextQuery`
  is three disjoint arms: the scope closure, a `reducer_ci_cd_run_correlation`
  seek on payload `repository_id`, and an exception arm over migration 476's
  partial index (see `supplyChainRuntimeContextExceptionPredicate`). Proof:
  `TestSupplyChainImpactRuntimeContextAnchoredUnionParityLive` and
  `TestSupplyChainImpactReadinessExploitabilitySnapshotParityLive`.
- #8989: `runtime_environment_matches` (`runtime_filter_environment_sql.go`)
  prunes grant-bearing environment reads by authorized repositories/scopes
  before probing environment (a payload `repository_id` seek, an
  allowed-scope closure probe, and the migration-476 exception arm),
  while unrestricted reads keep the environment indexes.
  `runtime_filter_repositories` still re-applies the decoded grant, so
  the overlapping arms cannot widen membership. Proof:
  `TestSupplyChainImpactRuntimeFilterEnvPruneDifferentialLive` and the
  restricted high-cardinality cases in
  `TestSupplyChainImpactRuntimeFilterPlansLive`.
- Image targets batch current digests, active registry lookups, SBOM components
  (joined to their active document by scope, generation, and document ID), and
  scan-tier `vulnerability.os_package` binary+`source_package` identities
  (attributed via authorized `scanner_worker.analysis`, #9685/#9691, #13075)
  unioned into the image target set before intersecting with other anchors
  (image-ref-only scan-tier reads also gate package-keyed advisory arms on `$14 <> ''`, #13144).
- Readiness JIT, per-group decomposition, and bounded generic-plan contract (#13146, #13165): `PostgresReadinessStore` calls `setJITOff` (`set_config('jit', 'off', true)`) transaction-locally inside its `REPEATABLE READ, READ ONLY` snapshot on both guarded-reader and `BeginTx` paths (never on no-tx fallback), sets transaction-local `set_config('join_collapse_limit', '5', true)` once on protected scanner-bearing snapshots, and runs decomposed per-group statements compiled from the shared CTE constants with raw-anchor gating (`source_health` first for fail-closed malformed-before-overflow precedence, then `advisory_exploitability`, `package_consumption_registry`, `image_scan_tier`, `unsupported_repo_package`, `unsupported_image`, and `govulncheck_source_state`; narrow non-tx `ReadinessQueryer` doubles keep the monolithic fallback). Under custom and `force_generic_plan` modes: `derived_request_skipped_packages` pre-matches `planner_skipped_packages` against `derived_request_keys` by scalar equality before `derived_vulnerability_source_totals`; `derived_vulnerability_planned_requested` filters to `ecosystem = 'os'` with scalar-only projections; `derived_vulnerability_source_matched` and `derived_vulnerability_source_kept` guard planned-scope and fleet-presence probes for non-OS rows; `sbom_attestation_active` (`target_image_digests CROSS JOIN LATERAL ... OFFSET 0`, literal `'reducer_sbom_attestation_attachment'` + `ANY($6::text[])`) and `sbom_component` (`OFFSET 0` document fence, literal `'sbom.component'` + `ANY($5::text[])`) keep partial-index seeks; and `os_package_active` anchors to deduplicated matched `scanner_worker` `(scope_id, active_generation_id)` keys with literal `'vulnerability.os_package'` + `ANY($15::text[])`.

- The winners-read cutover (`ReadFromWinners`,
  `WinnersReadEnv`) keeps output byte-identical
  between the legacy dedup and the maintained read model; the
  placeholder-binding test pins the production argument list.
- Since #10880 (migration 331) the winners row carries the payload and `source_confidence`, so the winners list read needs no `fact_records` payload join (`TestFindingsWinnersPayloadParityLive`); migration 332 backfills both columns for pre-existing rows so the read never serves the 331 defaults (`TestFindingsWinnersPayloadBackfillServesWithoutResweepLive`); slice 2b adds the same gate to the aggregates (`ReadFromWinners` on `PostgresAggregateStore`, `TestAggregatesWinnersParityLive`), with scoped-token calls staying on the legacy CTE as the list does; explain still reads facts, keeping the capability mixed. For unscoped `RouteWinners` count rollups (`AggregateFilter.isUnscopedRollup`, #12415), `CountSupplyChainImpactFindings` selects `AggregateWinnersUnscopedCombinedCountQuery` ($1 `IncludeSuppressed`, $2 `readAt`), reading only the eight columns covered by migration 479's partial index `supply_chain_impact_winners_rollup_cover_idx` (`WHERE winner_scope_id NOT LIKE 'image://derived/%'`) via Index Only Scan while preserving static-winner exclusion, effective suppression expiry, and identical `GROUPING SETS` output.
- For `RouteWinners`, `PostgresFindingStore.ListSupplyChainImpactFindings` builds active-predicate SQL (`BuildListFindingsFromWinnersQuery`, `#12313`) under `pgx.QueryExecModeCacheDescribe` instead of the static 32-parameter template (`ListFindingsFromWinnersQuery`, kept for `ListFindingsFromWinnersSupplementQuery` derivation and static parity pins), omitting inactive `runtime_filter_*` CTEs, unused keyset cursor subqueries, and `CASE WHEN` sort expressions so `(repository_id, severity_bucket, priority_score DESC, finding_id)` seeks directly on migration 451's composite index without JIT compilation.
- Setting `FindingFilter.OnlyEOL` narrows list reads across every route (`BuildListFindingsFromWinnersQuery` for `RouteWinners`, and `ListEOLFindings*Query` derived from the 32-parameter constants for `RouteLegacy`, `RouteSupportsGrant`, `RouteSupportsImage`, and `RouteWinnersSupplement`) to standalone `eol:*` findings and findings carrying a non-empty `eol_risk.status`, preserving the 32-argument non-EOL query constants untouched.
- The handler-driving tests that share helpers, fakes, or corpus with
  staying files remain in root package `query`: they
  drive the hub handlers through `Mount` there. Do not "reunite" them
  here; the probe, scope, and live suites that need no root helpers
  moved with the handlers to the hub package
  (`internal/query/supply/chain`).

The explanation headline (`buildSupplyChainVersionExplanation`) names the fix
of the release line containing the observed version (#9430). For a
`not_affected_known_fixed` finding with a blank scalar fix, the observation sits
outside every range, so the headline names the nearest Fixed event at or below
it (`passedLineFixedVersion`, #9854), the same nearest-Fixed choice the reducer
makes.

- Digest-scoped Kubernetes live namespace environment attribution (#12160) binds
  current `kubernetes_live_objects_current` Namespace rows (#12920 PR1; the
  `kubernetes_namespace_materialization` projector maintains them from
  `kubernetes_live.namespace` facts, `name` is the namespace because the row
  is cluster-scoped, newest `observed_at, object_id` per `(cluster_id, name)`
  wins when duplicate object rows exist, extracting `labels.environment` then
  `labels['app.kubernetes.io/environment']` through the `#5434` 12->9 canonical
  token gate; invalid/absent labels become `''`, and a newer unlabeled
  snapshot's `{}` labels supersede a labeled one) to active
  `reducer_kubernetes_correlation` digest facts (`outcome = 'exact'`,
  `provenance_only != true`) inside active `cluster` scopes (`scope_kind =
  'cluster'` -> active generation, never scanning historical correlation
  generations in grouped-inventory or runtime-filter reads; the correlation
  leg still reads facts). Runtime-filter
  digest CTEs (`runtime_kubernetes_environment_matches` and
  `runtime_filter_digests`) gate every scan arm on `environmentParam <> ''` (and
  canonical vocabulary membership) so default unfiltered requests under
  `force_generic_plan` short-circuit with `One-Time Filter` and execute zero k8s
  scans. Runtime-context digest lookups
  (`SelectKubernetesNamespaceEnvironmentsByDigestQuery`) drive from
  `candidate_digests` over `fact_records_kubernetes_correlation_image_lookup_idx`,
  then probe only the page's matched `(cluster_id, namespace)` pairs
  (`digest_namespace_pairs`) via a pair-bounded `LATERAL` probe over
  `kubernetes_live_objects_current` (core `v1` cluster-scoped Namespace rows
  on an active cluster scope, `(observed_at DESC, object_id DESC)`, `LIMIT 1`,
  labels decoded as above, `canonical_env <> ''` checked outside; never
  scanning unrelated fleet namespaces), and combine correlation/namespace
  streams via `UNION ALL` + `GROUP BY` to avoid quadratic Nested Loops under
  `force_generic_plan`. Migration 428's fact index stays until deployed
  binaries stop reading it. A partial generation that omits a namespace
  retains its read-model row until a complete snapshot or tombstone prunes it.
- Digest-scoped ECS deployment-account environment attribution (#12341) binds
  active `aws_image_reference` facts with `service_kind = 'ecs'` (ECS
  running-task observations; ECR scanner `service_kind = 'ecr'` rows are
  registry inventory, not deployment evidence, and never attribute) on
  manifest/image digest, bucketing by the deploying boundary `account_id`
  (never `registry_id`; one digest replicated across regions stays one
  bucket). The grouped leg (`groupedInventoryAWSImageReferenceEnvLeg`,
  `repository_id ''` like the Kubernetes leg) and the runtime-filter arm
  (`runtime_aws_environment_matches` into `runtime_filter_digests`) carry the
  same account match, tombstone/active-generation guards, and scope-id-only
  grant, so the account bucket equals the count route for `environment=X`.
- Scoped cluster+repository authorization fails closed: both the correlation
  cluster scope (`corr_scope_id`) and namespace cluster scope (`ns_scope_id`) must
  be in `$18/$19` grants (`$2/$3` on runtime-context lookup). In
  `grouped_inventory_supports.go`, `groupedSupportsHiddenSQL` marks digest-mapped
  groups `partial` (`hidden_by_grant = true`) both when a cluster correlation or
  namespace pair is ungranted AND when any active non-suppressed, non-derived
  static finding support sharing `subject_digest` is outside the caller's grant
  (probed under an `OFFSET 0` fence via migration 427's
  `supply_chain_impact_finding_supports_subject_digest_idx`).

## Related docs

- `DecodeFindingRow` and `BuildFindingResult` also decode additive
  `subject_kind`, `subject_id`, `host_instance_id`, and `eol_risk` metadata
  (top-level or under `provenance`) for AMI/host SBOM, SSM host, and
  Java/framework lifecycle risk exposure.
- [HTTP API Reference](../../../../../docs/public/reference/http-api.md)
- [Telemetry](../../../../../docs/public/reference/telemetry/index.md)
