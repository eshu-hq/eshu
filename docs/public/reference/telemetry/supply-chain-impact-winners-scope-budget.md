# Keyed Scope Budget

A scope mark in the winners dirty log names a `(scope_id, generation_id)`
pair whose place in the active set changed. Every finding of that pair can
have moved a winner, including the findings of a superseded generation: a
stored winner's `source_count` counts every active copy, so a copy leaving
with its generation still changes the winner.

Previously, a keyed tick expanded every scope pair in its 5,000-row window
in one statement. On a large multi-million-row benchmark store, a window of
2,110 scope marks read about 3.0 million supports rows, and that statement ran
past the 120 s guard on every tick.

## How a keyed tick expands scope marks

- It lists the window's scope pairs oldest first, by `captured_at` and `seq`.
- It expands one pair per statement from the plain identifier columns of
  `supply_chain_impact_finding_supports` (`package_id`, `repository_id`,
  `subject_digest`, `cve_id`, `advisory_id`). The payload is not read, so the
  statement reads no TOAST.
- It stops admitting new pairs once the expanded pairs hold 50,000 supports
  rows (`ChunkMaxScopeRows`, no environment variable). The first pair is
  always expanded, and a pair is never split, so one tick reads at most the
  budget plus its largest pair.
- It removes the pairs it did not expand from its admitted window before it
  builds the identifier set. Their dirty-log rows stay queued with the same
  `seq` and `dirty_version`, the watermark stays under them, and the tick
  reports `bounded`. The maintainer re-ticks at once.
- The keyed cap (50,000 identifiers, or half the stored winners) is checked
  on what was expanded. Past it, the tick starts the bounded full sweep.

## Signals

| Signal | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `eshu_dp_supply_chain_impact_winners_scope_pairs_total` | counter | `outcome` | Scope pairs a keyed tick admitted. `expanded`: it read supports rows. `empty`: it held none. `deferred`: it stayed queued because the budget was spent. Recorded when the expansion runs, so it includes a tick that later rolls back. Under `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS=16`, only shard 0 increments this counter so K-way scope fan-out preserves 1x logical scope-pair conservation; a scope whose supports rows hash solely to shards `1..15` (such as a single-finding scope) holds zero rows on shard 0 and increments `outcome="empty"` while the owning shard(s) still expand the rows and increment `scope_rows_expanded_total`. Read `eshu_dp_supply_chain_impact_winners_shard_scope_pairs_deferred_total` for deferrals across all shards `0..K-1`. |
| `eshu_dp_supply_chain_impact_winners_shard_scope_pairs_deferred_total` | counter | none | Scope pairs deferred by the per-tick supports-row budget across every shard (`0..K-1`) under sharded execution (`ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS=16`, #11964). Recorded when the expansion runs, so it includes a tick that later rolls back. Unlike `scope_pairs_total{outcome="deferred"}`, this counter stays visible when a non-zero shard defers while shard 0 does not. |
| `eshu_dp_supply_chain_impact_winners_scope_rows_expanded_total` | counter | none | Supports rows the expanded pairs held: the read the budget bounds. Every shard records its own expanded rows, so the total stays conserved across `0..K-1`. |
| `eshu_dp_supply_chain_impact_winners_dirty_log_scope_marks` | gauge | none | Scope marks queued in the dirty log at the last tick this process sampled. Staged marks not yet collapsed are not counted. |

The `supply_chain_impact.winners_resweep` span and the `supply chain impact
winners resweep committed` log line carry `scope_pairs_expanded` (empty
pairs included), `scope_pairs_deferred` and `scope_rows_expanded` (plus
`shard_id` and `shard_count` when `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS > 1`).

## Reading them at 3 AM

- **The scope backlog drains.** `scope_pairs_total{outcome="deferred"}` (and,
  under `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS=16`,
  `shard_scope_pairs_deferred_total`) rises while `dirty_log_scope_marks` falls
  and the watermark age falls.
- **Off-shard-0 deferrals under sharding.** If `shard_scope_pairs_deferred_total`
  rises while `scope_pairs_total{outcome="deferred"}` stays flat or lower, one
  or more shards in `1..15` are hitting the supports-row budget while shard 0
  is not (for example, skewed hot keys on a non-zero shard). Filter the
  `supply chain impact winners resweep committed` log line for
  `scope_pairs_deferred > 0` and read `shard_id` and `scope_rows_expanded` to
  find the deferring shard.
- **High `outcome="empty"` alongside rising `scope_rows_expanded_total` under
  sharding.** Expected under `ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS=16`:
  because `scope_pairs_total` samples shard 0 only, any scope whose supports
  rows hash solely to shards `1..15` (roughly 15/16 of single-finding scopes)
  reports `outcome="empty"` on shard 0 even though its owning shard expanded
  the rows and incremented `scope_rows_expanded_total`.
- **The scope backlog does not drain.** Read `dirty_log_scope_marks` three
  times, ten minutes apart. If it does not fall while ticks commit, arrivals
  outpace the budget, or a tick fails before it commits: look for
  `write_conflicts_total{site="tick",failure_class="statement_timeout"}` and
  the `build_idents` phase of `tick_phase_duration_seconds`.
- **One tick is slow in `build_idents`.** One pair is large. The first pair
  is always expanded whole, so a single generation with more supports rows
  than one statement reads in 120 s still stops the tick. The
  `scope_rows_expanded` log field names the size.
