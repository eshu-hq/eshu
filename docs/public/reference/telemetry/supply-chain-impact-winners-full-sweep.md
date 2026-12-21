# Bounded Full Winners Sweep

The full winners resweep used to run in one transaction. On the QA corpus that
took 6,388 to 6,635 seconds. A pod roll threw all of that work away, and the
long snapshot held back vacuum and blocked `CREATE INDEX CONCURRENTLY`. Since
#11119 the guarded full runs as a sweep of short transactions:

- **Start.** It folds one bounded staging collapse into the dirty log. If
  the 50,000-row collapse budget cut that collapse, the transaction commits
  the collapse alone as a prefold step and the call repeats (#11836), so a
  sweep starts only once every staged mark it saw is in the dirty log. It
  then pins the stamp ceiling `S_start` from the database clock, the previous
  watermark, the supports-ready gate and the start reason in the singleton
  row `supply_chain_impact_winners_full_sweep` (migration 371). It also
  records the `(seq, dirty_version)` of every scope mark it sees in
  `supply_chain_impact_winners_full_sweep_scope_marks`.
- **Batches.** Each batch folds staging into the dirty log through the bounded
  collapse. It then reads the next identifier-edged range of
  `supply_chain_impact_finding_supports`, sized by an adaptive copies budget.
  Every call starts at the 2,500-copy floor. The budget doubles while a
  batch runs under 5 s (a quarter of the 20 s target), holds between 5 s and
  20 s, and halves above 20 s, so it settles at the first size whose batch
  takes 5 s or more, up to the 50,000 ceiling. It drains that range's fact marks from
  the dirty log and adds them to the NVD baseline trip tally, as every other
  drain does. It ranks and writes the range's winners and advances the
  persisted cursor by compare-and-set.
- **Aborts.** Each step transaction runs under a 55 s deadline. A batch that
  aborts on `statement_timeout` (SQLSTATE 57014) or on that deadline rolls
  back and retries the same cursor at half the budget. At the floor the abort
  is the call's error, with failure class `statement_timeout`.
- **Final.** One transaction deletes the recorded scope marks whose version
  still matches. A scope mark re-marked during the sweep has a higher version
  and stays queued. The transaction then stamps the watermark
  `GREATEST(prev, LEAST(S_start, residual_min - 1us))` and the contract,
  records `last_full_s_start`, and closes the sweep. The waiting wake runs
  after that commit, under a 2 s `lock_timeout`.

No mark is deleted before the final transaction, so an abort or a restart
loses no mark.

## Routes

The single-transaction full runs only through `ResweepWinners`, the backfill
and backstop entry point. No maintainer route reaches it (round-3 ruling,
#11119):

- **Contract full** (`contract_version`, `no_watermark`): the stored contract
  is missing or older than the binary's.
- **Supports-ready full** (`supports_ready`): the supports marker completed
  after both the watermark and the `S_start` of the last finished sweep. The
  start reads `full_needed` again under the lock and starts only while it is
  still true. `last_full_s_start` discharges it even when the final stamp is
  capped under an older queued mark.
- **Keyed cap** (`keyed_cap`): a keyed tick whose admitted window expands
  past the cap deletes no admitted row. It starts the sweep in its own
  transaction, with `S_start` set to the tick stamp, then continues it. While
  a sweep of this binary's contract runs, every keyed tick only continues it.
- **Scanned volume** (`scanned_volume`, #11442): a keyed tick whose first
  admitted identifier alone holds more pre-filter copies than twice the
  scanned-copies budget (80,000 under TOP-1, 20,000 on the fallback). The
  tick counts that identifier index-only before probing it, admits nothing,
  and hands off to the sweep like the keyed cap; inside the sweep, an
  `oversize` single-identifier batch ranks that identifier via the
  marker-gated TOP-1 index-only scan over `covering_winner_v2_idx` plus
  per-key winner point lookup (detoasting only the winning row per key, never
  all copies' payloads) well inside the 55 s step deadline.
- **Closed gate**: a supports-ready gate that reads not ready writes nothing.
  A running sweep is aborted, and the next start after the gate reopens is a
  new sweep from a NULL cursor. An unreadable gate is an error and aborts
  nothing.

No batch writes the watermark or the contract. Readers refuse the winners
route while the watermark is more than two minutes old, so they stay off the
table while it mixes contracts. A killed batch loses only that batch, and the
next tick, on any pod, resumes at the persisted cursor.

## Signals

| Signal | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `eshu_dp_supply_chain_impact_winners_full_sweep_batch_duration_seconds` | histogram | none | Wall time of one committed batch transaction: staging fold, range probe, rank, apply, cursor advance and commit. Every sweep transaction must stay at or under 60 s. The budget doubles under 5 s, holds up to 20 s and halves above it, so batches settle between 5 s and 20 s; a p99 above 20 s means the budget is still halving, and a p99 near 60 s means batches are at the statement guard. |
| `eshu_dp_supply_chain_impact_winners_full_sweep_lock_wait_seconds` | histogram | `outcome` | Time one sweep call spent retrying the resweep advisory lock. `claimed` means a step ran after the wait. `busy` means the call gave the tick back after three tries, and the next tick resumes at the cursor. One maintainer call drives a sweep from start to finish, and the winners partition lease (60 s) is not renewed while it runs, so on a reducer with more than one replica the other pods enter sweep calls and record `busy` on every tick. A steady `busy` rate during a sweep is normal. It means trouble only when the sweep also stops making progress (see below). |
| `eshu_dp_supply_chain_impact_winners_full_sweep_starts_total` | counter | `restart` | Sweeps started. `restart="true"` means a running sweep was replaced and its cursor discarded. That happens for a sweep of an older contract, a flipped supports-ready gate, or a watermark that moved mid-sweep (a binary that does not read the sweep row wrote the table). |
| `eshu_dp_supply_chain_impact_winners_full_sweep_finishes_total` | counter | none | Sweeps whose final transaction committed the watermark and contract stamp. |
| `eshu_dp_supply_chain_impact_winners_full_sweep_budget_halvings_total` | counter | `cause` | Batches that aborted and retried the same cursor at half the budget. `statement_timeout` means a statement hit the 60 s guard. `step_deadline` means the whole batch transaction passed 55 s. |
| `eshu_dp_supply_chain_impact_winners_full_sweep_skips_total` | counter | `reason` | Sweep calls that ran no step. `lock_busy`: the lock stayed busy, and the cursor resumes on the next tick. `contract_current` and `stood_down`: the guard stopped the call. `supports_not_ready`: a closed gate. `full_not_needed`: the supports-ready start found `full_needed` false under the lock. `no_running_sweep` and `restart_not_proven`: a continue-only keyed call, which never starts a sweep. |
| `eshu_dp_supply_chain_impact_winners_full_sweep_aborts_total` | counter | `cause` | Running sweeps a step ended without a stamp. `supports_not_ready`: the gate closed mid-sweep. `full_not_needed` and `restart_not_proven`: a restart the call could not prove a start reason for. The committed batches stay, and the next start is a new sweep. |
| `eshu_dp_supply_chain_impact_winners_full_sweep_prefold_steps_total` | counter | none | Starts (contract, supports-ready or keyed-cap) whose own staging collapse was cut by the budget, so the transaction committed that collapse instead of starting (#11836). A few per sweep start is a staging backlog folding before the start; a count that keeps rising with no start means captures outpace the collapse. |
| `eshu_dp_supply_chain_impact_winners_full_sweep_in_progress` | gauge | none | 1 while the persisted sweep row has a sweep running, 0 otherwise. Every pod sets it after its own sweep commits and on each maintainer contract read, so all pods report the shared sweep. |
| `eshu_dp_supply_chain_impact_winners_full_sweep_batches_done` | gauge | none | Batches the running sweep has committed, from the persisted row. 0 when no sweep runs. |
| `eshu_dp_supply_chain_impact_winners_full_sweep_copies_scanned` | gauge | none | Supports index entries the running sweep has read, from the persisted row. 0 when no sweep runs. Compare it with the `supply_chain_impact_finding_supports` row estimate to read progress. |
| `eshu_dp_supply_chain_impact_winners_scanned_volume_escapes_total` | counter | none | Keyed ticks that took the scanned-volume escape (#11442): the first identifier alone passed twice the scanned-copies budget, so the tick admitted nothing and started or deferred to the sweep. The hot copy count and threshold ride the tick log line and span, never a label. A rising count with no sweep finish means the escape fires but the sweep is not draining. |

## Log lines

All lines carry `full_id`.

| Message | Level | Fields |
| --- | --- | --- |
| `supply chain impact winners full sweep prefolded staging before its start` | INFO | `prefold_rows`, `staging_residual`, `staging_residual_upper_bound` (no `full_id`: no sweep started) |
| `supply chain impact winners keyed-cap sweep start deferred: prefolded staging` | INFO | `prefold_rows`, `remaining`, `remaining_upper_bound`, `watermark` (no `full_id`) |
| `supply chain impact winners full sweep started` | INFO | `reason`, `scope_marks_recorded`, `target_contract_version`, `stored_contract_version`, `s_start`, `previous_watermark`, `staging_residual`, `staging_residual_upper_bound` (rows that committed during the start transaction) |
| `supply chain impact winners full sweep restarted` | WARN | the start fields plus `cause`: `older_contract`, `supports_ready_flipped` or `watermark_moved` |
| `supply chain impact winners full sweep aborted` | WARN | `cause` (`supports_not_ready`, `full_not_needed` or `restart_not_proven`), `reason`, `batches_done`, `copies_scanned` |
| `supply chain impact winners full sweep batch aborted, retrying at half the budget` | WARN | `batch`, `budget_from`, `budget_to`, `cause` |
| `supply chain impact winners full sweep batch aborted at the budget floor` | ERROR | `batch`, `budget`, `cause`, `failure_class`, `error` |
| `supply chain impact winners full sweep progress` | INFO | every 25 batches and on the last range: `batch`, `budget`, `batch_copies`, `batch_identifiers`, `batch_seconds`, `copies_scanned`, `ranges_done` |
| `supply chain impact winners full sweep finished` | INFO | `contract_version`, `batches`, `sweep_seconds`, `copies_scanned`, `inserted`, `updated`, `deleted`, `unchanged`, `marks_drained` (batch fact marks plus recorded scope marks), `previous_watermark`, `watermark`, `pre_start_scope_marks_left`, `pre_start_fact_marks_left` (marks captured before `s_start` still queued: only re-marked and late-committed rows) |

## Reading them at 3 AM

- **A sweep is running.** `full_sweep_in_progress` is 1. The row
  `supply_chain_impact_winners_full_sweep` has `s_start` set, and
  `batches_done`, `copies_scanned` and the cursor columns show progress. They
  survive a roll, and the two progress gauges read them.
- **Is the sweep stuck?** Do not judge by `lock_wait{outcome="busy"}` or
  `skips_total{reason="lock_busy"}`: other replicas record those on every
  tick while one pod drives the sweep. A healthy sweep shows
  `full_sweep_batches_done` and `full_sweep_copies_scanned` rising and new
  `batch_duration_seconds` samples. A stuck sweep shows those flat while
  `full_sweep_in_progress` stays 1. Then read the driving pod's log lines:
  - a halving or floor ERROR line means slow batches (next item);
  - a WARN restart or abort line means the sweep was replaced or stopped;
  - nothing at all, with every pod recording `busy`, means another lock
    holder (for example an older binary's single-transaction full during a
    roll). `pg_locks` on the resweep advisory key names it.
- **The sweep never finishes.** Look at `starts_total{restart="true"}` and
  `aborts_total`. A rising count means something keeps replacing or
  stopping the sweep: a moved watermark during a mixed-binary roll, or a
  gate that flips.
- **Batches are slow.** A batch over 20 s halves the budget on the next
  batch, down to the 2,500-copy floor; batches between 5 s and 20 s are
  healthy and hold the budget. A rising `budget_halvings_total` means
  batches abort and retry. If batches abort at the floor, the call fails with
  the ERROR line above and the next tick retries from the cursor. Then the
  per-copy read rate is the bottleneck (#9805), not the budget.
- **Supports-ready gate closed.** Nothing is written.
  `skips_total{reason="supports_not_ready"}` rises, and a sweep that was
  running shows up once in `aborts_total{cause="supports_not_ready"}` and the
  WARN abort line. The next sweep after the gate reopens starts from the
  beginning.
- **Keyed ticks stopped.** A sweep is running (`full_sweep_in_progress` is 1),
  and every keyed tick continues it. If `reason` is `keyed_cap`, the queued
  scope marks passed the cap. When the sweep finishes, the recorded scope
  marks are gone, and keyed ticks resume. Scope marks that arrive mid-sweep,
  re-marked ones, and ones whose writer committed after the start stay queued
  after the final; the finish line counts the pre-start ones in
  `pre_start_scope_marks_left`, which should be near 0 since the start
  prefolds staging (#11836). If they pass the cap again, a follow-up
  `keyed_cap` sweep can start right after the first. Accuracy holds: the
  marks stay queued and the stamp is capped under them.
