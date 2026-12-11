# Observability assets read-model projector

## Purpose

Projects committed `observability.*` fact generations into the indexed Postgres
`observability_assets_current` table (dashboards, folders, datasources, alert
and recording rules, contact points, active alerts, scrape targets, log streams,
traced services, service-graph edges, and declared/applied observability
resources) for fleet search.

## Ownership boundary

Owns typed decoding, per-fact `input_invalid` quarantine isolation, allowlisted
row construction, completeness gating on coverage warnings, and projection
telemetry. Transactional Postgres persistence belongs to
`internal/storage/postgres/observabilityassets`; coverage correlation belongs to
the parent `internal/reducer/obscoverage` package.

## Exported surface

- `Projector`, `NewProjector`, `Projector.Project`, `Projector.ProbeScope`, `ScopeProbe`
  (zero-refresh probe passthrough, #12436)
- `Writer`, `Request`, `Result`
- `ObservabilityAssetsProjectBinding` — `contract.Bind` registry binding

See `doc.go` for the full contract.

## Dependencies

Depends on `internal/facts`, `internal/reducer/factdecode`,
`internal/reducer/schemadecode`, `internal/storage/postgres/observabilityassets`,
and `internal/telemetry`.

## Telemetry

Emits `eshu_dp_observability_assets_rows_total{outcome}` (`projected`,
`stale_skipped`, `deleted`, `pruned`, `quarantined`) and structured INFO log
`observability assets projection completed`. Quarantined facts are returned for
caller recording via `factdecode.RecordQuarantinedFacts`.

## Gotchas / invariants

- Every observability fact is decoded through `schemadecode.DecodeObservability*`;
  raw payload map lookups are forbidden.
- A blocking coverage warning (`outcome=partial`) or any quarantined fact marks
  the projection incomplete so prior rows are never pruned on partial input.
- A built asset with a blank source instance, no provider object uid and no
  stable fallback identity, or zero `observed_at` is quarantined per-fact
  (`BlankIdentityError`) instead of reaching the store, whose whole-batch
  key validation would abort the generation. Declared/applied kinds whose
  uid fields are absent fall back to the fact's stable key — the declaring
  source anchor is their identity — so only a fact with no stable identity
  at all quarantines. Rules without a provider uid key on an escaped,
  position-preserving namespace/file/group/name encoding, because a bare
  rule name repeats across groups in one instance and an unescaped join
  would collapse distinct rules whose anchors contain slashes.
- The handler passes `ReconcileComplete=false` for git delta generations
  (`delta_generation` on the repository fact): a delta carries changed files
  only, so absence is not deletion evidence and nothing is pruned.
- No raw log bodies, trace spans, datasource credentials, or webhook secrets are
  projected.

- Empty generations prune (#12436). The projector emits a zero-refresh
  intent for a complete, non-first generation of an eligible collector that
  carries zero `observability.*` facts. The handler probes
  `Projector.ProbeScope` first. A superseded generation acks without any
  write; with no prior rows on the first attempt it acks without calling
  `Project`; otherwise it calls `Project` with no envelopes and
  `ReconcileComplete=true`, which prunes every row under the
  active-generation fence, and retracts the graph topology only after that
  write is not `Superseded`. A generation holding
  only `observability.source_instance` emits no intent (#12235 ruling).

## Related docs

- [Observability coverage reducer](../README.md)
- [Observability assets Postgres store](../../../storage/postgres/observabilityassets/README.md)
