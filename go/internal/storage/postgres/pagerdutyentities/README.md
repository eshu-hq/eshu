# PagerDuty entities and incidents Postgres store

## Purpose

Persists current-state PagerDuty entities into `pagerduty_entities_current` and
incidents (with correlated triggering alert summaries) into `incidents_current`
(migration `474_observability_pagerduty_read_models.sql`) for fleet search.

## Ownership boundary

Owns transactional SQL persistence, deduplication, deterministic batch ordering,
generation-aware fencing, tombstones, and complete-generation pruning for both
`pagerduty_entities_current` and `incidents_current`. Decoding `incident.*` and
`incident_routing.*` fact payloads belongs to `internal/reducer/incident/readmodel`.

## Exported surface

- `Store`, `NewStore` — transactional store over `db.ExecQueryer`
- `Store.ReplaceScopeGeneration` — single-transaction batched upsert, tombstone
  delete, and complete-generation stale-row prune across both tables
- `Store.ProbeScope`, `ScopeProbe` — bounded `EXISTS` probe over both tables
  on their `scope_id` index prefix plus the scope's active generation; backs
  the reducer zero-refresh gate
- `Entity`, `EntityDeletion`, `Incident`, `IncidentDeletion`,
  `TriggeringAlertSummary`, `GenerationWrite`, `WriteResult`
- `ErrTransactionRequired`, `PruneStatus*`, `PruneFenceSource*`

See `doc.go` for the full contract.

## Dependencies

Depends on `internal/storage/postgres/array` and `internal/storage/postgres/db`.
Must not import reducer, projector, or query packages.

## Telemetry

Emits no metrics directly; callers (`internal/reducer/incident/readmodel`)
record `eshu_dp_pagerduty_entities_rows_total{outcome}`,
`eshu_dp_incidents_current_rows_total{outcome}`, and completion logs from
`WriteResult`.

## Gotchas / invariants

- Uses `pg_advisory_xact_lock(hashtextextended('pagerduty_entities_current|' || $1, 0))`
  (never `md5()`) so concurrent writers for one scope serialize without deadlock.
- Both tables enforce generation-aware fencing: within one generation the higher `fencing_token` wins, then `observed_at`; across generations the later `observed_at` wins, then `fencing_token`, then `generation_id` (bytewise)
  on upserts, tombstones, and prunes, so a newer generation on its first
  lease outranks an older generation that retried.
- Only complete generations prune absent rows; partial generations stay additive.
- Both tables reference `ingestion_scopes(scope_id) ON DELETE CASCADE`
  (retirement census phase 3).

- `ProbeScope` is the zero-refresh probe: one statement returning
  `EXISTS` on `pagerduty_entities_current` OR `EXISTS` on `incidents_current`
  for the scope, and the scope's `ingestion_scopes.active_generation_id`
  (primary-key lookup). `Superseded` is set when a different generation is
  active, the same rule `ReplaceScopeGeneration` applies. It reads outside a transaction and takes no lock; the
  reducer calls it while it holds the scope's reducer conflict lease, the
  only writer of these tables. Live `EXPLAIN (ANALYZE, BUFFERS)` over 200
  scopes shows Index Only Scans on the `scope_id`-leading browse indexes of
  both tables (2-3 shared buffers each). The `ingestion_scopes` arm is a
  primary-key equality lookup; on the 201-row plan fixture the planner may
  choose a Seq Scan over that few-page table, so the plan test logs that node
  rather than asserting it.
- Empty generations prune. A complete, non-first `pagerduty` or
  `terraform_state` generation with no incident, incident-context
  (`change.record`, `incident.lifecycle_event`), or incident-routing facts
  enqueues a zero-refresh intent. When either table holds rows for the
  scope, the reducer writes an empty complete generation and both tables
  prune. Rows stay when the generation is a delta, or when the ingestion
  successor guard refused a fully empty snapshot that had no
  `allow_empty_successor` attestation.

## Related docs

- [Postgres migrations](../migrations/README.md)
- [Incident read-model projector](../../../reducer/incident/readmodel/README.md)
