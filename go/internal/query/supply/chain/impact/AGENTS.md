# Agent instructions: impact

Read `doc.go` and `README.md` first.

## Invariants

- The source-state candidates CTE MUST keep its live-instance `EXISTS`
  filter before `LIMIT 200` (#9420), and its literal scope-id to source pairs
  MUST parse through `vulnsource.SourceForScopeID` (pinned by
  `TestReadinessSourceScopeTableAgreesWithSharedSourceParser`).
- MUST NOT import root package `query`. Root's
  `compat_supply_chain.go` already imports this package for its
  compatibility aliases, so the reverse import cycles. If a change needs
  something only root exposes, either a leaf equivalent already exists
  (`querycontract`, `decode`) or it does not belong in this family;
  ask before adding one.
- The capabilities (`supplyChainImpactFindingsCapability`,
  `supplyChainImpactExplanationCapability`) are registered in ROOT
  (`contract_supply_chain.go`), not here — root owns the router and always
  links into production. This package only declares the read models.
- The decode wrappers return `*decode.Error` via `decode.New`, and normalize
  an empty schema version to `decode.DefaultSchemaMajorVersion`. Do not
  re-fork either into this package.
- `supplyChainImpactFindingMaxLimit` (200),
  `maxSupplyChainRuntimeEnvironmentCandidates`
  (= the finding limit), `serviceCatalogCorrelationFactKind`,
  `cicdRunCorrelationFactKind`, `compactStrings`,
  `firstNonEmptyString`, `appendUniqueString`, `stringMapVal`,
  `supplyChainFactDecodeInput`,
  `supplyChainSchemaEnvelope` and the six source-fact wrappers plus the
  component-evidence seam are family-local copies of trivial root values.
  They MUST stay behavior-identical to their root sources (named in each
  provenance comment). Do not extend them with family-specific semantics;
  add a new helper instead.
- `FindingFilter` MUST carry an anchor: `HasScope`
  gates the store, and the staying root handlers gate before it.
  Widening either gate enables unscoped reads over the whole impact
  corpus.
- The findings SQL MUST keep its bounded placeholder-bound shape: the hub's
  placeholder-binding test (`runtime_filter_args_test.go`) parses
  `impact/findings.go` and pins the
  production `QueryContext` argument list against both list-query
  variants. Adding a placeholder without updating the production call
  (or vice versa) fails that test by design.
- `GroupedInventoryStore` (`grouped_inventory.go`, #9873) is a separate port
  from `AggregateStore` and MUST stay separate: it serves the service,
  workload, and environment dimensions, resolved at read time with the same
  runtime-filter join and grant predicate the matching filters use. Its
  `GroupCompleteness` set is closed (`complete`, `partial`, `unattributed`,
  `read_model_unavailable`); the unattributed bucket is `Value ""` with
  `Unattributed true` and is never complete. An implementation answers
  `ErrGroupedInventoryReadModelUnavailable` instead of falling back to
  another read shape. Do not add its dimensions to `InventoryDimension`: the
  five single-valued dimensions keep their one-column `GROUP BY`.
- `AggregateStore` (`aggregates.go`, #11169) answers
  `ErrAggregateReadModelUnavailable` instead of falling back to the legacy
  CTE whenever a winners-eligible call finds the winners watermark absent,
  stale, or unprobed: exact totals and buckets cannot be labeled partial, so
  an unavailable model fails visibly as 503 rather than serving an
  approximate answer. The gate-off and unscoped existence-filter paths keep the
  legacy read and MUST NOT issue the watermark probe. A scoped-token call with the
  gate on reads the per-support table (`aggregates_supports_queries.go`), probes
  the supports readiness predicate instead of the watermark, and answers
  `ErrAggregateReadModelUnavailable` that also matches
  `ErrFindingSupportsUnavailable` while the table is not ready.
- The supports reads (`findings_supports_queries.go`,
  `aggregates_supports_queries.go`, `grouped_inventory_supports.go`,
  `explain_supports.go`, #10880 PR-B2a) serve every scoped-token call and a public
  `finding_id` explain. They are derived from the shipped legacy query by marker
  surgery and MUST stay derived: a marker the legacy text loses fails package
  initialization, and each marker has a test that loses it. They share one source
  CTE builder (`supportsSourceCTE`). The list text is pinned byte-identical across
  refactors. They MUST apply the grant to the support row first (two index arms),
  pick the canonical copy among the granted copies, then apply rank filters
  (ruling Q2), and MUST refuse with `ErrFindingSupportsUnavailable` while
  `SupplyChainImpactSupportsReady` is false: no winners or fact fallback. Any new
  supports read needs a plan-shape check in `supports_plan_shape_live_test.go`
  that fails on a sequential scan of the table.
- The identity-first explain (`buildExplainIdentityFirstQuery` in `explain_decide_first.go`, #11370) serves an
  ungranted finding id with no CVE, advisory or image reference. Its fence MUST
  stay one arm per legacy identity disjunct (fact id, finding id, canonical key,
  canonical key of the named fact) with selectors and authority as filters, and
  the canonical-key arms MUST stay on migration 370's
  `supply_chain_impact_finding_supports_canonical_key_idx`. The shape is pinned
  by `explain_identity_first_test.go` and the plan by
  `explain_identity_first_live_test.go`. With the gate on, no explain call that
  `ExplainSupplyChainImpact` accepts may read finding rows from `fact_records`
  (`TestGateOnExplainNeverReadsFindingFactsForAReachableCall`).
- `PostgresGroupedInventoryStore` (`grouped_inventory_postgres.go`,
  `grouped_inventory_sql.go`) reads only the winners table. It MUST NOT
  join the operator-override facts per finding (the measured #9873 CTE cost)
  or fall back to the CTE when the gate is off. Its workload map MUST keep the
  `entity_keys` leg, because the `workload_id` filter matches through it. The
  map grant uses `COALESCE(..., FALSE)`, so an empty grant array bound as NULL
  still marks a hidden repository's bucket partial. A scoped request MUST use
  the supports variant (`groupedInventorySupportsQuery`). Its hidden-bucket CTE
  MUST read the supports with only the static-authority and grant predicates, so a
  request filter cannot act as an oracle on hidden findings.
  A request filter there would let a caller flip completeness by varying the
  filter, an oracle on hidden findings. Counts stay granted and filtered, and
  a bucket with no granted finding MUST NOT appear. The live parity proof
  (`grouped_inventory_postgres_live_test.go`) pins every bucket to the count
  route for filter=X.
- Derived release coverage (`readinessDerivedReleaseMatchCTE`, #10015) MUST
  decide from state rows. The latest planner run is one limit-sized window of
  the installed fleet, so it MAY add a pending row for a release it names and
  MUST NOT make any state row stop counting because it does not name it. The
  one removal reads state alone: a scope id with no `release=` parameter at all
  stops counting once a real state row with a release exists for the same
  instance, package and distro. Key that on the scope id, never on an empty
  release value. `TestSupplyChainImpactReadinessDerivedStateOnlyRulesLive/VerdictIgnoresPlanWindowLive`
  and the rotation test pin it.
- A non-fresh Alpine release with no active installed package carrying it MUST
  retire (#10135): the fleet probe (`readinessDerivedReleaseFleetProbeCTE`)
  checks each resolved triple against the active `vulnerability.os_package`
  facts by installed name or source name with the coordinator's
  major.minor release line, and only a triple neither arm carries reads fresh.
  The probe MUST stay a batched per-triple EXISTS over migrations 281-282 (no
  sequential scan, no new placeholder), and the retired release MUST surface in
  `retired_releases`, never in `incomplete_reasons`.
  `TestSupplyChainImpactReadinessDerivedReleaseFleetLive` pins it.
- Files must stay under 500 lines. `readiness.go`
  (489), `aggregates.go` (465),
  `findings.go` (458), and
  `readiness_postgres_query.go` (438) are the ones
  to watch; split by concern (decode, grouping, SQL legs) rather than
  growing them.

## Exported symbols and why each is exported

Every export below names a staying root caller, an external `query.X`
caller, a method call site, or a carried pre-existing export — no
speculative API. Do not export a new symbol without adding its caller
to this list.

- Store constructors `NewPostgresFindingStore` (plus
  the `WithReadModel` and `WithReadStore` variants),
  `NewPostgresAggregateStore` (plus
  the `WithReadModel` and `WithReadStore` variants, the latter carrying
  the #10880 slice-2b winners gate),
  `NewPostgresReadinessStore`,
  `NewPostgresReadinessStoreWithReadStore`,
  `NewPostgresVulnerabilitySuppressionMutationStore` — `cmd/api` and
  `cmd/mcp-server` wiring via the root aliases, plus the staying root
  store tests. The queryer ports (`FindingQueryer`,
  `AggregateQueryer`,
  `ReadinessQueryer`) are the constructor parameters
  those call sites name.
- Store ports and structs (`FindingStore`,
  `AggregateStore`, `ExplanationStore`,
  `ReadinessStore`,
  `VulnerabilitySuppressionMutationStore`, the four Postgres structs) —
  the `SupplyChainHandler` fields, the staying probes, and `cmd/*`
  wiring via the root aliases.
- Readiness fail-closed causes (`ErrReadinessSourceTargetsMalformed`,
  `ErrReadinessSourceTargetsOverflow`, `ErrReadinessConsumptionKeysNotReady`,
  the `ReadinessUnavailableCause*` constants, and `ReadinessUnavailableCause`)
  — the parent `chain` findings and explain handlers log the bounded cause
  on the WARN `readiness_snapshot` stage line (#9227).
- Row/filter/result values (`FindingFilter`,
  `FindingRow`, `FindingResult`,
  `EvidenceFact` and its summary,
  `ExplanationFilter/Row/Result/Anchors/Freshness`,
  `AggregateFilter/Count`,
  `AggregateFreshness`, `AggregateInventoryPage`,
  `ErrAggregateReadModelUnavailable` (#11169: the aggregate fail-closed
  sentinel, answered as 503 by the `chain` count/inventory handlers),
  `InventoryRow/Dimension`,
  `PathHop`, `Remediation`,
  `Provenance`, `TargetScope`,
  `ReadinessEnvelope/Query/Snapshot/State`) — the
  staying handlers, probes, investigation packets, `serviceintelhttp`,
  `internal/cli`, and the staying root tests.
- Builders (`BuildExplanation` and its no-evidence /
  ambiguous variants, `BuildReadiness` and its
  unavailable variant, `BuildFindingResult`) — the
  staying explain/findings handlers, the investigation packets, and
  the probe tests.
- Request helpers (`RequestedProfile`,
  `FilterProfile`, `RequiredFindingLimit`,
  `ParseIncludeSuppressed`,
  `IsSupportedSuppressionState`,
  `ParseScannerSeverity`, `FindingsScannerFilters`,
  `ExplanationScannerFilters`,
  `RejectUnsupportedVulnerabilityScannerFilters`,
  `SecurityAlertScannerFilters`, `FirstNonEmptyQueryParam`,
  `TrimExplanationFilter`,
  `ExplanationAmbiguousCandidateCount`,
  `FindingReadinessScope`, `PriorityFilter` with
  `ValidPriorityBucket` and
  `OptionalMinPriorityScore`) — the staying
  findings/aggregates/explain handlers, the security-alert handlers,
  the investigation packets, and `sbom_attachments.go`.
- Decode/normalize entry points (`DecodeFindingRow`,
  `DecodeRemediation`,
  `NormalizeSort`, `ReadinessMissingContains`,
  `AddRuntimeContextFact`,
  `RecordRuntimeEnvironmentEvidence`) — the staying root
  unit tests pinning decode and grouping behavior.
- SQL texts and kind/query consts (`ListFindingsQuery`
  and its winners variant, `ExplainFindingQuery` and
  its public-ID variant, the aggregates texts and their winners
  variants, the readiness/runtime/suppression
  texts, `FindingFactKind`,
  `RuntimeContextFactKinds`,
  `WorkloadIdentityFactKindQuery`,
  `PlatformMaterializationFactKindQuery`,
  `SuppressionReadAt`,
  `AggregateMaxLimit`, the inventory-dimension and
  canonical-key consts) — the staying root SQL-shape tests and the
  lockstep schema test.
- Grouped-inventory port (`GroupedInventoryStore`,
  `GroupedInventoryDimension` with its three consts and
  `ParseGroupedInventoryDimension`, `GroupCompleteness` with its four consts
  and `Valid`, `GroupedInventoryRow`, `GroupedInventoryPage`,
  `GroupedInventoryFreshness`, `ErrGroupedInventoryReadModelUnavailable`,
  `UnattributedMissingEvidence` and the `GroupedMissingEvidence*` reasons) —
  the parent `chain` grouped-inventory handler, the OpenAPI lockstep test, and
  `PostgresGroupedInventoryStore`.
- `WinnersFreshnessWindow` — the parent `chain` findings handler aliases it,
  so the findings list and the grouped read share one stale threshold.
- `ReadRouteObserver` (with `Route`) and `WithReadRouteObserver` — the
  parent `chain` findings, aggregate, grouped-inventory, explain, and packet
  handlers scope an observer to their store read so `countRoute` records
  `read_route` for the `supply_chain_query.stage_completed` log (#11493).
- `PostgresGroupedInventoryStore` and
  `NewPostgresGroupedInventoryStoreWithReadStore` — `cmd/api` wiring
  (`newSupplyChainHandler`, gated by `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ`).
- Vocabulary consts (profile precise/comprehensive, readiness states,
  evidence families, missing-evidence reasons, unsupported-target
  kinds, freshness labels, `ServiceCatalogAnchorMissingReason`,
  `ServiceCatalogCorrelationMissingReason`, the environment-evidence
  deploy_event/declared vocabulary, `ReadinessStateReadyWithFindings`
  for compparity, `WinnersReadEnv` and
  `WinnersReadEnabled`) — the staying handlers,
  tests, and external callers that name the exact wire values.
- Relocated runtime-evidence types (`RuntimeContext`,
  `RuntimeContextResult`,
  `RuntimeEnvironmentEvidenceProbe`,
  `RuntimeEnvironmentCandidate`,
  `KubernetesRuntimeWorkloadRef`, `KubernetesRuntimeProbeMetadata`,
  `VulnerabilitySuppressionMutationResult`) — the moved rows that
  name them, via `type X = impact.X` root aliases for the staying
  probes. The declarations moved here because this package cannot
  import root; the behavior is byte-identical.
- Store/query methods (`ListSupplyChainImpactFindings`,
  `CountSupplyChainImpactFindings`, `SupplyChainImpactInventory`,
  `ExplainSupplyChainImpact`, `ReadSupplyChainImpactReadiness`,
  `ListSupplyChainImpactRuntimeContext`,
  `ListSupplyChainImpactRuntimeEnvironmentEvidence`,
  `UpsertVulnerabilitySuppression`,
  `SupplyChainImpactWinnersWatermark`, `HasScope`,
  `HasBoundedScope`, `ReadinessScope`) — called through interfaces
  and receivers, never package-qualified; the staying doubles
  implement them.
- Carried pre-existing exports (row/response struct types,
  `ExplainFindingByPublicIDQuery` companions,
  closed-vocabulary members with no current outside caller such as
  `EvidenceFamilySBOMAttestation`,
  `EvidenceFamilyScannerWorkerAnalysis`,
  `EvidenceFamilyVulnerabilityOSPackage`,
  `MissingEvidencePackageRegistryMetadata`,
  `ListReadinessQueryCore`,
  `SourceStateWindow`,
  `VersionResolutionCorroboration`,
  `ProviderAlertAnchor`) — exported before the move and
  kept exported; do not unexport without checking both suites.

## Where the tests live

Seventeen paired unit-test files moved here with the read models
(`*_test.go` beside their subjects): deployment-tier, nuget
readiness, package-metadata freshness, container-identity live,
scan-tier (unit + explain-live), result performance, runtime-context
store, runtime-environment store live, runtime filter (unit), runtime
malformed IDs, source state, version resolution, runtime-repository
SQL, suppression expiry query, and the suppression paths-performance
and plan-proof live tests.

Everything else stays in root package `query` for this lane — do not
"reunite" it here:

- Handler-driving tests that share helpers or fakes with staying files
  (aggregates, explain, findings, readiness-handler, scope, scanner
  contract/filters, suppression mutation, remediation, reachability,
  priority, profile): they drive the hub handlers through `Mount` from
  root and reach moved symbols as `impact.X`.
- Tests sharing doubles or corpus with staying files
  (`explanationFact` and the path asserts in `explain_test`,
  `recording*` stores in the handler tests, `openScopeQueryerTestDB`,
  `explanationFact`-adjacent remediation/operational-anchor/catalog
  tests): splitting them would fork the helpers. The probe, scope, and
  live suites that need no root helpers moved with the handlers to the
  hub package (`internal/query/supply/chain`).
- The live-filter and live-authority cluster (`runtime_filter_live`,
  `runtime_filter_plan_live`, `runtime_filter_args`,
  `runtime_filter_plan_helpers`, `runtime_normalization_live`,
  `suppression_authority_*_live`, `runtime_context_scope_live`,
  `runtime_repository_precedence_live`): bound to the shared live seeders
  (`seedSupplyChainRuntimeFilterLiveFacts`,
  `insertSupplyChainRuntimeFilterFact`), corpus consts
  (`runtimeFilterLive*`, `suppressionAuthorityLive*`), and the scope-live
  assert helper, so the whole cluster moved together to the hub package.
  Only `runtime_digest_route_live` stays in root: it drives the hub
  handler through `Mount` with the staying `recording*` stores.
- The SQL-shape, decode, and placeholder tests pin moved texts from
  root as `impact.X` (including the hub's placeholder-binding test, which
  parses `impact/findings.go` by its
  new path).

## Shared test fixtures

`testutil` holds the fixtures both this package's tests and root
need. Put a new shared fixture there rather than copying it. Reuse
its doubles; never redeclare them.

## Common changes

- New impact filter dimension: add the predicate to the list query
  legs AND the winners variant, extend the `FilterProfile`/sort
  normalization, and extend the root placeholder-binding test and the
  SQL-shape tests. All of them, or the dimension silently drifts.
- New readiness evidence family: add the family const, the SQL leg,
  the normalization branch, and the readiness tests on both sides
  (moved unit + staying handler tests).
- New source-fact kind on the explain path: add the typed wrapper in
  `decode_helpers.go`, the accumulator branch in
  `decodeSupplyChainComponentEvidence`, and extend the decode tests.
  If the sdk struct does not declare a field the response reads, the
  read stays raw with a struct-gap comment (advisory precedent).
- Govulncheck scanner state (#10029) is a synthetic source-state
  candidate, not a stored row: the scan path writes no
  `vulnerability_source_states` row, so
  `govulncheck_scanner_state_candidates` builds one aggregate partial
  `govulncheck`/`gomod` row per scope from unfinished
  `go_reachability` warnings naming the request repository
  (`payload->>'repository_id' = $11`), with `last_error_class` naming
  the failure class. A scope a stored govulncheck row covers keeps that
  row (`NOT EXISTS`); a finished scan and another analyzer's warnings
  contribute nothing; the row fires only on repository-anchored reads.
  Module-scoped warnings count only with a byte-equal same-scope
  `go_module_evidence` row naming that go.mod (#11002); blank stays
  repository scope. The envelope reports `govulncheck:partial` in its
  incomplete reasons.
- Touching a family-local copy: change the root source and the copy
  together and grep for both names — they are duplicated by
  necessity, not by choice.
