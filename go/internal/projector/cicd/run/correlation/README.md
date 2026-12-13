# CI/CD run-correlation projector intents

## Purpose

This package recognizes CI/CD run and artifact evidence in one scope
generation and builds the reducer intent that asks the reducer to correlate
that evidence into the `ci_cd_run_correlation` decision (#5710:
`CICDRunCorrelationHandler` had been registered and wired in
`cmd/reducer/main.go` since the domain was added, but no builder ever emitted
`Domain=ci_cd_run_correlation`, so the handler was unreachable in production
and `list_ci_cd_run_correlations` always returned zero outside unit tests).
The trigger fires on a `ci.run` fact, else a `ci.artifact` fact, else a
`ci.deployment_event` fact, else a `ci.environment_observation` fact. A run
anchors a normal authoritative snapshot, and an artifact without a
co-located run starts the reducer's bounded historical-run patch (#5770): it
rebuilds the newest older run-window snapshot from source evidence, unions
exact current artifact routing keys, applies current-generation live and
tombstone control rows, and publishes the complete target generation without
depending on a prior derived result. A deployment-only or environment-only
generation starts the same patch rebuild (#12257): the prior runs stay
correlated under the delta generation, and the handler's read model projector
writes `cicd_deployments_current` and the `cicd_runs_current` environment
from it.

## Ownership boundary

The package owns only the trigger selection and the reducer-intent value. The
root `internal/projector` package validates scope-generation boundaries,
constructs and owns the immutable fact lookup, preserves family order, and
owns projection lifecycle, queue writes, retries, and telemetry. The
reducer's `DomainCICDRunCorrelation` handler
(`CICDRunCorrelationHandler`, `go/internal/reducer/cicdrun/ci_cd_run_correlation.go`)
owns the full-snapshot correlation, the bounded run-less delta patch, the
cross-scope read of `reducer_container_image_identity` rows
(`go/internal/reducer/crossscope/dependencies.go`'s `dependencyCatalog`), and
the durable decision write (exact/derived/ambiguous/unresolved/rejected);
none of that happens here.

## Exported surface

- `BuildReducerIntent` builds the `ci_cd_run_correlation`
  intent, anchored to the earliest `ci.run` fact in original input order,
  else the earliest `ci.artifact`, `ci.deployment_event`, or
  `ci.environment_observation` fact, in that order.

See `doc.go` for the full godoc contract.

## Dependencies

The builder depends on `internal/projector/intent.FactLookup`,
`internal/projector/intent.ReducerIntent`, and
`internal/projector/intent.SourceSystem`; this package must not import the
root projector package — root already imports this package to dispatch to
it, so the reverse import would cycle. It reads `internal/facts` for the two
fact-kind constants and `internal/reducer` for the domain constant. There is
no decode seam: like `package/source` and `cloud/inventory`, this builder reads
only envelope fields and never a payload key.

## Telemetry

This package emits no signal directly. Root intent enqueue remains covered by `eshu_dp_reducer_intents_enqueued_total`; the reducer handler retains `eshu_dp_reducer_executions_total`, `eshu_dp_reducer_run_duration_seconds`, `eshu_dp_ci_cd_run_correlations_total`, and `eshu_dp_postgres_query_duration_seconds` for its historical Postgres read.

## Gotchas / invariants

- Anchor order is `ci.run`, `ci.artifact`, `ci.deployment_event`,
  `ci.environment_observation`, regardless of which appears earlier in the
  generation. Each kind is looked up independently through `FirstOfKind`;
  there is no cross-kind original-order merge, unlike the families that
  anchor with `FirstAcrossKinds`.
- The trigger is narrower than the full set of fact kinds
  `CICDRunCorrelationHandler.Handle` loads for one intent
  (`cicdRunCorrelationFactKinds` in
  `go/internal/reducer/cicdrun/ci_cd_run_correlation.go`: `ci.run`,
  `ci.artifact`, `ci.workflow_image_evidence`, `ci.environment_observation`,
  `ci.deployment_event`, `ci.trigger_edge`, `ci.step`).
  `ci.workflow_image_evidence`, `ci.trigger_edge`, and `ci.step` stay
  load-only: they feed no read model, and workflow-image evidence is
  repository-scoped while trigger and step evidence do not provide the
  artifact arrival signal #5770 addresses. Deployment and environment
  evidence trigger so the #12257 read models see deployment-only
  generations, and a run-less generation carrying them starts the same
  delta patch an artifact-only generation does.
- The `Reason` string (`ci/cd run-scoped evidence observed`) and the
  `ci_cd_run_correlation:<scope>` entity key are pinned byte-identical by this
  package's tests; one intent per scope generation. The root fan-out parity
  fixture holds no `ci.run` fact and does not cover this domain.
- `SourceSystem` is the shared two-tier `projectorintent.SourceSystem`: a
  trimmed `SourceRef.SourceSystem`, falling back to a trimmed
  `CollectorKind`. The pre-extraction root helper
  (`cicdRunCorrelationSourceSystem`) had the identical two-tier body, so the
  substitution is behavior-preserving, not a change.
- The payload is never decoded here and no schema version is checked here;
  the reducer handler owns that, plus the cross-scope
  `container_image_identity` read, which races the identity generation's
  activation the way #5423 documents for `container_image_identity`'s own
  OCI-manifest join — the reopen path in
  `go/cmd/bootstrap-index/bootstrap_pipeline.go` does not guarantee ordering
  between the two domains' reopened intents.
- The root dispatcher tests that go through `buildProjection` stay at root in
  `../../../ci_cd_run_correlation_projection_test.go`.

## Verification

Run the package contract tests, ordered fan-out parity and probe-count tests,
the projector package tree, package-doc and path mirrors, dirgate, telemetry
coverage, and the golden-corpus gates selected by the changed paths.

## Related docs

- [Projector architecture](../../../README.md)
- [Intent contract](../../../intent/README.md)
