# securityalert

## Purpose

Reconciles provider-reported repository security alerts (GitHub Dependabot
and equivalent collectors) against Eshu-owned dependency consumption and
supply-chain-impact evidence, and publishes a durable per-alert comparison
verdict without itself promoting an alert into impact truth. This package
moved out of the flat `internal/reducer` root under issue #6061 and owns the
`security_alert_reconciliation` reducer domain.

## Ownership boundary

**Owns:**

| piece | file | what it does |
|---|---|---|
| `BuildSecurityAlertReconciliations` / `WithQuarantine` | `reconciliation.go` | the entry points that build one decision per decoded provider alert |
| `SecurityAlertReconciliationDecision` | `reconciliation.go` | the family's canonical output row |
| `ManifestConsumptionExtractor` | `reconciliation.go` | the injected manifest-matching seam; see Gotchas / invariants below |
| classification | `reconciliation.go` (`classifyProviderSecurityAlert`) | matched/unmatched/stale/dismissed/fixed/provider_only/unsupported/ambiguous outcome logic |
| triage | `reconciliation_triage.go` | unsupported-ecosystem detection and missing-evidence records |
| observed-version resolution | `reconciliation_observed_version.go` | resolves and validates the observed installed version against manifest evidence |
| typed decode | `reconciliation_decode.go` | decodes `security_alert.repository_alert` through the `schemadecode` seam, strict (quarantining) and lenient variants |
| `SecurityAlertReconciliationHandler` | `reconciliation_handler.go` | the reducer handler: fact loading, dedup, pending-impact deferral, quarantine recording |
| impact fence | `reconciliation_impact_fence.go` | `resolveImpactWait`: the non-counting wait while the same scope generation's `supply_chain_impact` work is in flight, the counting wait below the handler cap, and the visible give-up at it (#8827) |
| `SecurityAlertReconciliationDomainDefinition` | `reconciliation_domain.go` | the additive domain registration |
| `PostgresSecurityAlertReconciliationWriter` | `reconciliation_writer.go` | the batched Postgres fact writer |
| `SecurityAlertReconciliationStatus` and its constants | `reconciliation_status.go` | the comparison outcome enum |
| `ProviderSecurityAlert` / `SecurityAlertConsumption` / `SecurityAlertImpact` | `reconciliation_types.go` | the decoded alert, dependency-consumption, and impact-evidence shapes the matching logic joins |

**Does not own:** matching a provider alert against repository
manifest/lockfile dependency evidence. That decode and
package-identity-normalization logic belongs to the package correlation
family, and a family subpackage may never import the reducer root (nor does
this package import a sibling family directly) — see "The
manifest-consumption seam" under Gotchas / invariants below.

## Exported surface

