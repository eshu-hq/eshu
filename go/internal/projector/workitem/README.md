# Work item read-model projector intents

## Purpose

This package recognizes Jira work-item facts for one scope generation and
builds the reducer intent that asks `DomainWorkItemReadModel` to project them
into the `work_items_current` Postgres read model (eshu-hq/eshu#12262). Before
this builder no reducer domain ran for `work_item.*` facts, so a current-state
work-item table could never fill automatically.

## Ownership boundary

The package owns only the trigger selection and the reducer-intent value. Root
`internal/projector/runtime` builds the immutable fact lookup and calls this
builder from `appendScopeGenerationReducerIntents`. The reducer's
`internal/reducer/workitem` handler loads the generation's facts, decodes them
through `schemadecode`, and owns every write.

## Exported surface

- `BuildReadModelReducerIntent` builds the `work_item_read_model` intent,
  anchored to the earliest `work_item.record` or `work_item.external_link`
  fact.

See `doc.go` for the godoc contract.

## Dependencies

`internal/projector/intent`, `internal/facts` for the kind constants, and
`internal/reducer` for the domain constant. This package must not import the
root projector package.

## Telemetry

This package emits no signal directly. Root intent enqueue remains covered by
`eshu_dp_reducer_intents_enqueued_total`; the reducer handler emits
`eshu_dp_current_state_read_model_rows_total{table="work_items_current"}` and
the `work item read model projection completed` log.

## Gotchas / invariants

- One intent per scope generation: `EntityKey` is
  `work_item_read_model:<scope>`.
- Project, issue-type, status, workflow, field metadata, warnings, and
  transitions do not trigger; the read model reads only records and external
  links.

## Verification

Run this package's tests and the root probe-count guard
`TestReducerIntentProbeCountMatchesDocumentedCount`.

## Related docs

- [Projector architecture](../README.md)
- [Intent contract](../intent/README.md)
- [Reducer domain catalog](../../reducer/domain-catalog.md)
