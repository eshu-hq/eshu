# Kubernetes projector intents

## Purpose

This package recognizes Kubernetes live pod-template and namespace facts and
builds reducer intents for workload correlation, canonical workload nodes,
image edges, intra-cluster topology, and namespace reconciliation.

## Ownership boundary

The package owns only Kubernetes trigger selection and reducer-intent values.
The root `internal/projector` package validates scope-generation boundaries,
constructs and owns the immutable fact lookup, preserves family order, and
owns projection lifecycle, queue writes, retries, and telemetry. Reducer
handlers own payload validation, graph materialization, reconciliation, and
readiness publication.

## Exported surface

- `BuildCorrelationReducerIntent` builds the live-workload correlation read
  model intent.
- `BuildWorkloadMaterializationReducerIntent` builds the canonical
  `KubernetesWorkload` node intent.
- `BuildCorrelationMaterializationReducerIntent` builds the `RUNS_IMAGE` edge
  materialization intent.
- `BuildTopologyMaterializationReducerIntent` builds the
  `kubernetes_topology_materialization` intent (Services, Ingresses, Nodes,
  PVCs, Secrets, ExternalSecrets, Gateway routes, GitOps applications, and
  their edges).
- `BuildNamespaceMaterializationReducerIntent` builds the namespace-node,
  recognized-environment-binding, and live-objects read-model intent.

## Dependencies

Builders depend on `internal/projector/intent.FactLookup`; this package must not
import the root projector package. The workload-node and image-edge builders
share `kubernetes_workload_materialization:<scope>` so edge projection waits
for canonical workload-node readiness. The topology builder uses the same key
for the same reason.

## Telemetry

This package emits no signal directly. Root intent enqueue remains covered by `eshu_dp_reducer_intents_enqueued_total`; reducer handlers retain execution, reconciliation, and graph-write telemetry.

## Gotchas / invariants

- Pod-template builders use the earliest matching fact and preserve source-ref
  precedence with trimmed collector-kind fallback.
- The workload-node, image-edge, and topology intents must keep their shared
  acceptance key. Splitting it can leave the edge readiness gate waiting
  forever.
- The workload-node and topology intents share one trigger
  (`buildLiveObjectReducerIntent`): a pod template, else any other
  `kubernetes_live` object fact, else a complete cluster snapshot with no
  object at all. The workload handler publishes its readiness phase even for
  an empty generation, so the topology intent can always claim, and a cluster
  that emptied still retracts its edges. `TestTopologyIntentNeverOutlivesWorkloadIntent`
  pins the pairing. The workload-node, topology, and namespace builders share
  `reconcileSnapshotPayload`: when `scope.Metadata["cluster_id"]` is omitted
  (for example on satellite scopes committed through `extensionhost`), it
  derives `cluster_id` fail-closed from the generation's `KubernetesLiveFactKinds`
  fact payloads only when all non-empty string `cluster_id` values agree;
  complete cluster snapshots carry `cluster_id` and
  `reconcile_complete=true` (enabling empty-snapshot triggers and cluster-wide
  retraction), while partial cluster snapshots carry only `cluster_id` (without
  `reconcile_complete`, so empty partial snapshots never trigger and
  cluster-wide edge retraction and ownership pruning stay gated on
  `reconcile_complete=true`, while the topology handler can perform
  warning-gated per-label absent-node retraction).
- Namespace facts, or any other `kubernetes_live` object fact (not
  relationship or warning facts alone), trigger one scope-keyed intent: the
  reducer also projects every object into `kubernetes_live_objects_current`,
  so a generation whose namespaces were forbidden still projects. A valid
  complete empty
  cluster snapshot (`FreshnessHint` equal to legacy `"complete"` or the
  satellite content-digest format `"complete:<64-lowercase-hex-sha256>"`
  emitted by ) also triggers so the
  reducer can retract absent namespaces; partial (`"partial"` /
  `"partial:<sha256>"`), empty-suffix (`"complete:"`), non-SHA-256 suffix, and
  unrelated empty snapshots must not trigger.
- Root owns dispatcher order and final deterministic sorting. Reducer queue and
  graph-write contracts retain retry and idempotency ownership.

## Performance

Lookup construction stays in root, which passes the same concrete
`intent.FactLookup` to these builders. On Apple M5 Max with Go 1.26.6
darwin/arm64 and no other Go build or test process running, six same-command
samples of `BenchmarkAppendScopeGenerationReducerIntentsFanOut` used distinct
isolated `GOCACHE` directories. Exact base
`f172823e99a0dcedea6a295e1ce7b0ef2fbf9cf0` measured 160,813-171,019 ns/op,
74,928-74,930 B/op, and 178 allocs/op; published extracted checkpoint
`6aab9ee0e17e7b79406ca43abb3cf609bce73a01` measured 156,646-159,664 ns/op,
74,928-74,929 B/op, and 178 allocs/op. The ranges overlap and allocation count
is identical. This in-process benchmark builds 42 ordered intents across 44
probes; it performs no queue or graph operation.

## Verification

Run the package contract tests, root Kubernetes assembly tests, ordered fan-out
parity and probe-count tests, the projector package tree, package-doc and path
mirrors, dirgate, telemetry coverage, and the golden-corpus gates selected by
the changed paths.

## Related docs

- [Projector architecture](../README.md)
- [Intent contract](../intent/README.md)
- Workload instance runtime admission
