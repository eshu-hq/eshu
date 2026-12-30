# Crossplane-satisfied-by projector intents

## Purpose

This package recognizes Crossplane satisfaction and composition evidence in one
scope generation and builds the reducer intent that asks the reducer to run its
`crossplane_satisfied_by_materialization` join. The trigger fires on the
earliest `content_entity` fact whose `entity_kind` (falling back to
`entity_type`) is `K8sResource`, `CrossplaneXRD`, or `CrossplaneComposition` —
the three entity types `crossplane.ExtractCrossplaneSatisfiedByEdgeRows`
classifies. `K8sResource` facts under excluded fixture, example, or patch paths
(`crossplanepath.IsExcludedPath`) still trigger the intent so an excluded-only
`K8sResource` generation runs the reducer and retracts prior-generation
`SATISFIED_BY` edges while the extractor writes zero new edges for those paths
(`CrossplaneXRD` and `CrossplaneComposition` entities at excluded paths are
already dropped upstream by `materializeEntities` and the git collector). A Crossplane Claim candidate is never parser-labeled: it is an
ordinary `K8sResource` row, so the trigger reads the entity type directly
rather than firing on any `content_entity` presence, which would enqueue a
(cheap but unnecessary) intent for every repository with parsed code
entities.

## Ownership boundary

The package owns only trigger selection and the reducer-intent value. The
root `internal/projector` package validates scope-generation boundaries,
constructs and owns the immutable fact lookup, preserves family order, and
owns projection lifecycle, queue writes, retries, and telemetry. The
reducer's `DomainCrossplaneSatisfiedByMaterialization` handler
(`go/internal/reducer/kubernetes/crossplane/satisfied_by_materialization.go` and its
sibling files) owns the cross-scope join against active CrossplaneXRD facts,
`ExtractCrossplaneSatisfiedByEdgeRows`, and the `SATISFIED_BY` graph write;
none of that happens here.

## Exported surface

- `BuildCrossplaneSatisfiedByMaterializationReducerIntent` builds the
  `crossplane_satisfied_by_materialization` intent, anchored to the earliest
  accepted `content_entity` fact.

See `doc.go` for the full godoc contract.

## Dependencies

The builder depends on `internal/projector/intent.FactLookup`,
`internal/projector/intent.ReducerIntent`, and
`internal/projector/intent.SourceSystem`; this package must not import the
root projector package — root already imports this package to dispatch to
it, so the reverse import would cycle. It reads `internal/reducer` for the
domain constant.

This family carries no decode seam: `triggerFact` reads only the
`entity_type`/`entity_kind` payload keys through a package-local
`payloadString` copy (`payload.go`, a byte-for-byte trim of root's
`payload.go` helper of the same name — this package cannot import root, so
the shared logic is duplicated rather than referenced).

## Telemetry

This package emits no signal directly. Root intent enqueue remains covered by `eshu_dp_reducer_intents_enqueued_total`; the reducer handler retains `eshu_dp_reducer_executions_total`, `eshu_dp_reducer_run_duration_seconds`, and `eshu_dp_crossplane_satisfied_by_edges_total` for its own execution and edge writes. The `eshu_dp_crossplane_redrive_*` counters belong to the reducer's separate redrive sweep, not to intent enqueue.

## Gotchas / invariants

- The candidate-kind list (`candidateFactKinds`) must stay in sync with
  `triggerFact` — it exists so `FirstAcrossKinds` can skip kinds the
  generation does not carry before evaluating the predicate, not to change
  admission.
- `triggerFact` checks `entity_kind` first, falling back to `entity_type`,
  mirroring `projector.buildContentEntityRecord`'s dual-path read. Both keys
  must be checked in that order; `K8sResource`, `CrossplaneXRD`, and
  `CrossplaneComposition` are candidates, including under excluded paths so
  the reducer retract still runs (`satisfied_by_retract_regression_test.go`).
- `SourceSystem` is the shared two-tier `projectorintent.SourceSystem`
  (trimmed `SourceRef.SourceSystem`, else trimmed `CollectorKind`). The
  pre-extraction root helper (`crossplaneSatisfiedBySourceSystem`) had the
  identical two-tier body, so this is NOT a behavior change — do not
  reintroduce a package-local copy.
- **The root fan-out parity fixture does not cover this domain.**
  `reducer.DomainCrossplaneSatisfiedByMaterialization` is absent from both
  `fanOutParityExpectations` and `fanOutParityExpectedOrder` in
  `../runtime/scope_generation_intents_fanout_parity_test.go`, and the shared fixture
  in `../runtime/scope_generation_intents_fanout_test.go` carries no
  `K8sResource`/`CrossplaneXRD` content-entity fact. This package's own tests
  are the only coverage for the reason string, entity key, and source-system
  derivation.
- `crossplaneSatisfiedByEntityFactKind` duplicates root's
  `FactKindParsedEntityObserved` (`"content_entity"`,
  `go/internal/projector/decode/fact_kind.go`) as a literal rather than an import,
  because root imports this package to dispatch and the reverse direction
  would cycle.
- Do not decode a second payload field beyond `entity_type`/`entity_kind`,
  and do not check a schema version here; the reducer handler owns the
  cross-scope evidence load.
- Do not move lookup construction, assembly, queue writes, retries, graph
  writes, or telemetry into this package.

## Related docs

- [Projector architecture](../README.md)
- [Intent contract](../intent/README.md)

The family's private `crossplaneSatisfiedBySourceSystem` helper was compared
body-for-body against `projectorintent.SourceSystem` and found identical -- two
tiers, both trimmed, no third literal fallback -- so it was dropped in favour of
the shared seam rather than moved. The package's own tier tests set the two
tiers to different values (`kubernetes_live` against `kubelet_scanner`), so a
regression that swapped the tier order fails them; a test giving both tiers the
same value would pass either way and prove only that a label was produced.

Unlike some sibling families, the root fan-out parity fixture does NOT cover this
domain: `DomainCrossplaneSatisfiedByMaterialization` appears in neither
`fanOutParityExpectations` nor `fanOutParityExpectedOrder`, and the shared fixture
carries no `k8s_resource` or `crossplane_xrd` content-entity fact. This package's
own tests are therefore the only thing asserting these values -- do not rely on
the parity fixture as a safety net for a change here.
