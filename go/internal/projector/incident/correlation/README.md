# Incident-repository correlation projector intents

## Purpose

This package recognizes Terraform state (`terraform_state_*`) and PagerDuty
incident-routing (`incident_routing.*`) evidence in a committed scope
generation and builds one `incident_repository_correlation` reducer intent so
PagerDuty service-to-repository links refresh automatically on generation
commits.

## Ownership boundary

This package owns only trigger-fact selection and `ReducerIntent` construction
for `DomainIncidentRepositoryCorrelation`. Root `internal/projector/runtime`
owns scope validation, fact-lookup construction, deterministic sorting, queue
enqueue, retries, and telemetry. `internal/reducer/incident` owns backend
locator resolution and durable correlation publication.

## Exported surface

- `BuildReducerIntent` builds the `incident_repository_correlation` intent,
  anchored to the earliest matching candidate fact in original input order
  across PagerDuty `terraform_state_resource` facts (resource type `pagerduty_*`
  or PagerDuty provider) and `factsincident.IncidentRoutingFactKinds()`.

See `doc.go` for the full godoc contract.

## Dependencies

Depends on `internal/facts`, `internal/facts/cloud`, `internal/facts/incident`,
`internal/projector/decode`, `internal/projector/intent`, and `internal/reducer`.
Must not import `internal/projector/runtime`.

## Telemetry

Emits no signals directly. Root intent enqueue is covered by
`eshu_dp_reducer_intents_enqueued_total`; reducer execution is covered by
`eshu_dp_incident_repository_correlations_total`.

## Gotchas / invariants

- Uses `lookup.FirstAcrossKinds` so the earliest candidate fact in input order
  always wins, keeping reducer claims stable across reprojections.
- Uses `EntityKey = "incident_repository_correlation:" + scopeID` so at most
  one intent is enqueued per scope generation.
- Never decodes payloads or writes storage/graph rows.

## Related docs

- [Incident projector namespace](../README.md)
- [Incident-routing projector intents](../routing/README.md)
- [Projector runtime](../../runtime/README.md)
