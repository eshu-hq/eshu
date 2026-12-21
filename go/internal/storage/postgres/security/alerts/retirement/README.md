# Security-Alert Scope Retirement Reads

## Purpose

`internal/storage/postgres/security/alerts/retirement` reads the
security-alert scopes the coordinator's planner must retire (#9019, #9071).
When a target is removed, renamed, or split/merged across org shards, any
unplanned scope keeps its last active generation, and every alert list, count,
and inventory read joins `ingestion_scopes.active_generation_id`, so the
planner retires it with an empty generation.

## Ownership boundary

This package owns the candidate read only. The planner
(`internal/coordinator/security/alert`) decides what is planned and creates
the retirement work items; the extension host
(`internal/collector/extensionhost`) fulfills `#retire` items host-side with an
empty `TrustedDeletion` generation carrying `shard.RetirementFreshnessHint`
without launching a satellite; the zero-repository read state it commits is
written by `security/alerts/unread`.

## Exported surface

- `CandidatesQuery` — the exact statement, exported for the live EXPLAIN proof.
- `Reader`, `NewReader`, `Reader.RetirementCandidates` — the planner's
  `ShardScopeReader` port.

See `doc.go` for the full godoc contract.

## Dependencies

- `internal/scope/org/shard` — the `RetirementFreshnessHint` marker.
- `internal/storage/postgres/db` — the `Queryer` and `Rows` contracts.
- `internal/storage/postgres/array` — text array arguments.

## Telemetry

None of its own. Production wires the reader over an `InstrumentedDB` with
store name `security_alert_shard_scopes`, so the read's duration and errors
appear on the Postgres store metrics and spans.

## Gotchas / invariants

- Instance-scoped lookups use the partial index
  `ingestion_scopes_security_alert_active_idx` (migration 544) on
  `((payload->>'instance_id'), scope_id) WHERE collector_kind = 'security_alert'
  AND active_generation_id IS NOT NULL`; org-base lookups guard the `$2` arms
  with `cardinality($2::text[]) > 0` and use `ingestion_scopes_parent_idx` and
  `ingestion_scopes_pkey`; generation and read-state joins probe primary keys.
  Live proofs EXPLAIN both shapes on more than 10k scopes.
- The read skips any scope whose active generation already carries
  `scope_generations.freshness_hint = shard.RetirementFreshnessHint` ($4) or
  whose org read state has `repositories_total = 0`, so already-retired scopes
  are never re-enqueued. A generation without a read state (repository targets
  or pre-#8943 rows) is still a candidate unless its freshness hint is the
  retirement marker.
- An error is returned, never an empty list.
- Never import the parent `postgres` package.

## Related docs

- `docs/public/reference/security-intelligence-provider-alert-parity.md`
