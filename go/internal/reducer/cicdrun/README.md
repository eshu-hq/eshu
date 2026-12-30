# internal/reducer/cicdrun

## Purpose

Materializes the `ci_cd_run_correlation` reducer domain: joins
provider CI/CD run facts with reducer-owned container-image identity
evidence and publishes one durable `CICDRunCorrelationDecision` per provider
run — `exact` when an artifact digest or workflow-image ref resolves to
exactly one container-image identity row, `derived` when the run has bounded
provider evidence but no artifact identity anchor, `ambiguous` when a digest
or ref matches more than one identity row, `unresolved` when the run lacks a
repository/commit anchor, and `rejected` when the only deployment hint is
unsafe (shell text with no artifact anchor).

## Ownership boundary

**Owns:** `CICDRunCorrelationHandler` (the reducer intent handler), its
writer port and Postgres implementation, the decision/outcome types, the
typed decode of the seven `ci.*` fact kinds, the run-less delta
cross-generation patch rebuild (`ci_cd_run_correlation_patch*.go`), the
workflow-image and deployment-event evidence bridges, and the exact
workflow-image `BUILT_FROM` provenance-edge projection.

**Does not own:** the container-image identity domain itself
(`ContainerImageIdentityHandler` and its writer, in `internal/reducer/containerimage`)
— this package only reads its published `reducer_container_image_identity`
facts across scopes, behind the `crossscope` readiness floor. The
`ContainerImageProvenanceEdgeWriter` port itself is shared, not
root-owned: its canonical definition now lives in
`internal/reducer/contract/provenance_edges.go` — the reducer-root type-alias
forwarder (`container_image_provenance_edges.go`) was retired with the
cloud bucket; callers name `containerimage`/`reducercontract` directly — see
Dependencies below. Also does not own the
`supply_chain_impact` domain that reads this package's canonical
`reducer_ci_cd_run_correlation` facts, or the cross-scope
producer-readiness floor and dependency catalog themselves (`crossscope`,
shared with `supply_chain_impact`).

## Exported surface

| symbol | what it is |
|---|---|
| `CICDRunCorrelationHandler` | the reducer intent handler; `Handle` is the entry point |
| `CICDRunCorrelationWriter` / `PostgresCICDRunCorrelationWriter` | the writer port and its Postgres implementation |
| `CICDRunCorrelationWrite` / `CICDRunCorrelationWriteResult` | the durable-write request/result shapes |
| `CICDRunCorrelationDecision` / `CICDRunCorrelationOutcome` | the per-run decision and its five outcome values (`CICDRunCorrelationExact`/`Derived`/`Ambiguous`/`Unresolved`/`Rejected`) |
| `BuildCICDRunCorrelationDecisions()` | the error-free classification entry point every existing table-test caller uses |
| `CICDRunCorrelationFactKind` | the durable fact kind this writer publishes under (`reducer_ci_cd_run_correlation`), read by `supply_chain_impact` |
| `CICDWorkflowImageBuiltFromEvidenceSource` | the evidence-source tag for the workflow-image `BUILT_FROM` projection |
| `CICDRunKeyFromParts()` / `TrimmedCICDPtr()` | the run-key builder and optional-field trim helper `container_image_identity`'s CI loader reads across the seam |
| `(CICDRunCorrelationHandler).ProjectCICDWorkflowImageBuiltFromEdges()` | the workflow-image provenance-edge projection, exported because the reducer root's shared `provenance_edge_submission_metrics_test.go` exercises it directly |

The reducer root wires `DefaultHandlers.CICDRunCorrelationWriter`
(`defaults.go`) to this package's writer port and constructs the handler in
`defaults_additive_domains_correlation.go`. `cmd/reducer` constructs the
concrete `PostgresCICDRunCorrelationWriter` (`main.go`).

## Dependencies

`internal/reducer/contract` (the `Intent`/`Result`/`Domain` shapes plus the
`ContainerImageIdentityFactKind` and
`CICDRunCorrelationEnvironmentEvidenceDeployEvent`/`Declared` vocabulary,
aliased `reducercontract`), `internal/reducer/crossscope` (the
cross-scope producer-readiness floor), `internal/reducer/factdecode`
(quarantine partitioning and telemetry recording),
`internal/reducer/factload` (the scoped fact loader),
`internal/reducer/factwrite` (batched fact-row inserts),
`internal/reducer/payloadcore` (deref/trim/convert helpers),
`internal/storage/postgres/facts/payload` (exact-int64 fact payload
decoding for stored correlation payloads),
`internal/reducer/schemadecode` (the typed-payload decode seam for the seven
`ci.*` fact kinds), `internal/facts`, `internal/env/model`,
`internal/telemetry`, `internal/truth`, and the generated
`sdk/go/factschema/cicdrun/v1` package. No dependency on the reducer root,
and none of the root's other family subpackages.

