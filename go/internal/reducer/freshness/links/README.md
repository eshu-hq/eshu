# changed_since_link reducer domain

## Purpose

This package runs the dark `changed_since_link` domain of #7127 PR-3a. It keeps
the changed-since ledger (migration 136) current: every generation activation
becomes a link, meaning the set of keys that changed since the scope's
previously linked generation. The read path that serves `get_changed_since`
from the ledger lands in PR-3c. Until then nothing reads these tables.

## Runtime

`cmd/reducer` builds a `Runner` only when
`ESHU_CHANGED_SINCE_LINK_ENABLED=true` (default `false`) and starts it as a
side runner next to generation retention. With the switch off, the runner is
nil and the domain issues no SQL. When `Runner.Gate` is wired (the shared
maintgate in `cmd/reducer`, #12922), each cycle first acquires the gate
under `loop="changed_since_link"`; a paused cycle journals and links
nothing and waits the poll interval. A nil gate means ungated.

Each cycle does the following:

1. It journals activations. `JournalStore.Journal` backfills retained chains
   for scopes that have no journal rows (bounded by
   `ESHU_CHANGED_SINCE_LINK_BACKFILL_SCOPES_PER_CYCLE`). It then adds a
   `sweeper` row with an unknown prior for every active generation that has
   none. The pass is exclusive across replicas through a try-only advisory
   lock. A projector Ack holds the same key shared while it journals its own
   activation (#7127 PR-3b), so a pass also skips while an Ack runs. A
   skipped pass journals nothing; the cycle still links what is journaled
   and the next cycle tries again. The chance that one try misses is the Ack
   duty cycle, and the pass starves only while Ack windows cover all time;
   see "Ack writer" in the ledger store's README.
2. On a low-frequency safety cadence (`DefaultOrphanSafetyInterval`, 15 minutes;
   non-disablable), it runs an orphan safety sweep for any race-window deleted
   scope whose cursor was held (`SKIP LOCKED`) when migration `400`'s
   `AFTER DELETE ON ingestion_scopes` trigger fired or inserted under a
   pre-commit snapshot. Steady-state cycles issue zero orphan-scan queries.
3. It links the backlog. Up to `ESHU_CHANGED_SINCE_LINK_WORKERS` scopes run at
   once, and each scope drains up to 16 activations per cycle. A retry or a
   failure stops that scope until the next cycle.
4. It samples the gauges.

Full links (root and incremental) also need one of
`ESHU_CHANGED_SINCE_LINK_SLOTS` database-wide advisory slots (default 2).
Each full link runs at `work_mem` 256MB under
`ESHU_CHANGED_SINCE_LINK_STATEMENT_TIMEOUT` (default 120s). The poll
interval is `ESHU_CHANGED_SINCE_LINK_POLL_INTERVAL` (default 5s).

## Outcomes

| Outcome | Meaning | Cursor |
| --- | --- | --- |
| `linked` | A root or incremental link committed, or a rebase: the state's generation was pruned, so the state moved to the activating generation by the same diff and a `root` link was recorded, with one `prior_pruned` chain break counted (arbiter ruling arb-7127-3d, C2). | Advanced to the linked generation; attempt fields and the poison marker clear. |
| `break` | A delta generation, a pruned generation, or a delta whose prior is unknown. The overlay link is not shipped, so every delta activation is a break (`delta_without_root`, `prior_mismatch`, `overlay_unproven`, `pruned_before_link`). | Advanced; the state is kept. |
| non-counting miss | `cursor_locked`, `generation_locked` (retention holds the activating generation or the link's prior), `generation_lock_timeout` (a generation lock waited 250 ms and gave up, SQLSTATE 55P03; arbiter ruling arb-7127-3e-wait), `slot_busy`. The runner moves on to the next candidate. A journal pass that times out the same way rolls back, counts on the same retries counter with a WARN log carrying the SQLSTATE, and the cycle stops until the next poll. | Unchanged; nothing written. |
| `failed` | A counting failure: `statement_timeout`, `connection_lost`, `sql_error`, `internal`. Recorded with backoff min(30 min, 30 s × 2^(n-1)). | Unchanged; `attempt_count` +1, `next_attempt_at` set. |
| `canceled` | The reducer shut down while the link ran or while its failure was being recorded (the runner's own context ended). Logged at INFO, with the failure class when one was observed; no ERROR. A failure or poisoning already recorded on the cursor keeps its ERROR. The link's own transaction deadline or statement timeout is not this: it is `failed`. | Unchanged; nothing recorded; the next cycle retries. |
| `poisoned` | The `ESHU_CHANGED_SINCE_LINK_MAX_ATTEMPTS`-th counting failure (default 5): a `link_poisoned` break. | Advanced past the activation; state kept; marker set until the next full link. |

A poisoned link does not appear in `list_dead_letter_work_items` or the
status surface; the cursor row is the durable record (#7127 ruling 8.10,
known gap).

## Telemetry

- `eshu_dp_changed_since_links_total{link_kind, outcome}`
- `eshu_dp_changed_since_link_retries_total{reason}` (non-counting misses:
  `cursor_locked`, `generation_locked`, `generation_lock_timeout`,
  `slot_busy`, and `journal_busy` for a journal pass that skipped because an
  Ack or another replica's pass held the journal key)
- `eshu_dp_changed_since_link_failures_total{failure_class}`
- `eshu_dp_changed_since_chain_breaks_total{reason}` (`prior_pruned` is a
  rebase: it comes with a `root` link, not instead of one)
- `eshu_dp_changed_since_link_duration_seconds{link_kind}`
- `eshu_dp_changed_since_link_delta_rows{link_kind}`
- `eshu_dp_changed_since_link_keys{link_kind}`
- `eshu_dp_changed_since_link_backlog`
- `eshu_dp_changed_since_link_lag_seconds`
- `eshu_dp_changed_since_state_bytes`
- `eshu_dp_changed_since_state_rows`
- `eshu_dp_changed_since_deltas_bytes`, `eshu_dp_changed_since_deltas_rows`
  (the link-delta table, which generation retention bounds; see the ledger
  store's README)
- `eshu_dp_changed_since_ledger_orphans{kind}` (`link`, `activation`,
  `bucket_group`): the orphan probe, sampled at most once a minute because it
  scans the link, activation and bucket-count tables (about 100 ms at 25,000
  links). Every ledger writer fences the generations it names, so it stays at
  zero; deleted scopes are cleaned up atomically by migration `400`'s
  `AFTER DELETE ON ingestion_scopes` trigger, so a deleted scope shows only
  briefly when its cursor was locked during delete or inserted under a
  pre-commit snapshot, until the 15-minute orphan safety sweep reaps it.
- `eshu_dp_changed_since_link_retrying_scopes`, `eshu_dp_changed_since_link_poisoned_scopes` (computed in SQL, fleet-wide)
- One ERROR `changed-since link poisoned` log per poisoning, with scope,
  generation, sequence, failure class and attempts.
- The span `reducer.changed_since_link` covers each link and carries the
  scope, generation, prior, sequence, kind, break reason and, for a rebase,
  `changed_since.rebased_from_generation_id`.
- One `changed-since link` log line is written per committed link; a rebase
  carries `break_reason=prior_pruned` and `rebased_from_generation_id`. Next to
  `duration_seconds` it carries `phase_ensure_cursor_seconds`,
  `phase_begin_seconds`, `phase_locks_seconds`, `phase_statement_seconds`,
  `phase_advance_seconds` and `phase_commit_seconds` (#9275), which sum to at
  most `duration_seconds`: a slow link names its phase (a long commit is WAL
  flush latency, a long statement is the SQL or its buffers, a long begin or
  locks is the connection or a lock wait). They are log fields only; there is
  no per-phase metric.
- `changed-since ledger orphan probe failed` (ERROR) when the probe read
  fails.
- `changed-since journal pass gave way on a generation lock; nothing
  journaled, retried next cycle` (WARN, with `reason` and `sqlstate`).
- `changed-since journal pass skipped: ...` (INFO, with
  `journal_skipped=true`, `reason=journal_busy`, `skipped_cycles` and
  `skipped_seconds`) when a skip streak starts and at most once a minute
  while it lasts; `changed-since journal pass resumed after skips` (INFO,
  with the same two counts) when a pass runs again.
- One `changed-since link cycle completed` log line is written per non-idle
  cycle; it carries `journal_skipped`.

No metric label carries a scope or generation identifier.

At 3 AM, read the signals this way:
- A rising backlog and lag mean the writer is behind.
- `retries_total{reason="slot_busy"}` means the full-link slots are
  saturated.
- `reason="generation_lock_timeout"` means a link or a journal pass waited 250 ms for a generation row and
  gave up. Nothing was written and no attempt was counted. A few per day need no action. A steady rate
  means a transaction holds generation rows for a long time: look in `pg_stat_activity` for
  `wait_event_type = 'Lock'` on the link's lock statement and at `pg_blocking_pids` of that backend. The
  usual holder is a generation retention batch; the other is a migration holding a table lock. The backlog
  and lag gauges show whether links are falling behind.
- `reason="journal_busy"` means a journal pass skipped. A few are normal:
  Acks and other replicas hold the key for short windows. A rate equal to
  the cycle rate on every replica, or a skip log line whose
  `skipped_seconds` keeps growing with no resume line, means the pass is
  starved (Acks hold the key all the time, for example in a bootstrap
  burst). Acks still journal their own activations then, but the backfill
  and the sweeper wait, and the backlog and lag gauges do not count the
  scopes that wait for them.
- `retrying_scopes` above zero means links are failing now;
  `poisoned_scopes` above zero means those scopes skipped an activation and
  answer from the fallback until their next full generation.
- `chain_breaks_total` says why a scope's state stopped following its active
  generation. `reason="prior_pruned"` is the exception: the state did follow
  (a rebase), but the link from the pruned generation is not recorded.
- `ledger_orphans` may remain above zero for up to
  `DefaultOrphanSafetyInterval` (`15m`) when a deleted scope's cursor was
  skipped by migration `400` while held by an in-flight writer or inserted
  under a pre-commit snapshot; only a value surviving beyond
  `DefaultOrphanSafetyInterval` indicates a writer or reaper defect (arbiter
  ruling arb-7127-3d, C4), not load.
