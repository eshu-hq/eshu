# Observability projector intents

## Observability-coverage-correlation projector intents

## Purpose

This package recognizes observability evidence in one scope generation and
builds the reducer intent that asks the reducer's
`observability_coverage_correlation` domain to correlate coverage of
monitored cloud resources versus uncovered gaps. Two branches
trigger it: any observability source fact the
`facts.ObservabilitySchemaVersion` registry recognizes (declared dashboards,
alerts, log/trace sources — excluding `observability_source.instance`,
which is deliberately not a trigger), or any `aws_resource` fact whose
decoded `resource_type` is an AWS-native observability object (CloudWatch
alarm, composite alarm, dashboard, logs log group, X-Ray sampling
rule/group).

## Ownership boundary

The package owns only the correlation trigger selection and reducer-intent
value. The root `internal/projector` package validates scope-generation
boundaries (including observability schema-version admission), constructs and
owns the immutable fact lookup, preserves family order, and owns projection
lifecycle, queue writes, retries, and telemetry. The reducer's
`DomainObservabilityCoverageCorrelation` handler (domain definition
`observabilityCoverageCorrelationDomainDefinition` in
`go/internal/reducer/registry/additive_domains.go`, correlation contract in
`go/internal/reducer/obscoverage/observability_coverage_correlation.go`) owns the
six-outcome correlation, the canonical coverage write, and the counters.

## Exported surface

- `BuildObservabilityCoverageCorrelationReducerIntent` builds the
  `observability_coverage_correlation` intent, anchored to the earliest
  trigger fact observed in the generation, or falls back internally to a
  zero-refresh intent with an empty `FactID` and `zero_refresh: true`
  payload for a complete, non-delta generation of a
  git/grafana/prometheus_mimir/tempo/loki scope that carries no observability
  fact (no `source_instance` either) and has a prior generation.

See `doc.go` for the full godoc contract.

## Dependencies

The builder depends on `internal/projector/intent.FactLookup` and
`internal/projector/intent.ReducerIntent`; this package must not import the
root projector package — root already imports this package to dispatch to it,
so the reverse import would cycle. The AWS branch decodes `aws_resource`
payloads through this package's own `factschema_decode_aws.go` seam (the
`ec2` pattern), not root's classified wrapper. The source-system label is the
family's local three-tier helper, NOT the shared two-tier
`projectorintent.SourceSystem` — the third literal `"observability"` tier is
load-bearing and pinned by a package test.

## Telemetry

This package emits no signal directly. Root intent enqueue remains covered by `eshu_dp_reducer_intents_enqueued_total`, and the reducer handler retains the observability-coverage correlation span and counters.

## Gotchas / invariants

- `observabilityResourceTypes` is a three-way mirror: this package's copy,
  root's materialization-trigger copy
  (`materialization/materialization_intents.go`), and the
  reducer's `observabilityResourceSignals`
  (`go/internal/reducer/obscoverage/observability_coverage_correlation_index.go`) must
  agree on what counts as an observability object. Add a resource type to
  all three or the triggers and the classifier diverge.
- The candidate-kind predicate mirrors the trigger's kind-level branches so
  `FirstMatchingKindPredicate` visits only kinds that can match; the AWS
  branch's per-envelope `resource_type` decode stays in the trigger as the
  final accept check.
- An undecodable `aws_resource` payload is not a trigger and not an error
  here — the decode error collapses to an empty resource type that never
  matches the set. Root's quarantine path owns flagging the invalid fact.
- The entity key is `observability_coverage_correlation:<scope>`, a
  family-distinct key; it does not participate in the
  `aws_resource_materialization:<scope>` readiness-gate key the AWS edge
  families share.
- A trigger fact with a blank source ref and blank collector kind labels the
  intent `"observability"` — the preserved pre-extraction third tier.

## Verification

Run the package contract tests, ordered fan-out and probe-count tests, the
projector package tree, package-doc and path mirrors, dirgate, the
payload-usage manifest gate, and the golden-corpus gates selected by the
changed paths.

## Related docs

- [Projector architecture](../README.md)
- [Intent contract](../intent/README.md)


## Observability-coverage-materialization projector intents

Builds the reducer intent that projects observability coverage decisions into
canonical `COVERS` graph edges.

## What this package owns

`BuildObservabilityCoverageMaterializationReducerIntent` checks for an
`aws_resource` fact whose decoded `resource_type` is in the
`observabilityResourceTypes` closed set first (emitting
`aws_resource_materialization:<scope>` with reason
`"aws observability resource facts observed"`, so AWS and hybrid scopes wait on
canonical CloudResource nodes), and otherwise fires on any `observability.*`
source fact (topology, emitting `observability_topology:<scope>` with
reason `"observability source facts observed"`, bypassing the CloudResource
readiness gate) — without an observability object there can be no
coverage edge or topology node, so there is nothing to enqueue. Unlike the
correlation trigger in this same package, a lone `observability.source_instance`
also fires here, because it materializes an `ObservabilitySource` node.

## Correlation and materialization in one package

This package owns both the **correlation** intent and the
**materialization** intent. This package is a multi-builder leaf: it exports
one `Build*` function per family and no types.

## Gotchas / invariants

- **`observabilityResourceTypes` mirrors the reducer's `observabilityResourceSignals`.**
  Both triggers in this package share the one closed set. Adding a resource
  type here without the reducer mirror silently changes which generations
  enqueue an intent.
- **This package keeps its own AWS decode.** `factschema_decode_aws.go` exists
  rather than importing root's `decodeAWSResource` wrapper, the same way
  `internal/projector/cloud/aws/ec2` does: root already imports this package
  to dispatch, so importing root back would cycle. The filename matters — the
  payload-usage gate globs `factschema_decode*.go` recursively and AST-scans each
  body for a `factschema.FactKindXxx` reference, so a decode under any other name
  is invisible to it.
- **The builder takes the neutral `projectorintent.FactLookup`,** not root's
  `reducerIntentFactIndex`. Root's index method was a thin delegate to
  `FirstOfKindMatching` on that same lookup, so this is the identical call with
  no behaviour change.