One root-owned interface this package's handler needs
(`ContainerImageProvenanceEdgeWriter`, the `BUILT_FROM` edge writer port
shared with `container_image_identity`) moved to
`internal/reducer/contract/provenance_edges.go` in the same change: it is a genuine two-family shared contract, not owned by either
family alone, so it was hoisted to `contract` — the same reasoning
`crossscope`'s own README documents for the readiness floor — rather than
re-declared locally. The reducer-root `ContainerImageProvenanceEdgeWriter`
type alias (`container_image_provenance_edges.go`) was retired with the
cloud bucket; callers name `reducercontract.ContainerImageProvenanceEdgeWriter`
directly. The
`CICDRunCorrelationEnvironmentEvidenceDeployEvent`/`Declared` vocabulary
(`contract/ci_cd_run_correlation_environment_evidence.go`) moved the same
way: this package publishes it on `CICDRunCorrelationDecision.EnvironmentEvidence`,
and `supply_chain_impact` reads it back off the published fact payload.

## Telemetry

`eshu_dp_ci_cd_run_correlations_total{domain, outcome}` (one increment per
outcome via `Instruments.CICDRunCorrelations`),
`eshu_dp_cicd_deployment_events_skipped_total{domain, skip_reason}`
(`Instruments.CICDDeploymentEventsSkipped`, repository-mismatch skips on
both the exact `log_url` run link and the sha fallback),
`eshu_dp_provenance_edges_total{evidence_source domain, outcome}`
(`Instruments.ProvenanceEdges`, the workflow-image `BUILT_FROM` submission
counter, domain-tagged with `CICDWorkflowImageBuiltFromEvidenceSource`),
`eshu_dp_reducer_input_invalid_facts_total{domain, fact_kind}` (a malformed
required field quarantined through `factdecode.RecordQuarantinedFacts`),
`Result.SubSignals["input_invalid_facts"]`, and the standard
`eshu_dp_reducer_executions_total` / `eshu_dp_reducer_run_duration_seconds` /
`eshu_dp_postgres_query_duration_seconds` for handler and writer execution.
A cross-scope deferral additionally emits one structured log line via
`crossscope.LogProducerNotReadyDefer` (owned by that package, unchanged by
this move). All of the above are unchanged by this move: same metric names,
same emission sites, only the package that owns the code moved.

## Root-side test doubles this package's move required

Go test files cannot share unexported symbols across packages, and several
reducer-root test suites still construct `ci.run`/`ci.artifact`/
`reducer_container_image_identity` fixtures, or drive
`CICDRunCorrelationHandler.Handle` end to end, the way this package's own
tests do. Rather than export production API for test-only shapes, the root
keeps its own hand-kept-in-sync copies:

- `go/internal/reducer/containerimage/container_image_identity_ci_fixtures_test.go`:
  `ciRunFact`, `ciArtifactFact`, `containerImageIdentityFact`,
  `stringSliceContains` — mirror this package's identically-named builders in
  `ci_cd_run_correlation_test.go`.
- `go/internal/reducer/cross_scope_readiness_floor_handler_test.go`:
  `testCICDDigest`, `stubCICDRunCorrelationFactLoader`,
  `recordingCICDRunCorrelationWriter`, `cicdDecisionsByRun` — mirror this
  package's equivalents (also in `ci_cd_run_correlation_test.go`), sized to
  what that file's floor-wiring proof needs.
- `go/internal/reducer/containerimage/container_image_provenance_edges_test.go`'s
  `recordingContainerImageProvenanceEdgeWriter` has a mirror,
  `ci_cd_run_correlation_workflow_image_edges_test.go`'s copy of the same
  name, inside THIS package — the direction is symmetric: each side keeps
  its own copy of the trivial fixture rather than one importing the other's
  test package (which Go forbids for `_test.go` files regardless of
  direction).

If you change a fixture's shape here (a builder's fields, a stub's method
set), update the root copy in the same commit — nothing enforces they stay
identical.

## Gotchas / invariants

