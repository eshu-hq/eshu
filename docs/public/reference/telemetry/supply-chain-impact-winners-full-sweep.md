# Bounded Full Winners Sweep

The full winners resweep used to run in one transaction. On the QA corpus that
took 6,388 to 6,635 seconds. A pod roll threw all of that work away, and the
long snapshot held back vacuum and blocked `CREATE INDEX CONCURRENTLY`. Since
#11119 the guarded full runs as a sweep of short transactions:

- **Start.** It pins the stamp ceiling `S_start` from the database clock, the
  previous watermark, and the supports-ready gate in the singleton row
  `supply_chain_impact_winners_full_sweep` (migration 367).
- **Batches.** Each batch folds staging into the dirty log through the bounded
  collapse. It then reads the next identifier-edged range of
  `supply_chain_impact_finding_supports`, sized by an adaptive copies budget
  (default 50,000, floor 2,500, target 20 s per batch). It drains that range's
  fact marks from the dirty log, ranks and writes the range's winners, and
  advances the persisted cursor by compare-and-set.
- **Final.** One transaction stamps the watermark
  `GREATEST(prev, LEAST(S_start, residual_min - 1us))` and the contract, and
  closes the sweep. The waiting wake runs after that commit, under a 2 s
  `lock_timeout`.

No batch writes the watermark or the contract. Readers refuse the winners
route while the watermark is more than two minutes old, so they stay off the
table while it mixes contracts. A killed batch loses only that batch, and the
next tick, on any pod, resumes at the persisted cursor.

## Signals

| Signal | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `eshu_dp_supply_chain_impact_winners_full_sweep_batch_duration_seconds` | histogram | none | Wall time of one committed batch transaction: staging fold, range probe, rank, apply, cursor advance and commit. Every sweep transaction must stay at or under 60 s. The budget adapts toward 20 s, so p99 near 20 s is normal and p99 near 60 s means batches are at the statement guard. |
| `eshu_dp_supply_chain_impact_winners_full_sweep_lock_wait_seconds` | histogram | `outcome` | Time one sweep call spent retrying the resweep advisory lock. `claimed` means a step ran after the wait. `busy` means the call gave the tick back after three tries, and the next tick resumes at the cursor. A steady `busy` rate during a roll means an older binary's single-transaction full holds the lock. |
| `eshu_dp_supply_chain_impact_winners_full_sweep_starts_total` | counter | `restart` | Sweeps started. `restart="true"` means a running sweep was replaced and its cursor discarded. That happens for a sweep of an older contract, a flipped supports-ready gate, or a watermark that moved mid-sweep (a binary that does not read the sweep row wrote the table). |
| `eshu_dp_supply_chain_impact_winners_full_sweep_finishes_total` | counter | none | Sweeps whose final transaction committed the watermark and contract stamp. |

## Reading them at 3 AM

- **A sweep is running.** The row `supply_chain_impact_winners_full_sweep` has
  `s_start` set. `batches_done`, `copies_scanned` and the cursor columns show
  progress, and they survive a roll.
- **The sweep never finishes.** Look at `starts_total{restart="true"}`. A
  rising count means something keeps replacing the sweep: a moved watermark
  during a mixed-binary roll, or a gate that flips.
- **Batches are slow.** A batch p99 above 20 s halves the budget on the next
  batch, down to the 2,500-copy floor. If batches stay near 60 s at the floor,
  the per-copy read rate is the bottleneck (#9805), not the budget.
- **Supports-ready gate closed.** The sweep does not start. The maintainer runs
  the single-transaction full, which records `resweep_duration_seconds` on the
  [winners resweep](supply-chain-impact-winners.md) page.
