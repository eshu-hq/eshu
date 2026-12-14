# Documentation materialization projector intents

## Purpose

This package recognizes documentation content facts for one scope generation
and builds the reducer intent that asks `DomainDocumentationMaterialization`
to project canonical `DOCUMENTS` edges from exact entity mentions and retract
stale ones. Before eshu-hq/eshu#12262 the domain had a registered reducer
handler but no projector builder, so committed documentation generations never
reached it.

## Ownership boundary

The package owns only the trigger selection and the reducer-intent value. The
root `internal/projector/runtime` package constructs the immutable fact lookup,
calls this builder from `appendScopeGenerationReducerIntents`, and owns queue
writes, retries, and telemetry. The reducer's
`DocumentationEdgeMaterializationHandler` (`go/internal/reducer`) loads the
generation's documentation facts itself and owns every edge write and retract.

## Exported surface

- `BuildMaterializationReducerIntent` builds the
  `documentation_materialization` intent, anchored to the earliest
  `documentation_document`, `documentation_section`, `documentation_link`, or
  `documentation_entity_mention` fact.

See `doc.go` for the godoc contract.

## Dependencies

`internal/projector/intent` (`FactLookup`, `ReducerIntent`, `SourceSystem`),
`internal/facts/docs` for the kind constants, and `internal/reducer` for the
domain constant. This package must not import the root projector package.

## Telemetry

This package emits no signal directly. Root intent enqueue remains covered by
`eshu_dp_reducer_intents_enqueued_total`; the reducer handler logs
`documentation materialization started` and `documentation materialization
completed` with `edge_count`.

## Gotchas / invariants

- The Go package name is `docintent`: `go/build` ignores any file declaring
  `package documentation`, so the directory and package names differ, as in
  `internal/mcp/documentation` (`doctools`).

- One intent per scope generation: `EntityKey` is
  `documentation_materialization:<scope>` however many documentation facts the
  generation carries.
- `documentation_source` alone never triggers: it carries connector metadata,
  not content the edge materializer reads.
- The kind order in `triggerKinds` is not a priority; the anchor is the
  earliest fact in input order.

## Verification

Run this package's tests, the root runtime regression
`TestBuildProjectionQueuesDocumentationMaterialization`, and the probe-count
guard `TestReducerIntentProbeCountMatchesDocumentedCount`.

## Related docs

- [Projector architecture](../README.md)
- [Intent contract](../intent/README.md)
- [Reducer domain catalog](../../reducer/domain-catalog.md)
