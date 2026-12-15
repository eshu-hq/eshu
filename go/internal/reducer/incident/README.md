# internal/reducer/incident

## Purpose

Owns the PagerDuty incident-routing reducer family: exact graph-evidence
materialization for the declared/applied/observed PagerDuty routing of one
scope generation (issue #2161), and the durable incident-to-repository
correlation that resolves an applied PagerDuty service to its owning config
repository through the Terraform backend-locator join.

It exists as its own package (issue #6061, epic #6053) so the reducer root's
file count keeps shrinking toward the repo's dirgate cap. Every symbol the
family needed from outside was already a leaf-package forwarder before this
move: `derefString`/`anyToString`/`uniqueSortedStrings` resolve to
`payloadcore`, `PriorGenerationCheck`/`Intent`/`Result`/the `Domain*`
constants resolve to `contract`, the quarantine/decode helpers resolve to
`factdecode` and `schemadecode`, and the batch-insert writer primitives
resolve to `factwrite`. The two `DomainDefinition` builders
(`incidentRoutingMaterializationDomainDefinition`,
`incidentRepositoryCorrelationDomainDefinition`) stayed in the reducer root's
`registry_additive_domains.go`, matching every other additive family
(`configStateDriftDomainDefinition`, `eshuSearchDocumentDomainDefinition`):
the root registry owns catalog metadata regardless of where a family's
handler lives.

## Ownership boundary

**Owns:** `IncidentRoutingMaterializationHandler` and
`IncidentRepositoryCorrelationHandler` (the two intent handlers),
`IncidentRoutingEvidenceLoader`/`IncidentRoutingEvidenceWriter` and
`AppliedPagerDutyServiceRoutingLoader`/`BackendRepositoryResolver`/
`IncidentRepositoryCorrelationWriter` (their ports),
`BuildIncidentRepositoryCorrelations` (the pure classification builder),
`ExtractIncidentRoutingEvidenceRows` (the pure graph-row projector), the
typed fact-payload decode seam for the four incident/incident_routing fact
kinds, and `PostgresIncidentRepositoryCorrelationWriter` (the Postgres writer
for correlation decisions).

**Does not own:** the reducer registry (`DomainDefinition` catalog metadata
stays in the reducer root, see Purpose above), the `IncidentRoutingEvidence`
graph writer (`internal/storage/cypher.IncidentRoutingEvidenceWriter`), the
applied-routing Postgres loader or the backend-owner resolver adapter
(`internal/storage/postgres.PostgresAppliedPagerDutyServiceRoutingLoader` /
`BackendRepositoryResolverAdapter`), or the Terraform backend-locator
resolution itself (`internal/relationships/tfstatebackend.Resolver`). All are
ports this package calls through, not logic it duplicates.

## Exported surface

| symbol | what it is |
|---|---|
| `IncidentRoutingMaterializationHandler` | the reducer intent handler for `incident_routing_materialization` (also drives optional `ReadModelProjector` in `readmodel/` for `pagerduty_entities_current` and `incidents_current`, #12235) |
| zero-refresh gate | `routing_zero_refresh.go`: #12436 gate for projector zero-refresh intents (`zero_refresh: true` payload); probes `pagerduty_entities_current`, `incidents_current`, and the scope's active generation before any fact load; a superseded generation acks `superseded` with no graph or read-model call on any attempt, no prior rows on the first attempt (`AttemptCount <= 1`) acks with zero canonical writes; otherwise the fenced read-model prune runs first and the routing retract plus topology second, a `Superseded` prune makes no graph call, and a retry (`AttemptCount > 1`) after a graph failure skips the no-rows fast exit and reruns the idempotent prune and graph phase |
| `ExtractPagerDutyTopologyRows`, `PagerDutyTopologyWriter` | the #12236 PagerDuty graph topology: PagerDutyService/EscalationPolicy/OnCallSchedule/Incident nodes and exact bridges (ESCALATES_VIA, ROUTES_TO_SCHEDULE, DEPENDS_ON_SERVICE, AFFECTS_SERVICE, TRIGGERED_BY_RULE, PAGES_SERVICE, OWNED_BY_REPO, SUPPORTS_WORKLOAD); the handler drives it when its Writer implements the port, as the production cypher writer does |
| `WorkItemTracking` | port the handler calls after the graph phase of every non-superseded generation to re-resolve `(Incident)-[:TRACKED_BY]->(WorkItem)` (#12263); an error fails the intent; `*graphmodel.Projector` in `reducer/workitem/graphmodel` implements it |
| `FindingCorrelation` | port the handler calls after the graph phase with incident evidence joined from records and alerts to re-resolve `(Incident)-[:TRIGGERED_BY_FINDING]->(CloudSecurityFinding)` (#12857); an error fails the intent; `*incidentfinding.Projector` in `reducer/incidentfinding` implements it |
| `IncidentRoutingEvidenceLoader` / `IncidentRoutingEvidenceWriter` | ports: raw evidence load, graph write/retract |
| `IncidentRoutingRawEvidence` / `IncidentRoutingEvidenceInput` | the raw and decoded evidence shapes |
| `ExtractIncidentRoutingEvidenceRows` | pure projector: decoded evidence -> graph rows |
| `IncidentRepositoryCorrelationHandler` | the reducer intent handler for `incident_repository_correlation` |
| `AppliedPagerDutyServiceRoutingLoader` / `BackendRepositoryResolver` / `IncidentRepositoryCorrelationWriter` | ports: applied-routing load, backend-to-repo resolve, correlation write |
| `BuildIncidentRepositoryCorrelations` | pure classifier: applied routing rows -> correlation decisions |
| `PostgresIncidentRepositoryCorrelationWriter` | the Postgres implementation of the correlation writer port |

The reducer root wires `IncidentRoutingHandlers`' five fields to this
package's interfaces (`defaults_handlers.go`) and constructs
`IncidentRoutingMaterializationHandler` / `IncidentRepositoryCorrelationHandler`
directly in `defaults_additive_domains_incident_code.go`. `cmd/reducer`
constructs the concrete `PostgresIncidentRepositoryCorrelationWriter`
(`main_helpers.go`'s `incidentRepositoryCorrelationWiring`).

## Dependencies

`internal/facts` and the generated `sdk/go/factschema` / `incident/v1`
packages (fact-kind identity and typed payload decode),
`internal/reducer/contract` (the `Intent`/`Result`/`Domain` shapes and the
`PriorGenerationCheck` callback, aliased `reducercontract`),
`internal/reducer/factdecode` (per-fact quarantine classification and the
visible dead-letter emitter), `internal/reducer/schemadecode` (the four
incident/incident_routing typed fact decoders), `internal/reducer/factwrite`
(the batch-insert primitives), `internal/reducer/payloadcore` (pointer-deref
and dedup/sort helpers), `internal/telemetry` (the `Instruments` counters
below), and `internal/truth` (the source-layer vocabulary). No dependency on
the reducer root, and none of the root's other family subpackages.

## Telemetry

`eshu_dp_incident_routing_evidence_total` (labeled by domain, outcome, source
class, and slot kind — declared/applied/observed evidence projection
outcomes) and `eshu_dp_incident_repository_correlations_total` (labeled by
domain and outcome — durable incident-routing-to-repository correlation
decisions), both `metric.Int64Counter` fields on `telemetry.Instruments`
(`internal/telemetry/instruments.go`). When `ReadModelProjector` is wired,
`readmodel.Projector` emits `eshu_dp_pagerduty_entities_rows_total` and
`eshu_dp_incidents_current_rows_total` (both labeled by `outcome` only:
`projected`, `stale_skipped`, `deleted`, `pruned`, `quarantined`). Zero-refresh
intents record `eshu_dp_read_model_zero_refresh_total{lane="pagerduty",outcome}`
(`skipped_no_prior_rows`, `superseded`, or `refreshed`; `refreshed` once, only
after both the read-model prune and the graph phase land) and log
`read model zero-refresh evaluated`. Writer execution is covered by the
reducer's standard `eshu_dp_reducer_executions_total` /
`eshu_dp_reducer_run_duration_seconds`. Quarantined per-fact dead-letters
route through `factdecode.RecordQuarantinedFacts`
(`eshu_dp_reducer_input_invalid_facts_total`), unchanged by this move. Same
metric names, same emission sites, same instrument struct — only the package
that owns the handler code moved.

## Gotchas / invariants

- **The graph contract is narrower than the incident-context read model.**
  Only full declared/applied/observed exact convergence, or exact live-only
  no-IaC evidence, is materialized as a graph row; every other combination
  (drifted, stale, permission-hidden, ambiguous, unresolved, rejected,
  derived, missing) stays provenance-only and is counted in
  `incidentRoutingProjectionTally`, never silently dropped.
- **Correlation identity deliberately excludes the resolved repository id.**
  `incidentRepositoryCorrelationIdentity` keys on
  (scope, generation, provider, provider_service_id) so an exact -> ambiguous
  outcome flip for the same provider service id updates the same durable row
  via `ON CONFLICT DO UPDATE` rather than appending a stale duplicate.
- **The backend resolver is memoized per distinct (backend_kind,
  locator_hash), not per row or per provider service id.**
  `resolveDistinctBackends` consults `BackendRepositoryResolver` exactly once
  per distinct backend locator even when many provider services share it —
  do not reintroduce a per-row resolve.
- **A provider id applied under two disagreeing backend locators is itself
  ambiguous.** `groupAppliedRoutingByProviderService` blanks the candidate's
  locator on disagreement so classification forces `ambiguous` rather than
  picking one of the two backends arbitrarily (the fork/mirror no-false-merge
  case).
- **This package's test doubles for the shared batch-insert primitives are a
  scoped, package-local copy**
  (`repository_correlation_writer_batch_test_helpers_test.go`), not
  the reducer root's `reducer_fact_batch_insert_test_helpers_test.go` /
  `fakeWorkloadIdentityExecer` (`workload_identity_writer_test.go`). Those
  root helpers are still shared by other families that have not moved out of
  the root yet; duplicating rather than sharing avoided touching a file
  several other in-flight #6061 moves also depend on. Keep the two shapes
  structurally identical if the wire shape (`factwrite.BatchInsertQuery`'s
  argument order/count) changes.
- **No import of the reducer root, ever.** This package is a leaf below
  `internal/reducer`: the root imports it for `IncidentRoutingHandlers`
  wiring and handler construction, never the reverse.

- `go build ./...`
- `go vet ./...`
- `go test ./internal/reducer/... -count=1`
- `go test ./cmd/reducer ./internal/storage/postgres ./internal/query -count=1`

The existing handler, builder, and writer test suites
(`TestIncidentRoutingMaterializationHandlerWritesAndRetracts`,
`TestBuildIncidentRepositoryCorrelations*`,
`TestPostgresIncidentRepositoryCorrelationWriterPersistsBatchedFacts`, and
the input-invalid quarantine regressions) moved with the code unmodified and
still pass.

## Related docs

- `go/internal/reducer/README.md` — the root package and its subpackage inventory
- `docs/internal/observability/telemetry-coverage.md` — the coverage rows for these domains
