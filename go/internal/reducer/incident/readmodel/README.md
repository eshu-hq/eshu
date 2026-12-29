# Incident and PagerDuty read-model projector

## Purpose

Projects committed PagerDuty `incident_routing.*` and `incident.*` generations
into `pagerduty_entities_current` (services, business services, integrations,
escalation policies, on-call schedules, teams, service dependencies) and
`incidents_current` (incidents and correlated triggering alert summaries).

## Ownership boundary

Owns typed decoding, per-fact `input_invalid` quarantine isolation, allowlisted
row construction, alert-to-incident correlation within a generation,
completeness gating on coverage warnings, and projection telemetry.
Transactional Postgres persistence belongs to
`internal/storage/postgres/pagerdutyentities`; graph routing evidence belongs
to `internal/reducer/incident`.

## Exported surface

- `Projector`, `NewProjector`, `Projector.Project`, `Projector.ProbeScope`, `ScopeProbe`
  (zero-refresh probe passthrough)
- `Writer`, `Request`, `Result`
- `IncidentRoutingReadModelBinding`, `IncidentContextReadModelBinding` —
  `contract.Bind` registry bindings

See `doc.go` for the full contract.

## Dependencies

Depends on `internal/facts`, `internal/facts/incident`,
`internal/reducer/factdecode`, `internal/reducer/schemadecode`,
`internal/storage/postgres/pagerdutyentities`, and `internal/telemetry`.

## Telemetry

Emits `eshu_dp_pagerduty_entities_rows_total{outcome}` and
`eshu_dp_incidents_current_rows_total{outcome}` (`projected`, `stale_skipped`,
`deleted`, `pruned`, `quarantined`) plus structured INFO log
`incident read model projection completed`.

## Gotchas / invariants

- Activates `incident_routing.observed_pagerduty_integration` and consumes all
  four PagerDuty/incident kinds through `schemadecode.Decode*`.
- A partial `incident_routing.coverage_warning` or any quarantined fact blocks
  complete-generation pruning so existing rows are never dropped on partial
  input.
- A whitespace-only required identity (`service_id`, `policy_id`,
  `provider_incident_id`, `alert_id`, ...) or zero `observed_at` is
  quarantined per-fact (`BlankIdentityError`) instead of reaching the store,
  whose whole-batch key validation would abort the generation.
- The handler passes `ReconcileComplete=false` for git delta generations
  (`delta_generation` on the repository fact): a delta carries changed files
  only, so absence is not deletion evidence and nothing is pruned.
- An `incident.alert` tombstone removes that alert from the incident's
  `triggering_alerts` at merge time, in either envelope order; the store
  upsert replaces the stored list wholesale, so a tombstoned alert never
  lingers past the generation that deleted it.
- Never stores `integration_key`, `routing_key`, webhook secrets, or personal
  contact methods.
- On-call schedule projections normalize `current_on_calls` at write time by
  dropping shifts whose `end` is strictly before the observation timestamp
  (deterministic under replay) and deduplicating on `(user, escalation_level,
  start, end)` across escalation policies in first-occurrence order.

- Empty generations prune. The projector emits a zero-refresh
  intent for a complete, non-first `pagerduty` or `terraform_state`
  generation with no incident, incident-context, or incident-routing facts. The handler probes
  `Projector.ProbeScope` first. A superseded generation acks without any
  write; with no prior rows on the first attempt it acks without calling
  `Project`; otherwise it calls `Project` with no envelopes and
  `ReconcileComplete=true`, which prunes both tables under the
  active-generation fence, and retracts graph evidence and topology only
  after that write is not `Superseded`.

## Related docs

- [Incident reducer](../README.md)
- [PagerDuty entities Postgres store](../../../storage/postgres/pagerdutyentities/README.md)
