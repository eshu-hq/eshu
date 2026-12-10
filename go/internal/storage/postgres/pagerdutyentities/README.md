# PagerDuty entities and incidents Postgres store

## Purpose

Persists current-state PagerDuty entities into `pagerduty_entities_current` and
incidents (with correlated triggering alert summaries) into `incidents_current`
(migration `474_observability_pagerduty_read_models.sql`) for fleet search.

## Ownership boundary

Owns transactional SQL persistence, deduplication, deterministic batch ordering,
monotonic fencing, tombstones, and complete-generation pruning for both
`pagerduty_entities_current` and `incidents_current`. Decoding `incident.*` and
`incident_routing.*` fact payloads belongs to `internal/reducer/incident/readmodel`.

## Exported surface

- `Store`, `NewStore` — transactional store over `db.ExecQueryer`
- `Store.ReplaceScopeGeneration` — single-transaction batched upsert, tombstone
  delete, and complete-generation stale-row prune across both tables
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
- Both tables enforce monotonic `(fencing_token, observed_at)` ordering on
  upserts, tombstones, and prunes.
- Only complete generations prune absent rows; partial generations stay additive.
- Both tables reference `ingestion_scopes(scope_id) ON DELETE CASCADE`
  (retirement census phase 3).

- Known limitation (#12436): pruning runs only when the domain's reducer
  intent fires, and intents are fact-triggered. A later generation in the
  same scope that commits with zero facts for this domain produces no
  intent, so prior rows stay — with their original `generation_id` and
  `observed_at` visible — until the next non-empty generation in that
  scope prunes them. Empty generations do not prune today.

## Related docs

- [Postgres migrations](../migrations/README.md)
- [Incident read-model projector](../../../reducer/incident/readmodel/README.md)