- **The graph hook follows the read-model hook.** The optional
  `GraphProjector` (`CICDGraphProjector`) gets the same facts and
  patch snapshot plus the exact `container_image` decisions as
  `PRODUCES_IMAGE` run images; a derived or rejected decision never becomes
  an edge. Its error fails the intent.
- **The read-model hook sees only the generation's own facts.** The optional
  `ReadModelProjector` (`CICDReadModelProjector`) runs after the
  correlation write with the envelopes captured before the cross-scope patch
  load, and projects `ci.run`, `ci.deployment_event`, and
  `ci.environment_observation` into `cicd_runs_current` and
  `cicd_deployments_current`. A deployment-only generation reaches it. A
  run-less delta generation (artifact, deployment event, or environment
  observation without `ci.run`) also hands it the rebuilt `PatchSnapshot`;
  when the delta observes environments the projector re-projects the
  retained runs with the recomputed environment under each run fact's own
  fence. Its error fails the intent; its quarantine is deduplicated with the
  handler's.
- **The declared environment skips blank observations.** A run carries one
  `ci.environment_observation` per job, and jobs with no environment gate
  report an empty name. `classifyCICDDeclaredEnvironment` takes the first
  observation (load order: `observed_at`, `fact_id`) whose name
  canonicalizes to non-empty and attributes that observation's fact ID. When
  none resolves, `Environment` and `EnvironmentEvidence` both stay empty:
  `declared` is never stamped beside a blank name. The deploy-event
  path has the same guard, and the read-model projector already skipped
  blank names.
- **The cross-scope readiness signal is sampled BEFORE the cross-scope load,
  never after.** `Handle` calls `crossscope.CheckProducerReadinessBeforeLoad`
  with `readinessSampledAt` taken before `loadActiveCICDRunCorrelationFacts`
  runs; sampling after would let a producer generation activate in the
  window and the handler would durably write an empty correlation nothing
  later repairs. See `crossscope`'s own README for the full ordering
  argument this package's `Handle` implements.
- **`ProjectCICDWorkflowImageBuiltFromEdges` and
  `CICDWorkflowImageBuiltFromEvidenceSource` are exported only because the
  reducer root's shared `provenance_edge_submission_metrics_test.go`
  exercises them directly** (it also exercises the unrelated
  `PackageSourceHandler` and `ContainerImageIdentityHandler`
  provenance-edge counters in one file and could not move here). Treat them
  as internal to this package's own production callers; the export exists
  for that one shared test file, not as a public API invitation.
- **`CICDRunKeyFromParts`/`TrimmedCICDPtr` are exported for the same
  reason**, read across the seam by
  `container_image_identity_ci_loader.go` and
  `container_image_identity_typed_evidence.go` in the reducer root (via the
  `cicdRunKeyFromParts`/`trimmedCICDPtr` forwarders in
  the ci-cd-run stanza of `compat_correlation.go`).
- **The batch-wide cross-scope resolved count disarms the floor for every
  run in the same `Handle` pass**, not per-run — a documented residual gap
  (`TestCICDRunCorrelationDoesNotDeferABatchWhereAnotherRunResolved`,
  ). Do not
  "fix" this locally without reading that evidence doc first; closing it
  needs a different, per-digest contract than specifies.

## Related docs

- `go/internal/reducer/README.md` — the root package and its subpackage inventory
- `go/internal/reducer/crossscope/README.md` — the shared cross-scope readiness floor this package's `Handle` calls
- — the residual-window disclosure for the batch-wide resolved-count gap above

## Completion change gate (PR-4)

A ci_cd success emits the cross-scope completion event, which re-pends every
settled supply_chain_impact item, only when the pass changed something that
supply_chain_impact reads.

- **Verdict.** The writer reads the rows it overwrites inside its own
  transaction and compares a digest of the consumer-read fields:
  `artifact_digest`, `image_ref`, `repository_id`, `environment`,
  `environment_evidence`, `outcome` and `provenance_only`. The handler puts the
  verdict on the result as `cicd_completion_changed`. A write with no rows has
  no baseline and counts as changed on every such pass, so an item whose pass
  never produces a correlation emits on every success (fail open, bounded, and
  not counted as suppressed). All rows of one write now commit in one
  transaction.
- **Owed marker.** A changed write records `cicd_completion_owed` on the pass's
  item. The ack that emits clears it.
- **Ack rule.** The ack emits on a changed verdict, on a missing verdict, or on
  a pending marker.
- **Signal.** `eshu_dp_cross_scope_completion_suppressed_total{domain}` counts
  the unchanged passes.
