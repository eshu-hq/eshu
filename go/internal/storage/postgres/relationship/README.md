<!-- SPDX-License-Identifier: MIT -->
<!-- Copyright (c) 2025-2026 eshu-hq -->

# storage/postgres/relationship

Postgres relationship evidence, generation activation, corpus-fence, completion
wake, reopen-fingerprint, and drift-backstop persistence (`RelationshipStore`,
`RelationshipBackstopStore`).

## Ownership

- `RelationshipStore` (`store.go`, `evidence_batch.go`, `resolved.go`,
  `restricted_fence.go`, `reopen_correlation.go`, `corpus_fingerprints.go`,
  `completion_wake.go`, `generation_lookup.go`, `schema.go`):
  - Evidence fact, assertion, candidate, generation, and append-only
    `resolved_relationships` writes (`ON CONFLICT DO NOTHING`, see
    `resolved_writers_test.go`).
  - Generation activation (`ActivateResolutionGeneration`,
    `ActivateResolutionGenerationForClaim`,
    `ActivateOrphanedRetractionGeneration`, `CommitGeneration`) serialized
    under `activateWithConsumerWake` (`activation_wake_writers_test.go`) and
    the per-scope activation rendezvous lock with post-commit waiting-wait
    re-wakes.
  - Corpus-wide and restricted per-item completeness fences (including
    same-snapshot fingerprinted reads) and reopen-fingerprint recording,
    invalidation, and completion wakes.
  - Authority and fence lookup adapters (`NewRelationshipGenerationActiveLookup`,
    `NewRelationshipGenerationsCompleteLookup`,
    `NewRelationshipGenerationsIncompleteScopesLookup`).
- `RelationshipBackstopStore` (`backstop_store.go`):
  - Sharded drift backstop probing, targeted maintenance delegation through
    `ingestion.IngestionStore`, and L1/L2 ordered correlation reopen waves.

## Dependencies

Depends on `db`, `array`, `backfill`, `backfill/targeted`, `facts/active`,
`facts/payload`, `ingestion`, `internal/pgshared`, `queue/reducer`, `tfstate`,
`contract/*`, and `telemetry`. Never imports root `storage/postgres`.

## Telemetry

Records own-gate activation wake metrics (`eshu_dp_reducer_own_gate_wake_total`),
completion wake metrics (`eshu_dp_reducer_completion_wake_total`), and backstop
shard duration / drift counters via `telemetry.Instruments`.

## Gotchas / invariants

- Every statement that sets `relationship_generations.status = 'active'` must
  execute through `activateWithConsumerWake` (`activation_wake_writers_test.go`).
- `resolved_relationships` is append-only (`ON CONFLICT DO NOTHING`); only
  `intents/upsert.go` (`DeleteStaleResolvedSQL`) and the single registered
  Rule A retention deleter (`retention/relationships/sql.go`) may delete rows
  (`resolved_writers_test.go`, `resolved_deleter_allowlist_test.go`).
- Reopen and wake statements preserve `work_item_id COLLATE "C"` lock order and
  cross-domain L1/L2 ordering.
