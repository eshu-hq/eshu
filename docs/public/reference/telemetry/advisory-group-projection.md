# Advisory Group Projection

The `advisory_group_projection` reducer domain projects the supply-chain
impact canonical winners read model into the graph: one thin
`AdvisoryGroup` anchor node per advisory group (a CVE and the advisory ids
grouped with it), linked from each affected `Repository` by an existence-only
`AFFECTED_BY` edge (#10411). The Postgres winners stay authoritative; the
graph family is a cache that converges group by group.

## How a projection runs

A `supply_chain_impact` pass reports the advisory groups its committed
findings touched. After the commit and before the holder fan-out, the
handler admits one `advisory_group_projection` intent per touched group.
A failed admission fails the pass for queue retry while its owed marker
still stands, so the owed rerun re-enqueues the scope's recovery groups.

The projection handler first waits for the winners watermark to pass the
intent's repair-cycle bound (the later of enqueue and cycle start). The
winners maintainer rebuilds on a 30 second cadence, so an intent claimed
right after the touching pass committed would otherwise project the
pre-pass winners and acknowledge. While the watermark is behind, the
handler defers in the non-counting failure class
`advisory_group_winners_watermark_not_ready`, recorded as deferred, not
failed. The stale clock measures post-claim deferral from the cycle's first
deferral (#11075): pre-claim queue residency consumes nothing, so an
attempt-1 intent that waited in queue past the bound still defers
not_ready. Past 30 minutes of post-claim deferral the wait reclassifies to
the counting class `advisory_group_winners_watermark_stale` and the intent
can dead-letter: a watermark stuck that long past the first deferral means
the maintainer is down, and the
[Supply-Chain Impact Winners Resweep](supply-chain-impact-winners.md)
signals say why. During a bounded full winners resweep (#12030), the
deferral path reads the read-only `supply_chain_impact_winners_full_sweep`
singleton (zero extra SQL on fresh watermarks) and anchors the 30-minute
staleness check on `max(deferralStart, sweep.updated_at)` while a sweep is
running (or `sweep.last_full_completed_at` when a sweep completed after
`deferralStart`), so healthy multi-batch sweeps keep intents in `not_ready`
while stalled or aborted sweeps still escalate to `stale` after 30 minutes
without overwriting `first-deferred-at` or `post_claim_deferral_seconds`. Both wait classes park on the winners-watermark wait: the
row retries on the 10-minute backstop and the resweep commit reopens it
in-transaction, so a long resweep wakes its waiters instead of churning the
retry timer. The first deferral's timestamp rides the queue row's
failure details, so the clock survives re-claims; a reopen restarts it.

At a fresh watermark the handler reads the group's qualifying winners,
folds them into the desired node membership and edge set, and reconciles
the graph to exactly that state. A group with no qualifying winner
reconciles to no node at all.

## Signals

Every label is `domain`, a closed `outcome`, `failure_class`,
`hold_state`, `origin`, or `reason`, or the closed `attempt` bucket
(`1`, `2`, `3plus`); no label carries a group, CVE, advisory,
repository, or package id.

| Metric | Meaning |
| --- | --- |
| `eshu_dp_advisory_group_projection_groups_total{domain,outcome}` | Groups reconciled by outcome: `projected` (node and edges written), `deleted` (no winner qualified, node and edges retracted), `edgeless_with_winners` (winners qualified but resolved to no (repository, package) pair, so the anchor was deleted), `failed` (reconcile errored; the intent retries). |
| `eshu_dp_advisory_group_projection_edges_upserted_total{domain}` | `AFFECTED_BY` edges created. Compare with qualifying-winner volume when the graph looks thin. |
| `eshu_dp_advisory_group_projection_edges_retracted_total{domain}` | `AFFECTED_BY` edges deleted because their winner stopped qualifying (fixed, suppressed, or retracted upstream). |
| `eshu_dp_advisory_group_projection_nodes_deleted_total{domain}` | `AdvisoryGroup` nodes deleted because the group's winner set emptied. |
| `eshu_dp_advisory_group_projection_member_union_oversized_total{domain}` | Groups whose member union exceeded 32 ids. The group still projects in full; a steady rate means alias grouping is producing unusually wide groups worth checking against the allow/deny lists. |
| `eshu_dp_advisory_group_projection_enqueue_failures_total{domain}` | `supply_chain_impact` passes whose post-commit projection enqueue failed. The pass fails retryable before its owed marker clears, so the owed rerun re-enqueues the scope's recovery groups; a non-zero rate means enqueue trouble is delaying convergence. |
| `eshu_dp_advisory_group_projection_reconcile_duration_seconds{domain}` | One group's reconcile wall time (winner read plus graph write). |
| `eshu_dp_advisory_group_projection_lag_seconds{domain}` | Intent enqueue-to-completion seconds, including the watermark wait. It bounds how long the graph trails the winners read model for a touched group; a rising tail with a fresh watermark points at queue depth, not the maintainer. |
| `eshu_dp_advisory_group_projection_first_claim_lag_seconds{domain}` | Cycle start to claim seconds per wait verdict: the pre-claim half of the wait split (#11075). On retries this is the latest-claim lag — `ClaimedAt` is the row's `last_attempt_at`, overwritten on every claim — not the first claim's; the metric name is kept stable. A tail past 1800 s with zero attempt-1 stale verdicts is queue residency the deferral clock correctly ignores. |
| `eshu_dp_advisory_group_projection_post_claim_deferral_seconds{domain}` | First deferral to verdict seconds per wait verdict (#11075). Zero on a first deferral; in steady state past 1800 s the verdict flips to stale. While a bounded full winners resweep is running (#12030), the stale bound measures from `max(first_deferral, sweep.UpdatedAt)` and during post-sweep drain from `last_full_completed_at`, so `post_claim_deferral_seconds` alone no longer decides stale during an active sweep. |
| `eshu_dp_advisory_group_projection_watermark_age_seconds{domain}` | Watermark age seconds at the verdict (#11075). Age growing past 1800 s names a maintainer stall; a small age with a positive gap names slow-but-advancing. |
| `eshu_dp_advisory_group_projection_watermark_gap_seconds{domain}` | Bound-minus-watermark seconds at the verdict (#11075): the per-row E-R the watermark must close before the intent reconciles. |
| `eshu_dp_advisory_group_projection_watermark_waits_total{domain,failure_class,attempt,origin}` | Wait verdicts by class, attempt bucket, and closed advisory origin (`nvd` for CVE-class groups, `ghsa` for GHSA-class groups, `other` otherwise; #11080). Born-stale churn reads as attempt-1 stale verdicts; a healthy regime reads as not_ready only. A first evaluation whose stamped first-underlying-data time (`first_underlying_data_at` payload, the touching pass's cycle start) is already past 30 minutes reads stale at once instead of spending one not_ready cycle; rows without the stamp keep the post-claim deferral clock. |
| `eshu_dp_advisory_group_projection_watermark_deferral_marker_missing_total{domain,failure_class,reason}` | Wait verdicts whose prior verdict was a watermark wait but whose same-cycle first-deferral marker was unusable (#11089), by prior failure class and closed reason (`missing`, `unparsable`, `future_dated`). The stale clock restarted at that evaluation, so dead-maintainer detection is delayed by one fresh 30-minute window per counted verdict; a non-zero rate means deferral markers are being lost between verdicts. Genuine first deferrals, healthy markers, and prior-cycle markers (a designed reopen restart) are not counted. |
| `eshu_dp_advisory_group_projection_watermark_sweep_holds_total{domain,hold_state}` | Watermark wait verdicts evaluated under a bounded full winners resweep (#12030), by closed `hold_state` (`active_sweep` when a running sweep updated within 10 minutes, `stalled_sweep` when a running sweep's progress timestamp is zero or older than 10 minutes, `post_sweep_drain` when a completed sweep finished after the cycle's first deferral). Steady-state and aborted-sweep deferrals are not counted. Companion structured logs (`INFO` for `active_sweep`/`post_sweep_drain`, `WARN` for `stalled_sweep`) carry `full_id`, `batches_done`, `deferral_anchor`, `stale`, and (when set) `sweep_updated_at` and `last_full_completed_at`. |

The INFO log `advisory group projection completed` carries counts only
(`group_count`, `winner_row_count`, `edges_created`, `edges_deleted`,
`nodes_deleted`, `oversized_member_union_count`), scoped by `scope_id` and
`generation_id`; find one group's story through its winners rows, not the
log. A failed enqueue increments the enqueue-failures counter above and
fails the pass for queue retry. The domain runs
as a standard reducer execution, so `eshu_dp_reducer_executions_total` and
`eshu_dp_reducer_run_duration_seconds` cover its queue lifecycle.
