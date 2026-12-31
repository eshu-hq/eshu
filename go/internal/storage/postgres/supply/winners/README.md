# internal/storage/postgres/supply/winners

Supply-chain impact canonical winners read-model write, maintenance, and
advisory-group reader layer in Postgres.

## Where this fits in the pipeline

```mermaid
flowchart LR
  A["Impact Writer\n(SupplyChainImpactBeginner)"] -->|supports + staging capture| B["supply_chain_impact_finding_supports\n+ winners_dirty_staging"]
  B -->|ResweepWinnersKeyed /\nResweepWinnersKeyedShard /\nResweepWinnersUnlessCurrent| C["SupplyChainImpactWinnersStore"]
  C -->|reconcile + watermark + contract| D["supply_chain_impact_canonical_winners\n+ winners_materialization\n+ enrichment_first_carry"]
  C -->|WakeWinnersWatermark\n(in-tx + post-commit)| E["queue/reducer\n(reducer_waiting_items)"]
  D -->|QualifyingAdvisoryGroupWinners /\nListActiveFindingCVEIDs| F["supply/impact.WinnersReader\n(advisory projection & EPSS)"]
```

## Internal flow

```mermaid
flowchart TB
  A["SupplyChainImpactBeginner.BeginSupplyChainImpactTx"] --> B["fanout.SupplyChainImpactBeginner\n(sets supports-writer fence)"]
  B --> C["SupplyChainImpactTx\n(composes fanout.TxView +\nwinners staging capture +\nprotected scan auth/publish)"]
  C -->|Commit| D["fanout.TxView.Commit()\n(flushes supports + stored-key metrics)\n+ flushCapture()"]
  E["SupplyChainImpactWinnersStore"] --> F{"Resweep path"}
  F -->|Keyed / Sharded| G["advisory lock -> contract check ->\nstaging collapse -> chunk probe ->\nwinners apply + enrichment carry ->\nsettle + watermark + wake"]
  F -->|Bounded Full Sweep| H["start -> bounded identifier-range batches\n(adaptive copies budget + halving) ->\nfinal watermark + contract stamp + wake"]
```

## Exported Surface

- `SupplyChainImpactWinnersStore` and `NewSupplyChainImpactWinnersStore` —
  keyed, sharded (`SupplyChainImpactWinnersShardCount`,
  `SupplyChainImpactWinnersShardID`), contract-guarded bounded full-sweep
  (`ResweepWinnersUnlessCurrent`, `ResweepWinnersUnlessNewer`), and
  single-transaction full (`ResweepWinners`, `RebuildAllWinners`) maintenance
  over `supply_chain_impact_canonical_winners`, plus watermark, contract, and
  supports-gate reads.
- `SupplyChainImpactBeginner` / `SupplyChainImpactTx` /
  `NewSupplyChainImpactTx` — writer transaction composing `fanout.TxView`
  (supports upserts, retracted support deletion, first-seen claims, stored-key
  telemetry, and fact-write-stop / go-evidence-lock classification) with
  winners dirty-key staging capture and protected-scan authorization and
  publication.
- `PostgresSupplyChainImpactFencingTokenIssuer` — monotonic write-admission
  fencing token issuer over `supply_chain_impact_fencing_token_seq`.
- `QualifyingAdvisoryGroupWinners`, `AdvisoryGroupWinnersWatermark`,
  `AdvisoryGroupWinnersFullSweepState`, and `ListActiveFindingCVEIDs` —
  free read functions over `db.Queryer` that `supply/impact.WinnersReader` forwards to.
- Constants `SupplyChainImpactWinnersContractVersion`,
  `SupplyChainImpactWinnersShardCount`, `WinnersFullSweepMaxCopies`,
  `WinnersFullSweepMinCopies`, `WinnersFullSweepBatchTarget`, and
  `WinnersPostCommitWakeTimeout`.

## Dependencies

- `internal/storage/postgres/db` — `db.Queryer`, `db.Transaction`,
  `db.Beginner`, `db.ExecQueryer`
- `internal/storage/postgres/internal/pgshared` — shared supply-chain SQL
  expression builders, backfill markers, wake error classification, and
  commit-deferred wake requeue helpers
- `internal/storage/postgres/supply/fanout` — composed `TxView` supports and
  first-seen writer transaction
- `internal/storage/postgres/queue/reducer` — `WakeWinnersWatermark` for
  in-transaction and post-commit waiting-item wakes
- `internal/contract/advisory`, `internal/contract/fact/write`,
  `internal/contract/model/supply`, `internal/contract/model/supply/cvss`
- `internal/telemetry` — phase histograms, span events, write-conflict,
  staging-collapse, scope-budget, and full-sweep metrics

This package never imports the `storage/postgres` root package or any Layer 2/3
package (`reducer`, `projector`, `collector`, `coordinator`, `runtime`,
`relationships`, `correlation`).

## Telemetry

- Phase durations, span events, staging-collapse counts, scope-expansion and
  per-shard deferral counters, scanned-volume escapes, write-conflict counters,
  and bounded full-sweep progress/halving/abort metrics and log lines are
  documented in `docs/public/reference/telemetry/supply-chain-impact-supports.md`.

## Invariants

- Every resweep path takes its advisory lock before reading the clock or
  reconciling rows and stamps monotonic watermarks (`GREATEST`).
  `ResweepWinners` and `ResweepWinnersKeyed` run both an in-transaction
  `WakeWinnersWatermark` and a detached bounded post-commit re-wake,
  `ResweepWinnersKeyedShard` gates both on `shouldWakeWinnersShard`, and
  bounded full sweeps run only the post-commit wake in a separate 2 s
  `lock_timeout` transaction (enforced by `TestWaitingWakeCensus`).
- `ResweepWinners` is the sole caller of single-transaction `resweepFull`;
  all maintainer routes execute bounded full sweeps (`TestResweepFullHasOneCaller`).
- Direct `INSERT INTO supply_chain_impact_winners_dirty_log` writes stay
  confined to `staging_collapse.go`, `sharding.go`, and `keyed_settle_sql.go`
  (`TestWinnersDirtyLogWritesStayInCollapseAndConvert`).

## Verification

```bash
go -C go test -race -count=1 ./internal/storage/postgres/supply/winners
```