| symbol | what it is |
|---|---|
| `SecurityAlertReconciliationDecision` | the decision record |
| `BuildSecurityAlertReconciliations` / `BuildSecurityAlertReconciliationsWithQuarantine` | the pure decision builders |
| `ManifestConsumptionExtractor` | the injected manifest-matching function type |
| `SecurityAlertReconciliationHandler` | the reducer handler |
| `SecurityAlertReconciliationDomainDefinition` | the additive domain registration |
| `ImpactProducerReadiness` / `ImpactProducerState` | the injected port reporting the same scope generation's `supply_chain_impact` work by status; the Postgres store is `storage/postgres/readiness/producer.ImpactStore` |
| `ImpactNotReadyFailureClass` | the non-counting failure class of the in-flight wait, enrolled in `nonCountingReducerRetryFailureClasses` |
| `ImpactWaitDeferredInFlight` / `ImpactWaitGaveUpUnmatched` / `ImpactWaitGaveUpBoundExceeded` / `ImpactWaitProducerSettled` | the closed outcome set of `eshu_dp_security_alert_reconciliation_impact_wait_total` |
| `PersistedImpactWaitOutcomes` | the closed set a reconciliation row may carry as `impact_wait_outcome` (#8956): the two give-up outcomes; the query OpenAPI enum is pinned to it |
| `SecurityAlertReconciliationWriter` / `SecurityAlertReconciliationWrite` / `WriteResult` | the writer interface and its publication I/O |
| `PostgresSecurityAlertReconciliationWriter` | the Postgres writer implementation |
| `SecurityAlertReconciliationStatus` and its constants | the comparison outcome enum |
| `SecurityAlertReconciliationMissingEvidence` | the structured evidence-gap record |
| `SecurityAlertReconciliationFactFilter` | bounds active-evidence loading for one intent |
| `ProviderSecurityAlert` / `SecurityAlertConsumption` / `SecurityAlertImpact` | decoded evidence shapes exported for the reducer root's manifest-consumption bridge and supply_chain_impact's finding seeding |
| `ExtractProviderSecurityAlerts` / `ExtractProviderSecurityAlertsWithQuarantine` | the lenient and strict decode entry points, exported for the reducer root's evidence-scoping fence and finding seeding |
| `ExtractSecurityAlertConsumptions` | the non-manifest consumption extractor, exported for `supply_chain_impact`'s finding seeding |
| `SecurityAlertRepositoryScopeMatches` / `SecurityAlertPackageNameCandidates` / `SecurityAlertIDMatches` | matching primitives exported for the reducer root's manifest-consumption bridge and `supply_chain_impact` |
| `SecurityAlertSupportsKeyMatches` | the scoped supports drain's Go key predicate, called by `internal/storage/postgres`: keeps the support rows the admission predicate can accept (package IDs canonicalized via `packageidentity`, combined CVE/GHSA IDs case-folded against `cve_id`, `advisory_id`, and `provenance.advisory_sources` like `SecurityAlertIDMatches`) |
| `securityAlertReconciliationIndex.matchImpact` (unexported) | picks the impact a `matched` decision reports in O(1) indexed time (#12475): among admitted impacts matching repository, package, and CVE/GHSA, those whose version the alert's manifest holds rank first (all of them when none does), by the most severe status, then the lower fact id; `selectSecurityAlertConsumptionForImpactCandidates` then points the decision's dependency evidence at that version's row when the alert's manifest holds it; in the fallback it keeps the manifest's own row (#11121) |
| `ExactSecurityAlertConsumptions` / `SelectSecurityAlertConsumption` | the exact candidate set and the pick rule (newest `ObservedAt`, then lower fact id) behind reconciliation consumption matching, with its ambiguity bit; `supply_chain_impact` splits the set by observed version and picks once per version (#11121). Reconciliation still makes one pick per alert. |

See `doc.go` for the full godoc contract.

## Dependencies

- `internal/facts` — the fact envelope and fact-kind types the decode and
  extraction seams read
- `internal/packageidentity` — package-identity normalization used by triage
  and observed-version resolution
- `internal/reducer/contract` (aliased `reducercontract`) — the
  `Intent`/`Result`/`Domain` shapes `SecurityAlertReconciliationHandler.Handle`
  implements
- `internal/reducer/factdecode` — quarantine handling
  (`QuarantinedFact`, `PartitionDecodeFailures`, `RecordQuarantinedFacts`)
- `internal/reducer/factload` — the scoped fact loader the handler uses to
  pull active evidence
- `internal/reducer/factwrite` — the batched fact-row writer
  `PostgresSecurityAlertReconciliationWriter` is built on
- `internal/reducer/payloadcore` — payload accessor and string-normalization
  helpers
- `internal/reducer/schemadecode` — the typed
  `security_alert.repository_alert` decode seam
  (`DecodeSecurityAlertRepositoryAlert`)
- `internal/telemetry` — the `Instruments` the handler records quarantine and
  execution metrics through
- `internal/truth` — the `TruthContract`/`Layer` types the domain
  registration declares (comparison state only; provider alert state is
  never impact truth)
- `sdk/go/factschema` — the `FactKindReducerPackageConsumptionCorrelation`
  constant used to identify consumption evidence
- `sdk/go/factschema/securityalert/v1` (aliased `securityalertv1`) — the
  typed `RepositoryAlert` payload shape the decode seam returns

No dependency on the reducer root, and none of the root's other family
subpackages.

## Telemetry

Facts rejected for a malformed payload feed the shared
`eshu_dp_reducer_input_invalid_facts_total` counter through
`factdecode.RecordQuarantinedFacts` instead of a family-specific one, and
the reducer executions that run this handler stay covered by
`eshu_dp_reducer_executions_total`, `eshu_dp_reducer_run_duration_seconds`,
`eshu_dp_reducer_handler_duration_seconds`, and
`eshu_dp_reducer_queue_wait_seconds`. Each pass also emits a structured INFO
progress log (`security alert reconciliation pass completed`) carrying
`partitioned`, `trigger_load` (`partition_indexed` or `generation_kinds`;
#12962), `manifest_load` (`repository_scoped`, `package_fleet`, or `none`;
#12989), `batches`, `alerts_loaded`, `alerts_admitted`,
`decisions_written`, `waiting_impact`, `outcome`, and per-stage durations
(`load_duration_seconds`, `match_duration_seconds`, `write_duration_seconds`,
`duration_seconds`), and populates `Result.SubDurations` (`load`/`match`/`write`)
and `Result.SubSignals` (`alerts_loaded`/`alerts_admitted`/`decisions_written`/
`batches`, plus `partition_index`/`partition_count` when partitioned; #12475).
The package emits one counter registered in `internal/telemetry`,
`eshu_dp_security_alert_reconciliation_impact_wait_total{domain,outcome}`, from
`reconciliation_impact_fence.go` (#8827): `deferred_in_flight`,
`gave_up_unmatched`, `gave_up_bound_exceeded`, `producer_settled` (#8956). The
defer and the settled write log at INFO and the give-up at WARN with
`scope_id`, `generation_id`, and `impact_wait_outcome`; a give-up also sets
`sub_signal_impact_wait_gave_up` on the success line. See
[Security Alert Reconciliation Impact Wait](../../../../docs/public/reference/telemetry/graph-read-safety.md#security-alert-reconciliation-impact-wait).

## Gotchas / invariants

### Scanning alert read model (#12257)

An optional `ScanningAlertProjector` hook projects
`security_alert.code_scanning_alert` and
`security_alert.secret_scanning_alert` facts into
`security_scanning_alerts_current` (`scanning_alert_projection.go`). It runs
after partition filtering and before evaluation, so an impact-wait deferral
cannot skip it, and only on an unpartitioned intent or partition 0, so a
partitioned generation projects once. It loads its kinds separately through
`factload.LoadFactsForKinds`. Its quarantine merges into the handler's list
with `factdecode.DedupeQuarantined`. Rows are metadata only; a secret scanning
payload with an undeclared key, such as a raw secret, is quarantined.

The read-model queries, `get_service_story` posture, and scoped repository
grants filter `security_scanning_alerts_current.repository_id` on the
canonical `repository:r_<hex>` id (#12784). When any scanning alert or
tombstone carries a non-canonical `repository_id`, the hook passes the
projector the same fail-closed resolver the alert graph uses (below), so
resolved rows are stored under the canonical id with the raw provider id on
`provider_repository_id`, and the store deletes the row an earlier
projection stored under the raw id. Unresolved or ambiguous alerts keep the
raw id and are counted in the projector's completion log. The read model and
the graph share one catalog read per pass (`alertRepositoryCatalog`). On an
unpartitioned `scope_retirement` intent (#9071), `projectScanningAlerts` calls
`PurgeRetiredScopeScanningAlerts` instead of loading scanning alert facts so
both `security_scanning_alerts_current` and
`security_scanning_alert_coverage_current` clear under the retirement fence.

### Alert graph (#12258)

An optional `GraphProjector` hook (`graph_projection.go`) runs right after the
scanning read model, under the same unpartitioned-or-partition-0 gate. It
loads the dependency, code scanning, and secret scanning alert kinds with its
own kind load and projects metadata-only `SecurityAlert` nodes with
`FLAGS_REPOSITORY` and `REFERENCES_ADVISORY` edges. Its error fails the
intent.

Alert facts carry a provider-scoped `repository_id`
(`security-alert:github:<org>/<repo>`), while `Repository.id` in the graph is
canonical (`repository:r_<hex>`). The hook therefore hands the builder a
resolver over the active repository catalog (`ListActiveRepositoryFacts`,
the same index the reconciliation's #12420 repository mapping reads). An
already canonical id (`repository:` plus a non-empty suffix) is kept.
Otherwise the resolver tries the exact catalog id, then the alert's
org-qualified slug (the provider `org/repo` slug or an `org/repo`
`repository_name`) against catalog slugs only. A qualified alert that misses
falls back to its short names (`repository_name`, then the slug's last
segment) only against repositories that carry no org-qualified slug, so
`other-org/api` never attaches to `example-org/api` through the short name
`api`. An alert with no org qualifier matches its short name against the
whole catalog, and an alert whose id and name qualify different
repositories is unresolved. The first key that names any repository
decides, and two or more repositories are ambiguous. A resolved alert carries
the canonical id on `SecurityAlert.repository_id` and its `FLAGS_REPOSITORY`
anchor, so the repository retirement cascade
(`storage/cypher/retirement_retract.go`) deletes it. An unresolved or
ambiguous alert keeps its node and the provider id but owns no
`FLAGS_REPOSITORY` edge. The catalog is read only when some alert is not
already canonical. The WARN-or-INFO log `security alert graph repository
resolution` reports `repositories_resolved`, `repositories_unresolved`,
`repositories_ambiguous`, `repository_catalog_loaded`, and
`repository_catalog_size`; the graph metric counts the same alerts as
`unresolved_skipped` and `ambiguous_skipped`.

### Org-wide partitioning, bounded batching, and incremental ready writes (#12475)

Large multi-repository `security_alert` generations emit deterministic `:part:`
intents carrying `partition_repository_ids`, `partition_index`, `partition_count`,
and `include_unscoped_alerts` (true only on partition 0 so malformed alerts
missing `repository_id` quarantine exactly once). Partitioned intents isolate on
their own `security_alert_reconciliation` queue conflict domain keyed by
`EntityKey`, while single-repository intents keep `(scope, scopeID)`.

Inside `Handle`, the handler filters trigger facts to the partition's
repositories, strips foreign `security_alert.repository_alert` rows returned by
shared active-evidence SQL OR arms, chunks large unpartitioned passes into
bounded batches (`<= 250` alerts and `<= 10` repositories per batch), and
classifies alerts in O(N) via `securityAlertReconciliationIndex`. When a pass
contains already-final decisions (`matched`, `dismissed`, `fixed`, `stale`,
`provider_only`, `unsupported`, `ambiguous`) alongside alerts still waiting on
an in-flight `supply_chain_impact` work item, the handler persists the ready
decisions before returning the non-counting deferral error so `reducer_readback`
flips `available` without committing waiting alerts prematurely.

Indexed partition load (#12962): every partition used to read the whole
generation's trigger kinds and keep only its own repositories in memory, so a
generation split into N partitions read its alerts N times. A partition with
`include_unscoped_alerts=false` admits only `security_alert.repository_alert`
rows of its repositories, so when the loader implements
`ListSecurityAlertPartitionFacts` (`partition_load.go`; the Postgres
`FactStore` does) the pass reads just those alerts, live and tombstoned, in the
same `observed_at, fact_id` order, and still runs `filterEnvelopesForPartition`
on the result. Partition 0, unpartitioned intents, and loaders without the
read keep `factload.LoadFactsForKinds` plus the filter. A failed indexed read
is classified with `factload.ClassifyFactLoadError` and fails the pass; it
never falls back to the generation read. Matching is exact on the stored
`payload->>'repository_id'` text, which collectors write as the canonical
scope-derived id the projector partitions on; both the projector and
`filterEnvelopesForPartition` route missing, blank, or whitespace-padded
`repository_id` values exclusively to partition 0 (`include_unscoped_alerts=true`)
so non-zero partitions match the expression index verbatim without dropping or
double-counting rows.

### The impact fence (#8827)

`supply_chain_impact` and `security_alert_reconciliation` are enqueued from the
same scope generation and share the default `(scope, scope id)` conflict key.
That key fences them only while one is claimed or running. While the producer
is pending or retrying the reconciliation is claimable, so it used to run, spend
a counting attempt, and give up at attempt 3 before impact existed.
`resolveImpactWait` asks `ImpactProducerReadiness` for the producer's state:

- in flight and under `crossscope.ProducerReadinessMaxWait` (30 minutes, from
  the newest row's last-workable time): return `ImpactNotReadyFailureClass`,
  which the queue exempts from the retry budget;
- with a settled producer (`ImpactProducerState.Settled`: at least
  one impact row and every one succeeded): write `unmatched` with no give-up,
  record `producer_settled`, log INFO, on the first run. That is a genuine
  no-match, and the counting defers are skipped (#9053, was #8956 at the cap);
- otherwise, below the handler cap of 3 attempts: the counting
  `security_alert_reconciliation_waiting_for_impact` wait;
- at the cap otherwise: write `unmatched`, record `gave_up_unmatched` or
  `gave_up_bound_exceeded`, log WARN, set `sub_signal_impact_wait_gave_up`, and
  pass the outcome on `SecurityAlertReconciliationWrite.ImpactWaitOutcome`. The
  writer stamps it as the `impact_wait_outcome` payload key only on decisions
  that waited on impact evidence and refuses any value outside
  `PersistedImpactWaitOutcomes`; with no give-up the payload bytes are the
  pre-#8956 bytes (`TestSecurityAlertReconciliationWriterKeepsTheGenuineNoMatchPayload`).

An `impact_not_ready` re-wake (the intent's stored failure carries
`ImpactNotReadyFailureClass`) whose early probe still shows the producer in
flight inside the shared `ProducerReadinessMaxWait` bound defers immediately,
before loading triggers or any active evidence (#13034); both deferral sites
consult the one `impactProducerWaitBoundExceeded` helper. Settled probes,
first attempts, and bound-exceeded probes run the full pass.

On every attempt of an impact-producing pass `probeImpactProducerBeforeLoad`
reads the producer state before any evidence loads, and `resolveImpactWait`
decides with that one reading. Read after the load, a finding that committed
and acked in between would be missing from the decisions while the probe read
settled (`TestSecurityAlertReconciliationReadsSettlementBeforeTheEvidenceLoad`).
Every impact-producing pass pays that one probe even when nothing waits on
impact; only a pass whose intent cannot produce impact evidence skips it
(`TestSecurityAlertReconciliationProbesOncePerImpactProducingPass`).

The non-counting class freezes `attempt_count`, so the in-flight wait is
bounded by ELAPSED TIME only; never compare the attempt count to bound it. A
probe error is returned as a counting error and is never turned into the
non-counting class, which would retry forever without surfacing. A nil port
disables the fence; `TestSecurityAlertReconciliationRegistrationCarriesTheImpactProducerReadinessSeam`
and the `cmd/reducer` wiring test guard the wire. The producer probe is keyed on
the intent's own scope and generation, so impact evidence produced by another
scope's impact run is not waited on.

### A refused delta base commits provider_only (#10193)

This handler stays on the default manifest read, whose refused-base
fallback returns the delta's rows only. When an alert's pin exists only in
a refused base (`union_base_missing` / `union_scope_mismatch` on the
manifest read), the alert commits `provider_only` immediately: it never
waits, because `decisionWaitsOnImpactEvidence` requires `unmatched` with a
`DependencyEvidenceID`. That is the documented leave-as-is behavior, not
an oversight: the writer is upsert-only (`CanonicalWrites=0`, no DELETE),
the blast radius is one alert's status, and neither failing the intent nor
waiting can see the refusal, because the read returns rows and no refusal
signal. No trigger fires when the base heals — only provider-alert and
package-identity observations create reconciliation intents — so the value
stands until the next such observation re-derives it or an operator
re-drives it. The alert, the telemetry joining recipe, and the re-drive
steps live in
[the delta-union runbook](../../../../docs/internal/runbooks/graph-delta-union.md#security-alert-reconciliation-on-a-refused-base-10193).
The reducer-root stub tests
`TestSecurityAlertReconciliationHandlerRefusedBaseCommitsProviderOnly` and
`TestSecurityAlertReconciliationHandlerHealedBaseRederivesMatched` pin
both handler directions through `Handle` with the recording writer on a
simulated refused base (stubbed delta-only rows), and
`TestSecurityAlertReconciliationHandlerRefusedBaseStoreRead` drives a real
`FactStore` refusal (counted `union_base_missing`, WARN, delta-only rows)
into the same handler. If refused
bases stop being rare, reopen #10193 and take the expected-wait option.

### The manifest-consumption seam

Matching a provider alert against repository manifest/lockfile dependency
evidence depends on `ExtractPackageManifestDependencies` and
`PackageConsumptionKeys` -- package-identity decode and normalization logic
owned by the package correlation family
(`packages/correlation/security_alert_manifest_dependency_match.go`, moved out
of the reducer root with the family in #6061 and exported). A family
subpackage may never import the reducer root, and this package never imports
a sibling family directly, so the bridge stays behind the injected
`ManifestConsumptionExtractor` seam: the reducer root wires
`correlation.ExtractSecurityAlertManifestConsumptions` at the one
construction site instead of this package calling the family.

This package exposes `ManifestConsumptionExtractor`, a
`func(alerts []ProviderSecurityAlert, envelopes []facts.Envelope) []SecurityAlertConsumption`
type. `BuildSecurityAlertReconciliations`, `BuildSecurityAlertReconciliationsWithQuarantine`,
and `SecurityAlertReconciliationHandler.ExtractManifestConsumptions` all take
one as an injected dependency. A `nil` extractor is valid for the two
builders and simply skips the manifest-consumption half of the evidence set.
`SecurityAlertReconciliationHandler.Handle` rejects `nil` alongside its
`FactLoader`/`Writer` checks: on the reducer intent path an absent bridge is
a forgotten registration, and failing open there commits every lockfile-only
alert as `provider_only` with no error and no counter. The handler has exactly
one production construction site,
`defaults_additive_domains_supply_chain.go:66`, and the reducer root wires its
own concrete implementation there. `security_alert.go` is
not a construction site: it calls the same bridge function directly, without
going through a builder. Root keeps its own tests for the
real matching behavior
(`security_alert_reconciliation_lockfile_test.go`,
`security_alert_scoped_npm_test.go`) because this package cannot build a
working extractor without importing root.

### Why some helpers are declared locally instead of imported

A handful of small, pure functions this package's own logic touches are
declared here rather than imported, because importing the reducer root from a
family subpackage is forbidden (issue #6061) and each is either not yet
extracted into its own shared subpackage or genuinely root-scoped shared
state. Nine functions are copied in this way. Four are byte-identical to their
root originals; five are not: three were renamed (`securityAlertDependencyScope`,
`securityAlertPayloadBoolPointer`, `securityAlertHasPackageSourceRepositoryFact`) --
two of those also name a leaf package where root named its own forwarder --
`exactConsumptionDependencyVersion` was re-parameterised, and
`securityAlertConsumptionEvidenceKind` returns the `factschema` constant
directly where root returns its `packageConsumptionCorrelationFactKind` alias
for the same value. Each bullet below says which:

- `activeRepositoryFactLoader` / `activePackageManifestDependencyFactLoader`
  (`reconciliation_handler.go`) mirror the reducer root's
  identically-named interfaces (`package_source_correlation_handler.go`),
  shared by several families that have not moved yet. Go interfaces are
  satisfied structurally, so the same concrete `FactLoader` implementation
  root wires into other families' handlers also satisfies these local
  declarations without duplicating any logic -- the pattern
  `internal/reducer/code/taint/graph_ports.go` established.
- `packageNameFromPURL` (`reconciliation.go`) mirrors
  `manifest_dependency.go`: pure purl string parsing with no further
  dependency. `packageNameFromPackageID` forwards to
  `payloadcore.PackageNameFromPackageID`, so the alert side and the
  supply-chain impact side agree on a Maven package ID's `group:artifact`
  name (#9286).
- `securityAlertDependencyScope` / `securityAlertPayloadBoolPointer`
  (`reconciliation.go`) are `match.go`'s
  former `supplyChainDependencyScope` / `payloadBoolPointer`: short payload
  fallbacks this family was the only caller of, so the root copies are deleted
  in the same change rather than left dead.
- `securityAlertHasPackageSourceRepositoryFact`
  (`reconciliation_handler.go`) is
  `package_source_correlation_handler.go`'s `hasPackageSourceRepositoryFact`
  under a family-scoped name: a short envelope-kind scan. Root keeps its
  own copy: two root callers still use it
  (`package_source_correlation_handler.go`, `repository.go`).
- `securityAlertConsumptionEvidenceKind`, `exactConsumptionDependencyVersion`,
  `exactManifestDependencyVersion`, and `nonVersionDependencyPrefix`
  (`reconciliation_observed_version.go`) mirror
  `security_alert.go` and `ranges.go`
  (which holds all three version helpers): pure version-string and
  evidence-kind-fallback logic with no reducer-root state. Only
  `exactConsumptionDependencyVersion` is re-parameterised, to the four
  `SecurityAlertConsumption` fields the logic reads instead of the full
  `supplychainmodel.PackageConsumption` value type; the Evidence section below
  has the detail.

### Tests

No test in this package exercises manifest-dependency matching: they either
pass `nil` to a builder or, on the `Handle` path that rejects `nil`, an
explicit no-op extractor that returns no consumptions -- see "The
manifest-consumption seam" above for why the tests that DO need real
manifest matching live in the reducer root instead
(`security_alert_reconciliation_lockfile_test.go`,
`security_alert_scoped_npm_test.go`), and why
`reconciliation_batch_insert_test_helpers_test.go` is a local
copy of the reducer root's generic batched-writer test infrastructure rather
than an import (Go test files never export across packages regardless).

### Evidence

The decode seam is the one exception and did not survive as an
import. The root's unexported `decodeSecurityAlertRepositoryAlert` was
deleted outright rather than requalified; call sites now use the exported
[`schemadecode.DecodeSecurityAlertRepositoryAlert`]. Grouping it with the
unchanged imports above would suggest a forwarder that no longer exists.

`activeRepositoryFactLoader`/
`activePackageManifestDependencyFactLoader` are locally redeclared, not
imported, for the reason above, and the nine functions listed under "Why some
helpers are declared locally instead of imported" are locally copied from their
reducer root originals for the same reason -- that bullet list is the single
enumeration of the copied functions, so it does not disagree with a second copy
here. Two of
the three version helpers are byte-identical;
`exactConsumptionDependencyVersion` is re-parameterised to the four
`SecurityAlertConsumption` fields it reads instead of the full
`supplychainmodel.PackageConsumption` value type, with a behaviour-equivalent
body
(root's one-line `normalizedSupplyChainVersionEcosystem` inlined). The one real signature change is
`BuildSecurityAlertReconciliations`/`WithQuarantine` and
`SecurityAlertReconciliationHandler` gaining the injected
`ManifestConsumptionExtractor` (see above) in place of a direct call to
`correlation.ExtractSecurityAlertManifestConsumptions`/
`securityAlertManifestConsumptionMatches`, which moved to the package correlation
family with their logic unchanged and only their alert/consumption types
requalified to this package's exported ones — the reducer root wires that
same function as the extractor at the handler's one construction site, so the
composed behavior for every
caller (the reducer handler, `supply_chain_impact`'s finding seeding, and
every existing test) is unchanged; only the seam between "decide" and
"look up manifest evidence" became an explicit parameter instead of an
implicit same-package call. Measured on this branch: `go build ./...` and
`go vet ./...` exit 0 at the branch head, and `go test ./... -count=1` passes
across the whole module -- including this package, the reducer root,
`internal/storage/postgres`, `internal/replay/costcounting`, `cmd/reducer`,
and `internal/query`. The full-module run is taken at whichever head last
changed a `.go` file; the PR body's evidence table names that commit and shows
the command that proves every Go change since it is comment-only.

## Related docs

- `docs/public/reference/http-api/evidence-and-supply-chain.md` (the
  reconciliation read surface: `security_alert_reconciliation_aggregate`)
- `docs/public/reference/security-intelligence-source-coverage.md`
  (the provider-alert parity gate this domain's comparison rows feed)
