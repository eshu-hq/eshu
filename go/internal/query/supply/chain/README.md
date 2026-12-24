# Supply-chain query hub

## Purpose

Owns the `Handler` HTTP surface: nineteen routes over
reducer-owned supply-chain truth, served from Postgres read models and the
graph (eleven in `Mount`, plus a count/inventory pair per aggregate
family).

| Route | Handler |
|---|---|
| `GET /api/v0/supply-chain/vulnerability-scanner/contract` | `getVulnerabilityScannerReadContract` |
| `GET /api/v0/supply-chain/sbom-attestations/attachments` | `listSBOMAttachments` |
| `GET /api/v0/supply-chain/advisories` | `listAdvisoryCatalog` (reads `advisory.`) |
| `GET /api/v0/supply-chain/advisories/evidence` | `listAdvisoryEvidence` (reads `advisory.`) |
| `GET /api/v0/supply-chain/vulnerabilities/{advisory_id}` | `getVulnerabilityDetail` (every list, and every list nested in a kept row, is cut to `vulnerabilityDetailMaxItems` = 50; each cut list carries `<list>_truncated` and a pre-cap count, plus the aggregate `truncated`) |
| `GET /api/v0/supply-chain/impact/findings` | `listImpactFindings` (reads `impact.`) |
| `GET /api/v0/supply-chain/impact/explain` | `explainImpact` (reads `impact.`; evidence facts and every evidence-derived list are cut to `impact.ExplanationListLimit` = 100 in stable order, reported by the response `truncated` flag) |
| `POST /api/v0/supply-chain/impact/suppressions` | `createVulnerabilitySuppression` |
| `GET /api/v0/investigations/supply-chain/impact/packet` | `getImpactPacket` (composes via the injected packet responder) |
| `GET /api/v0/supply-chain/container-images/identities` | `listContainerImageIdentities` |
| `GET /api/v0/supply-chain/security-alerts/reconciliations` | `listSecurityAlertReconciliations` |
| impact aggregate routes | `supplyChainImpactAggregateRoutes` (count + inventory); `group_by=service_id\|workload_id\|environment` branches to `impactGroupedInventory` (`findings_grouped_inventory_handler.go`, #9873) |
| security-alert aggregate routes | `securityAlertReconciliationAggregateRoutes` |
| container-image aggregate routes | `containerImageIdentityAggregateRoutes` |
| sbom-attachment aggregate routes | `sbomAttestationAttachmentAggregateRoutes` |

Three runtime-evidence probes enrich impact findings before they are
served: the cloud probe (`cloud_runtime_probe.go`),
the Kubernetes probe (`kubernetes_runtime_probe.go`
plus the fairness fan-out in
`kubernetes_runtime_probe_fair.go`), and the runtime
context applier (`runtime_context_probe.go`). All
three promote a finding to `runtime_confirmed` only on current,
caller-authorized evidence; a nil inventory store disables its tier.

## Ownership boundary

This package owns the handler, the store ports, and the row/filter/page
values crossing them for the container-image, SBOM attestation, security
alert, and cloud-runtime families, plus the suppression mutation port,
the scanner contract shapes, the repository selectors, and the probe
budgets. The advisory and impact read models stay in the `advisory/` and
`impact/` subpackages; the Postgres store *implementations* stay in root
package `query` (shared with entity and incident-context reads) and
satisfy the hub ports through root's compatibility aliases.

Root package `query` keeps the capability matrix
(`contract_supply_chain.go`), the cross-cutting auth and
graph-error sweeps, the `factschema_decode_supplychain.go` decoder, and
the lane-B packet envelope (`investigation_packet_*.go`). Root owns the
router and always links into the production binary, so capability
registration and the `SupplyChainHandler` compatibility alias
(`compat_supply_chain.go`) live there. `cmd/api` and `the MCP satellite`
construct the handler as `query.SupplyChainHandler` exactly as before. The
OpenAPI path fragments for this family live in
`go/internal/query/openapi/paths/supply/chain/`, assembled by
`openapi.Spec()`.

## Exported surface

Every export names a staying root caller. In brief: the handler and its result/request/response
types; the store ports and the filter/row/page/count values crossing
them; the capability, limit, and probe-budget constants the staying
contract matrix, staying stores, and staying tests read; the shared
seams staying root files reuse (`UniqueSortedNonEmpty`,
`SecurityAlertRepositoryScopeIDs`,
`CloudRuntimeProbePerDigestLimit`); and the
`ImpactPacketResponder` port root implements from the lane-B
packet envelope. See `doc.go` for the godoc-rendered contract.

## Dependencies

Internal packages, all of them leaves that never import root package
`query`:

- `internal/query/querycontract` — envelopes, capabilities, profiles,
  row-value decoders, repository access filter, collector readiness.
- `internal/query/auth` — auth context bounds and normalization.
- `internal/query/selector` — repository-selector resolution.
- `internal/query/tracing` — handler span plumbing.
- `internal/query/supply/chain/advisory`, `.../impact` — the advisory and
  impact read models.

Plus `internal/scope` (collector kinds), `internal/telemetry` (span
names), `internal/environment`, `internal/facts`, and
`sdk/go/factschema` (typed suppression decode). The `attachCollectorListReadiness`
copy, the tracer, and the graph-configured predicate are family-local
copies of trivial root helpers that cannot cross the package boundary;
each carries a provenance comment naming its root source.

## Telemetry

Handler routes open spans named in `internal/telemetry`
(`SpanQueryContainerImageIdentities`, `SpanQueryVulnerabilitySuppressionMutation`,
and the impact/advisory span names the moved handlers already used).
The cloud and Kubernetes probes open child spans carrying digest counts,
candidate counts, and authorization outcomes, so an operator can read
exactly why a finding did or did not promote to `runtime_confirmed`.
Span names, capability strings, and attribute keys are unchanged by the
move.

The impact runtime-context and environment stores in `impact` attach
`eshu.query.runtime_context_rows_*` counts onto the caller span, including
`eshu.query.runtime_context_rows_kubernetes_namespace_env` from
`ListSupplyChainImpactKubernetesNamespaceEnvironments` (`#12160`).

`GET /api/v0/supply-chain/impact/findings` also logs one bounded event per
backing read (`query_timing.go`, issue #7007): `supply_chain_query.stage_started`
and `supply_chain_query.stage_completed` for the stages `impact_findings_query`,
`cloud_runtime_evidence`, `kubernetes_runtime_evidence`, `runtime_context`, and
`readiness_snapshot`. Every completion carries a boolean `error` attribute,
including `impact_findings_query`, so a failed read and an empty page no longer
log identically (#7546). Every sibling list, aggregate, advisory, and packet
route emits the same per-read started/completed pair with its own operation
and stage names (#7549). A failed `readiness_snapshot` read on the findings or
explain route answers `readiness_unavailable`, so its completion rises to WARN
with `readiness_unavailable_cause` and a bounded `readiness_error`
(`readiness_stage_log.go`, #9227).

The `impact_findings_query` completion also carries `reader_borrow_seconds`,
`reader_identity_seconds`, `reader_replay_seconds`, and `business_query_seconds`
(#7545). The handler wraps only the findings read in `db.WithStageTimings`, and
the guarded reader adds each stage it pays for; each value is the SUM of that
stage across the reader operations inside the findings read, and the four
attributes are present only when the guarded reader recorded a stage. The other
stages, the cloud-runtime probe, and the readiness read do not carry them.
`business_query_seconds` covers only the database call that starts the query;
row streaming, scanning, and decoding happen afterward and are not timed, so the
four sums can sit well below the stage's `duration_seconds`. The values are
sums, which could exceed wall time only if reader operations ran concurrently in
one scope; the findings read runs them one after another, so they cannot.

The five impact-read stages (`impact_findings_query`,
`impact_aggregate_count`, `impact_aggregate_inventory`,
`impact_aggregate_grouped_inventory`, and `impact_explanation_query`, including
the impact investigation packet route) also wrap their store read in
`impact.WithReadRouteObserver` and attach `read_route` to their
`supply_chain_query.stage_completed` log when the store recorded a route
(#11493). Sibling probe stages do not carry `read_route`, and an unrecorded
read omits the attribute.

A handler-owned HTTP 500 on any sibling route additionally emits ONE ERROR-level
`supply_chain_query.stage_failed` event, because `querycontract.WriteError`
never logs. The exception is a selector lookup failure on the routes that
resolve their repository through the shared `selector.ResolveForRequestWithAccess`
helper (advisory evidence, container-image identity, SBOM attestation
attachments, and the impact findings, aggregate, explanation and
investigation-packet routes through
`resolveSupplyChainImpactRepositorySelector`): that 500 is
recorded on the handler span only, with no `stage_failed` line, until those
routes add their own stage record (#7626). The security-alert selector path does
emit `stage_failed` for its `repository_selector_resolve` stage. It carries `operation`, `stage`, `repo_id`, `duration_seconds`, and:

- `error`: the error text, cut to 256 bytes on a UTF-8 boundary. The guarded
  PostgreSQL reader's errors already carry a fixed site string such as
  `PostgreSQL reader connection unavailable`. Every branch answers a fixed
  per-step body (#7674), so this attribute and the span's `exception` event
  are the only places the error text appears.
- `error_site`, a closed set from the error chain: `reader_stale`,
  `reader_unavailable`, `other`. The writer-side and topology sentinels
  (`ErrWriterUnavailable`, `ErrMissingCheckpoint`, `ErrWrongTopology`) live in
  `internal/runtime/postgres`, which the query layer must not import, so they
  classify as `other`.
- `error_cause`, a closed set that never contains error text:
  `deadline_exceeded`, `canceled`, `conn_done`, `eof`, `conn_refused`,
  `conn_reset`, `net_timeout`, `sqlstate_<two-character class>`, `unknown`.
  The SQLSTATE class comes from an `interface{ SQLState() string }` found with
  `errors.As`, and only a well-formed two-character class is kept.

The same branches answer through `writeStageFailure` (`query_timing.go`),
which logs the stage line and then calls `tracing.WriteServerFailure`, the
only code that marks the handler span: one `exception` event and an Error
status whose description is the step's fixed message (#7674). A client
cancel (`tracing.ClientCanceled`: the error wraps `context.Canceled` and the
request context is canceled) answers 499 with the same fixed body, leaves the
span status unset with only the `eshu.request.client_canceled` event, and
logs ONE INFO-level `supply_chain_query.stage_canceled` event (`operation`,
`stage`, `repo_id`, `duration_seconds`, no error attributes) in place of
`stage_failed`, so a canceled stage still has a terminal line and never pages
at ERROR. A `context.Canceled` from an inner context on a live request is a
server fault: 500 and `stage_failed` with `error_cause=canceled`. The graph and
reader-fence verdicts that `querycontract.WriteGraphReadError` maps to 503/504
are not handler-owned 500s and log neither event. The fixed bodies are pinned
by `TestListImpactFindingsLogsFailedStageOnHandlerOwned500` and the
four-case tables in `server_failure_routes_test.go`; the silence and status of
the mapped verdicts by
`TestListImpactFindingsMappedVerdictsStaySilentAndUnchanged`. The sibling
routes carry the same invariant, pinned by
`TestSiblingRoutesLogFailedStageOnHandlerOwned500` and
`TestSiblingStoreReadsAnswerRetryable503` (#7549).

Every backing store read on every sibling route calls `querycontract.WriteGraphReadError`
BEFORE `writeStageFailure`, including the findings read and the cloud-runtime probe
read (#7548) and all nineteen sibling store-read branches (#7549): a stale guarded PostgreSQL reader (`db.ErrReaderStale`), or one
whose connection acquisition or identity check timed out inside the replay
window (`db.ErrReaderUnavailable` joined with `context.DeadlineExceeded`),
answers the retryable `503` `backend_unavailable` with `Retry-After` and no
`stage_failed` line. A reader failure that is not a timeout (a bare
`db.ErrReaderUnavailable`, a refused or reset connection) is not transient and
still answers `500` with the `stage_failed` line, where `error_site` and
`error_cause` classify it. The readiness read is unchanged: its error serves a
`readiness_unavailable` envelope, not a `500`. Pinned by
`TestListImpactFindingsReaderTimeoutAnswersRetryable503` and, for the
siblings, `TestSiblingStoreReadsAnswerRetryable503`.

The security-alert repository selector (`repository_selector.go`) follows the
same rule for its two guarded reads on the list, count, and inventory routes
(#7567). Each read is its own stage under the calling route's operation:
`repository_catalog_match` (`Content.MatchRepositories`, logged with an empty
`repo_id` because the raw selector is unbounded caller input and is never
logged) and `provider_repository_scope_lookup`
(`SecurityAlertProviderRepositoryScopes`, logged with the resolved canonical
repository id). A fence verdict answers the retryable `503` with no
`stage_failed` line; any other failure answers `500` with exactly one
`stage_failed` line, the handler span set to Error, and the fixed
`selector.LookupFailureMessage` body (a client cancel answers 499 with
`stage_canceled` instead). Pinned by
`TestRepositorySelectorReadsAnswerRetryable503` and
`TestRepositorySelectorHandlerOwned500RecordsSpanError`.

## Security-alert empty answers

An empty security-alert list, count, or first inventory page reads the
collector's state before it answers (#8803), so a zero-row page is never
reported complete, exact, and fresh when the collector has not collected the
requested scope. `SecurityAlertCollectionStateStore` (implemented in root
`security_alert_collection_state_postgres.go`) returns the enabled instances'
target configuration and, per covering target, the latest work item plus
whether a projected generation exists. `security_alert_collection_state.go`
decodes only the membership fields (`scope`, `scope_id`, `repository`,
`organization`, `allowed_repositories`) and classifies the answer into
`coverage.state` and the closed `coverage.reasons` set;
`security_alert_coverage_truth.go` applies it to the body and truth envelope.
An org target (scope `org`, the only value the collector accepts) is expanded
through `shard.Partition` exactly as the planner and the collector expand it
(#9019): a target of more than 100 same-org repositories is read as its shard
scopes, the requested repository's shard covers an anchored read, and an
unanchored read takes every shard. A configured `scope_id` with the reserved
`#shard-` marker is dropped, as the collector refuses it. A scope whose active
generation is a retirement (its freshness hint is
`shard.RetirementFreshnessHint`; `SecurityAlertTargetState.Retired`) holds no
data until its next collection activates, so it classifies as nothing
committed (`collecting`, `no_committed_generation`), never complete. A
`repositories_total` of 0 is not that marker: an org target whose allowlist
holds only other owners' repositories stores 0 too.
A component-hosted security_alert instance stores its configuration as an
`eshu.component.instance.v1` activation envelope, not raw `{"targets":[...]}`:
`security_alert_satellite_envelope.go` unwraps the `component_config` targets
block and marks the host-claim scope configured. A block target decodes only
when its scope id equals the envelope's host scope id — the single scope the
planner claims a work item under, and the only scope the collector accepts a
generation for — checked after org-shard expansion, so neither a foreign
block scope nor a sharded org block's unclaimable leaves pin the answer at
still collecting. A dropped unclaimable target (a foreign scope, an
org-shard leaf the planner never claims, or a target normalization rejects
for an empty or shard-marked scope id) still marks the membership
unknowable: the bare host-claim marker is synthesized alongside any
surviving host-scope target. The same holds when a surviving host-scope
target names no repository at all (an empty repository target, or an org
target with no organization and no allowlist): it can never cover an
anchored read, so the bare host-claim marker is synthesized alongside it
too. A registry-planned activation carries no block, so its host scope
alone contributes a bare host-claim target: it names no repository, and an
anchored or scoped-grant read it cannot provably cover reports
`host_scope_membership_unknown` (fallback truth, unavailable freshness,
`missing_collector_completion`, no readiness envelope) instead of asserting
`repository_outside_target_set`, whose documented "add a covering target"
remedy cannot work for a satellite whose allowlist is not in its claim.
The read runs as stage `security_alert_collection_state`, whose completion log
carries `coverage_state`, `coverage_reason`, and `collector_state`, and it
increments `eshu_dp_query_security_alert_empty_answers_total`. Pages with rows
never run it. The whole probe runs under `securityAlertCollectionStateTimeout`
(1 s); a store error or an expired deadline serves `collector_state_unavailable`
with fallback truth and a `readiness_unavailable` envelope instead of a `500`,
and the stage log names the cause in `error_class` (`deadline_exceeded`,
`bound_exceeded`, or `query_failed` at WARN; `canceled` at INFO, not counted).
The store wraps its read bounds in `ErrSecurityAlertCollectionStateBound`. A
scoped token with no grants never reaches the probe: the empty-grant writers
answer `not_configured` with reason `no_authorized_repositories` and no
readiness envelope. An unanchored `complete` is configured-target health only,
and a zero-row answer is clean only when coverage.state is complete and the
reducer's security_alert_reconciliation domain has no pending or dead-lettered
work for the scope (`get_freshness_causality`). The state table is in
[Provider Alert Parity](../../../../../docs/public/reference/security-intelligence-provider-alert-parity.md#empty-answers).

The same read also returns, per covering target, the unread repositories of its
active generation (#8943): `ingestion_scopes.active_generation_id`, then the
generation's `security_alert_target_read_states` row, then the requested
repositories' `security_alert_unread_repositories` rows by primary key (an
unanchored read takes only the row's total and distinct reasons).
`security_alert_unread_reason.go` pins the stored reason tokens and maps an
unknown one to `org_repository_read_incomplete`. A committed target that left a
requested repository unread ranks below a healthy one and above a stale one: it
reads `target_incomplete` with the stored reason, `derived` truth, and `fresh`
freshness, so another covering target that read the repository in full still
wins and a terminal failure still outranks it. A generation written before the
carrier has no row and reads as before. The reads are documented in
[Org read state](../../../../../docs/public/reference/security-intelligence-provider-alert-parity.md#org-read-state).

When the catalog has no match and the selector is not canonical, the exact
`selector.ResolveExact` fallback (which reruns the catalog read and issues the
graph reads) runs as a third stage, `repository_selector_resolve`, also logged
with an empty `repo_id` (#7626). A fence or graph-availability verdict answers
`503`/`504` with no `stage_failed` line; a `selector.LookupError` that is not
one answers `500` with exactly one `stage_failed` line and the handler span set
to Error; its body is the fixed `selector.LookupFailureMessage`, never the
backend error text or the selector. An unmatched selector stays `404` and an
ambiguous one answers `409` with the structured candidate body through
`selector.WriteAmbiguousError` (#10655), each rendered from the unwrapped
`selector.NotFoundError` or `selector.AmbiguousError`, which name only the
caller's own selector and the matched repository ids. Pinned
by `TestRepositorySelectorResolveLookupFailureAnswers500` and
`TestRepositorySelectorResolveLookupFailureRecordsSpanError`.

The suppression mutation (`suppression_mutation.go`) is a writer upsert with
no stage timer and no reader fence: a store error answers 500 with the fixed
`persist vulnerability suppression` body through `tracing.WriteServerFailure`
(499 for a client cancel), and the 400s echo only the caller's own JSON.

## Move evidence (#6060)

This package was created by moving twenty-five files out of root package
`query` (`git mv`, no logic changes). The two assertions below are
structural rather than promissory — each names what a reader can check.

## Gotchas / invariants

- Do not import root package `query`. Root's
  `compat_supply_chain.go` already imports this package, so the
  reverse import cycles.
- Capabilities are registered in ROOT (`contract_supply_chain.go`), not
  here — root owns the router and always links into production.
- Every list route needs a bounded scope or an explicit limit; the
  handler rejects anchorless reads before any store runs.
- The probes never surface unauthorized or stale evidence: nil inventory
  disables the tier, and eligibility runs inside the bound, not after.
- Digest-scoped Kubernetes live namespace environment attribution joins
  current core `v1` Namespace rows from `kubernetes_live_objects_current`
  on an active cluster scope (the canonical 12-to-9 token gate on the
  row labels) to active exact `reducer_kubernetes_correlation` digests
  for runtime filtering, grouped inventory, and the digest-page
  runtime-context lookup (a pair-bounded probe over the same read-model
  rows; only its correlation leg still reads facts). A partial generation
  that omits a namespace retains its row until a complete snapshot or a
  tombstone prunes it. Scoped calls fail closed unless both correlation and namespace cluster
  scopes are granted, and grouped supports mark `partial` when any
  ungranted support shares a digest.
- The packet route never touches lane-B packet types directly; it
  composes through `ImpactPacketResponder`, which root
  injects. If lane-B moves the envelope to a leaf, this seam collapses
  back to direct calls.

## Related docs

- [HTTP API Reference](../../../../docs/public/reference/http-api.md)
- [Telemetry](../../../../docs/public/reference/telemetry/index.md)
- [Architecture](../../../../docs/public/architecture.md)
