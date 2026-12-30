<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/facts/streaming

Streaming batched `fact_records` persistence, the unchanged-row skip guard, and
cross-scope/cross-generation `fact_id` owner-conflict detection and refusal
telemetry.

## Ownership

- `UpsertStreamingFacts` streams `facts.Envelope` batches, enforces
  scope/generation identity, deduplicates within each batch by highest fencing
  token, and hands only accepted + unchanged envelopes to the caller's
  `afterBatch` hook.
- `FactIDOwnerConflictError` and `RecordFactIDOwnerConflict` surface foreign
  `fact_id` collisions without logging payloads.
- `SelectUnchangedFactIDs` and `GuardedFactValuesFor` keep the unchanged-row
  discriminator aligned with `UpsertFactBatchSuffix`.

## Dependencies

Depends on `db`, `facts`, `facts/payload`, `internal/pgshared`, and
`telemetry`. Must not import the parent `storage/postgres` package.

## Telemetry

`RecordFactIDOwnerConflict` increments `eshu_dp_fact_id_scope_conflicts_total`
and emits one structured `ERROR` log (`fact_id_owner_conflict`) per refused
generation.

## Gotchas / invariants

- `UpsertFactBatchPrefix`, `UpsertFactBatchSuffix`, `FactGuardSkippedColumns`,
  and `SelectUnchangedFactIDs` must stay in lockstep (pinned by
  `TestUpsertFactBatchGuardLockstep` in the parent package).
- Plain non-RETURNING batch writes stay restricted to the parent package so
  no production caller bypasses owner-conflict reporting.
