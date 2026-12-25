# Supply-Chain Impact Winners Resweep

The reducer keeps a read model of one winning finding per canonical key, so the
impact-findings list does not sort every finding at read time. A maintainer
rebuilds that read model in a loop under a single-owner lease, waiting 30 seconds
between resweeps. The 30 seconds is the pause, not the period: the tick is the
resweep time plus the pause. A keyed tick that leaves dirty-log rows queued
re-ticks immediately instead of waiting out the pause (#10706), so a backlog
drains as short spaced ticks. These signals say what each rebuild wrote and how
far behind it runs.

## How a resweep writes

A full resweep (stored contract missing, NULL or lower) and a keyed tick that
passes the cap recompute every winner from `supply_chain_impact_finding_supports`;
an ordinary keyed tick recomputes only the dirty-log keys (see "Keyed
resweeps"). Any resweep writes only new or changed rows,
deletes rows that are no longer winners, and stamps the read watermark: the
DB-clock tick stamp when the dirty log drained, or the horizon over queued
rows (#10706) — earliest queued capture time minus one microsecond, so every
capture at or under the watermark is applied except the documented one-tick
late-commit residual, which the next tick applies. A full resweep also
consumes what it covers (#11117): in its own transaction it reads the DB
clock, deletes the visible dirty-log and staged marks, rebuilds, and stamps
that reading capped under any still-queued mark; a later-committed mark stays
queued for the next keyed tick. An unchanged winner row is not locked,
versioned, or WAL-written. Freshness comes from the singleton watermark,
which every committed resweep stamps, so even a no-op resweep tells readers
the model is current.

Only one resweep runs at a time across reducer instances. The lease is not
renewed during a resweep, so its 60 second TTL can lapse under a long
statement and let a second instance start; that instance finds the first
one's lock, skips, and stamps nothing (comparing against an uncommitted
table could watermark over a missing winner). The next tick runs normally.
If the backend running a resweep dies, the lock goes with it.

On a winner row, `materialized_at` means the last content change. Do not use it
for freshness; read the watermark.

## Keyed resweeps

A full resweep recomputes every winner and records the winners contract
version and hash with the watermark (#11117, migration 329). Every maintainer
tick reads that row first. With no watermark row, or a stored version that is
NULL or below this binary's, the tick runs one full; every instance tries, and
the resweep lock lets exactly one commit. With an equal version the tick is
keyed, so a reducer roll with an unchanged contract runs no full. With a higher
stored version (a newer binary already committed) this binary stands down: no
full or keyed tick. Rolling back to a binary
that predates the contract, or across a contract version bump, must set both
contract columns to NULL as a runbook step, so the next binary that reads them
runs one full. A keyed tick works this way: changes that can move a winner
append the canonical keys they touched to a dirty log, in the same
transaction as the change. Two captures exist: the impact writer names its
own changes in application code (inserted, rewritten or retracted findings),
and database triggers (migration 272, plus 272a for scanner tables) cover
the rest — a move of `ingestion_scopes.active_generation_id` (projector Ack
and Fail, collector scope upsert, retirement fence, operator suppression
store), a delete of an `ingestion_scopes` row (retirement purge), and
inserts, updates and deletes on the scanner classification and association
tables. The delete trigger runs before foreign keys cascade the scope's
facts away and appends every finding identifier the scope held, so a
retirement that fences and purges a scope before the next tick still repairs
its winners. A keyed tick consumes the log and recomputes only those keys;
cost follows changed keys, not table size. An empty tick only stamps the
watermark. Consumed keys past a cap (50,000 identifiers, or half the stored
winners) start the bounded full sweep instead, and the keyed call drives it
in bounded transactions to its finish (#11119; see the
[full sweep](supply-chain-impact-winners-full-sweep.md) page). The finished
sweep is sampled under `path="full"`. Scope marks expand under a
supports-row budget; see [Keyed Scope Budget](supply-chain-impact-winners-scope-budget.md).

One keyed tick is chunk-bounded (#9805, Dec 6(ii)): it reads the DB-clock tick stamp,
admits the 5,000 dirty-log rows with the oldest capture times (ordered by
`captured_at`, then `seq`, #11075) as candidates, then admits the oldest-first
budgeted prefix of the post-expansion identifiers: at most 200 identifiers
and at most 40,000 pre-filter scanned index tuples on `probe_variant="top1"`
(#11867; 10,000 on pre-marker `fallback`; #11120 redefined the unit from heap
copies to index tuples consumed, still bounding both heap terms). The tick counts the first identifier index-only first: past 2x the budget
(80,000 TOP-1, 20,000 fallback) it admits nothing and hands off to the
[bounded full sweep](supply-chain-impact-winners-full-sweep.md) (`scanned_volume`,
#11442); otherwise it probes one identifier at a time and stops once the budget
is spent, then deletes exactly the rows it applied. Admission follows capture time, not insert order,
because the horizon is the oldest remaining capture: a converted scope
remainder keeps its old capture time on a new `seq`, and admitting by `seq`
left it behind every newer row while the watermark stood still. A tick that
stopped at either bound leaves the rest queued, stamps the horizon over them,
and counts `eshu_dp_supply_chain_impact_winners_chunked_ticks_total`, draining
backlogs as short spaced ticks with the watermark advancing on every tick. The
span and the commit log line carry `bounded`, `remaining`,
`remaining_upper_bound`, `chunk_identifiers`, `chunk_kept_rows`,
`chunk_scanned_copies`, and `chunk_truncated_by` (`identifiers`,
`scanned_copies`, `both`, or `scanned_volume`; empty on a drained tick) for the chunk the tick
probed, kept, and scanned pre-filter (#11308): the count reads the narrow temp
table persisting the supports probe (since #10880 PR-C1), attributing build cost
to cost-per-copy and keeping budget trips distinguishable from identifier-bound trips; since #11120 the lines also carry `probe_variant` (`top1` or `fallback`).
`chunk_kept_rows` is emit-only: TOP-1 counts post-eligibility rows while legacy
counts pre-eligibility rows — compare across variants only on all-eligible fan-out.

Every keyed tick transaction pins a statement-timeout guard (Dec 7):
`statement_timeout` is set to 120 s, so a runaway statement aborts with the
distinct `statement_timeout` failure class instead of holding the
single-flight lock. The guard is sized from the post-fix tick maximum and is
never the fix, and no tick lifts it: past the keyed cap the tick starts the
[bounded full sweep](supply-chain-impact-winners-full-sweep.md) instead of
rebuilding in the tick (#11119). A hot first (oldest) admitted identifier no longer
wedges the guard (#11442): when `idents[0]` alone passes 2x the scanned-copies
budget, the count-first escape hands off to the bounded full sweep
(`reason="scanned_volume"`), where an oversize single-identifier batch ranks via
TOP-1 index-only scan + winner-only point lookup once the `known_exploited` fill
marker is complete. The escape guards `idents[0]` only; a later identifier
queued behind an older under-budget one in the same tick can still run a
whole-identifier probe, gated only by the cumulative scanned check. Before the
`known_exploited` fill marker completes
(pre-marker heap fallback), a hot non-first identifier (`i > 0`) admitted after a
smaller older `idents[0]` in the same tick still probes whole. At 3 AM a climbing
watermark with `build_active_facts` at the guard plus a `statement_timeout` rate
means diagnosing the probe plan on the oldest identifier. The timeout is a store field only; there is no env knob.

No staging statement in a tick reads more of the staging queue than one
collapse budget (#11129): the collapse reads its bound from at most 50,001
seq-index entries and folds only the seq range it saw, and the residual read
counts the queue exactly up to 50,000 rows. Past that, `remaining` is the
visible seq span, an upper bound, and `remaining_upper_bound` is `true`. The
oldest capture time the stamp uses is always exact.

When the chunk applies only part of an activation's scope row, the tick turns
the unapplied rest into fact rows and deletes the scope row in the same
transaction (#11145), each converted row keeping the scope row's capture time
(merging into an already-queued fact row keeps the earlier time). The horizon
stays under that activation's scope mark until every one of its identifiers
is applied. A conversion does not wake a later-enqueued `winners_watermark`
waiter early (separate late-commit gap in the staging collapse, #11149), and
`dirty_log_oldest_age_seconds` keeps reporting the activation's real age
while it drains. The commit log line carries `remainder_rows_converted`, and
`eshu_dp_supply_chain_impact_winners_scope_remainder_converted_rows_total`
counts the rows.

Role-bound logins need grants for the application-code capture only: the
pointer, scope-delete and scanner trigger functions run as their owner
(`SECURITY DEFINER` with a pinned `search_path`), so the projector,
collector, retirement fence, suppression store and scanner publisher logins
need no privilege on the dirty log or staging table. A least-privilege
database grants the impact-writer (reducer) login `INSERT` on
`supply_chain_impact_winners_dirty_staging` plus `USAGE` on
`supply_chain_impact_winners_dirty_staging_seq`, and the winners maintainer `SELECT`/`INSERT`/`DELETE` on
the staging table plus the same sequence `USAGE`, keeping its
`SELECT`/`INSERT`/`DELETE` on `supply_chain_impact_winners_dirty_log`
(collapse merge-upsert and settle drain both write it) and needing
`SELECT`/`INSERT`/`UPDATE`/`DELETE` on
`supply_chain_impact_winners_dirty_tally`: its four drain statements keep
per-minute buckets, held for three hours, of the deleted NVD-proxy,
GHSA-proxy (#11078) and NVD scope rows, so the trip sampler (coordinator
login) reads inflow instead of survivors and needs `SELECT` on that table
and the dirty log (#10767, #11078). Each tally row is one capture minute:
`nvd_proxy_rows` the CVE-% fact marks, `ghsa_proxy_rows` the GHSA-% fact
marks, `nvd_scope_rows` the NVD scope marks deleted that minute, each
summed over `dirty_version`. The keyed tick also creates
`ON COMMIT DROP` temp tables, so the maintainer needs `TEMPORARY` on the
database (`PUBLIC` holds it by default; revoked means the tick fails with
`permission denied`). Without the writer grant the impact write fails with
`permission denied` and the reducer retries; nothing is skipped silently.

The winners path is forward-only across the staging change (#10837,
migrations 309-311): capture triggers stage every mark and only the new
maintainer tick collapses staging into the dirty log. An older binary against
the new schema writes fact captures straight to the log but its tick reads
only the dirty log, so staged trigger marks sit invisible until re-upgrade.
Never run an old
maintainer or old triggers against the new schema except transiently during
the roll; roll back by re-upgrading and letting the new tick collapse the
backlog, not by downgrading the binary alone.

## Enrichment freshness

A KEV listing or EPSS rescore does not edit winner rows directly. The
enrichment scope's next impact pass re-derives its own copies from the new
vintage, the changed CVE re-triggers every other scope holding a copy (the
holder fan-out, counted by `eshu_dp_supply_chain_impact_fanout_total` with
`cause="epss"` or `cause="kev"`), and the next resweep tick reflects the
converged copies. Until that drain finishes, the winner can still be an
older copy whose stale vintage outscores the fresh one. The freshness bound
is queue latency plus one holder pass per holder scope plus one resweep
tick; `eshu_dp_supply_chain_impact_winners_dirty_log_oldest_age_seconds`
and the watermark age show how much of that bound is currently used. An
unchanged KEV or EPSS collection creates no generation at all (the
collector content-digest skip), so a flat `cause="epss"`/`"kev"` rate means
no enrichment changed, not that re-triggers stopped.

## Retraction freshness

A source record rejected or withdrawn is re-derived per holder scope: each scope
that holds an active copy of the finding rewrites its own copy as
`advisory_retracted` on its next pass. Winner selection ranks by
`priority_score` before anything else and does not look at the suppression
state, so until a stale holder copy re-derives, the default findings view can
return that stale active copy instead of the retracted one. The bound is the
holder fan-out (a changed or retracted write reopens every holder scope, the
operator suppression scope included, at most 256 per claim with the owed
remainder carried to the next claim), then one holder pass, then one resweep
tick. The bound holds only while every holder's item is reopenable and the originating pass finishes its fan-out. A dead-lettered holder, or a dead-lettered pass that still owes a fan-out, pins its copies until it is reopened. Queue latency is part of the bound. One residual is open: a running holder that a fan-out flags and that then dead-letters loses the flagged change, because the dead-letter transition clears the flag, until another change reaches it (#11159). A second residual is open: a genuine pass flagged while running that then fails in a non-counting class retries at attempt 1 with the origin stamp, so it runs as a CVE-scoped one hop and hides the genuine pass (#11173). Only the fan-out and the holder's own next pass re-derive a stale holder copy. A
holder the fan-out does not reach keeps its stale copy until that pass: a
dead-lettered holder item at the active generation is reopened as a full pass
unless its failure class is unsafe to replay (#11147; read
`eshu_dp_supply_chain_impact_active_dead_letters` and its `_owing_fanout`
subset for what is still pinned), a holder past the 256 cap
waits for a later claim, and a suppression that names no CVE, advisory or group
id gives the fan-out nothing to look up (counted by
`eshu_dp_supply_chain_impact_suppression_no_identity_scope_total`). The winner
ordering deliberately does not prefer a retracted copy: that would let a stale
retracted copy hide a restored, real vulnerability. Read
`eshu_dp_supply_chain_impact_stale_copy_repairs_total{transition}` for how often
a pass flips a copy across the retraction boundary, as `active_to_retracted` (a
retraction reached the copy) or `retracted_to_active` (a restored record
returned it). Each point is one retraction-state flip the pass wrote, and the
scope that first derives the retraction counts its own flip, so the counter does
not isolate what the fan-out repaired and says nothing about how many copies are
still stale. That remaining count is not measured today. For a directional estimate of how many stale copies remain over a window, aggregate both counters (they carry different label sets, so a bare subtraction matches nothing) and floor at zero: `clamp_min(sum(increase(eshu_dp_supply_chain_impact_fanout_total{outcome=~"reopened|deferred",cause="advisory"}[24h])) - sum(increase(eshu_dp_supply_chain_impact_stale_copy_repairs_total{transition="active_to_retracted"}[24h])), 0)`. It is a heuristic, not a measurement, and there is no gauge for it, because counting the copies directly would add an unmeasured read to a hot path for a window that is already bounded, and a holder deferred then reopened inside the window shows under both outcomes. "Active" there means
any state other than `advisory_retracted`. Read the counter beside
`eshu_dp_supply_chain_impact_fanout_total` and the watermark age to tell a
working fan-out from a stalled one: with a rejected record in flight, a flat
counter means no pass has flipped a copy yet, not that the holders converged.

Before the fan-out slices its holder list to the 256 cap, one set read drops the
holders whose supply-chain impact item is already `pending` or `retrying` with a
next pass that covers the change: a full pass, or a scoped one whose stamp
already names every changed id (#10972).
`eshu_dp_supply_chain_impact_fanout_total{outcome="prefiltered_pending"}`
counts them. A queued holder stamped for another change is kept, and the reopen
merges the change into its stamp without moving its place in the queue,
counted as `outcome="stamp_widened"`. The merged change is per-holder (#11974): a holder the
chunked row read returned carries only its returning chunks, covering its held ids, while
continuation/in-flight holders and the prefilter use the full change; passes report the rest as `fanout_stamp_narrowed`. A succeeded holder whose watermark
postdates the origin reports `outcome="shadow_would_skip"` while still going
pending (#11613 PR1 counts the would-skip for PR2). A failing prefilter read counts
`read_error` or `read_timeout` with `site="holder_prefilter"`, and the pass
retries; every read is timed under
`eshu_dp_supply_chain_impact_fanout_read_duration_seconds{kind="holder_prefilter"}`.
A rising `prefiltered_pending` with `deferred` falling is the prefilter working,
and `stamp_widened` should fall as stamps converge; a rising `deferred` with
`prefiltered_pending` flat means the holders are not queued and the cap is
doing real work.

A manifest or lockfile change converges the same way (#9874): the git
generation's marker pass reopens every scope holding advisory evidence for a
changed package, counted under `cause="manifest_dependency"`. A marker item
whose generation has not activated yet is deferred by the reducer runtime
before the handler runs, under the shared non-counting failure class
`generation_activation_not_ready` (see
`eshu_dp_reducer_retry_surge_total{failure_class}`); it retries until the
generation activates or is superseded. Two marker results matter at 3 AM, both
log fields on the reducer success line rather than metrics:
`sub_signal_manifest_trigger_prior_base_missing=1` means a delta in the diffed
chain had an unreadable base, so a removal its base alone held was invisible
to the package-keyed diff, and `sub_signal_manifest_trigger_baseline_degraded=1` means the chain was
over its 32-generation cap (the current generation counted) or its baseline was pruned, so every current pin fanned
out and removals in that window were missed by the diff. Either case, or a
skipped pruned intermediate (`sub_signal_manifest_trigger_chain_pruned=1`),
makes the pass reopen every scope holding an active finding for the
generation's repository (#10059), counted on
`sub_signal_manifest_trigger_repository_holders`, so the stale finding is
re-derived without waiting for the package's advisory scope to rerun.

An advisory group merge or split converges the same way (#10408): the
committing pass re-keys its findings under the new grouping, the touched
groups reopen every scope holding a copy through the widened holder lookup,
and the next resweep tick reflects the converged copies. Until that drain
finishes, a holder can still serve the pre-merge copy. The freshness bound
is the same — queue latency plus one holder pass per holder scope plus one
resweep tick — and the wave is separable on
`eshu_dp_supply_chain_impact_rekey_total{outcome}` (`merge`, `split`,
`member_only`, `retire_only`; only a genuine identity change counts — a pass
that re-derives identical groups counts nothing unless it dropped
suppression coverage, which reports `split`, so the steady state is
silence). A `split` rate with a rising
`eshu_dp_supply_chain_impact_suppression_orphaned_by_split_total` means a
split dropped suppression coverage the operator must re-issue; a `merge`
rate with only
`eshu_dp_supply_chain_impact_suppression_carried_via_member_total`
converges on its own. Per-pass magnitudes ride the reducer success line as
`sub_signal_rekey_groups_touched`, `sub_signal_rekey_findings_rekeyed`,
and `sub_signal_rekey_rows_tombstoned`.

## Signals

| Signal | Type | Labels | What it tells you |
| --- | --- | --- | --- |
| `eshu_dp_supply_chain_impact_winners_resweep_duration_seconds` | histogram | `path` | Wall time of one committed resweep statement. `path` is `full` (a full run for a missing, NULL or lower stored contract, or a keyed tick the cap sent to the bounded full sweep, sampled when the sweep finishes) or `keyed`. The full recompute is O(findings); a keyed tick follows the changed keys. A failed or skipped resweep records no sample. |
| `eshu_dp_supply_chain_impact_winners_tick_phase_duration_seconds` | histogram | `phase` | Wall time of each phase of one keyed tick (#9975), so a slow `keyed` duration reads as a slow read or a slow write. `phase` is `claim` (transaction begin and the resweep try-lock), `collapse` (folding the staging queue into the dirty log with one key-ordered GROUP BY merge-upsert per kind plus the seq-bounded delete, #10837), `consume` (reading the DB-clock tick stamp, then admitting the oldest dirty-log window into the consumed temp table), `build_idents` (the identifier set, its `ANALYZE` and the cap check), `build_active_facts` (the identifier chunk, the keyed active-facts temp table built from the supports probe since #10880 PR-C1, plus the operator facts and its `ANALYZE`), `apply` (deleting exactly the admitted rows the chunk applied with their per-source tally, plus the winner select and row writes), `sweep_start` (an over-cap tick starting the bounded full sweep in its own transaction, #11119; the retired `full_rebuild` phase was the in-tick rebuild it replaces), `stamp` (the watermark stamp of a tick that consumed nothing) and `commit`. A tick records one sample per phase it ran, so a quiet tick records `claim`, `collapse`, `consume`, `stamp` and `commit`, and a tick that lost the lock records only `claim`. A phase whose statement failed still records the time it spent, which `resweep_duration_seconds` does not. Buckets are the resweep buckets (0.05 to 300 s), so a phase under 50 ms reads as the first bucket. |
| `eshu_dp_supply_chain_impact_winners_keys_per_sweep` | histogram | none | Canonical keys one keyed tick recomputed. A value near the cap is the warning before a tick starts the bounded full sweep. |
| `eshu_dp_supply_chain_impact_winners_identifiers_consumed_total` | counter | none | Dirty-log rows keyed ticks consumed. |
| `eshu_dp_supply_chain_impact_winners_chunked_ticks_total` | counter | none | Keyed ticks that stopped at the identifier chunk bound with dirty rows still queued, so committed their chunk while stamping the horizon over the rows left queued (#10706). A rising counter with a falling dirty-log depth is a backlog draining in bounded ticks; a rising counter with a flat or climbing depth means arrivals outpace the bound. |
| `eshu_dp_supply_chain_impact_winners_capture_rows_total` | counter | `source` | Staged rows appended, by capture source: `fact_upsert`, `fact_retract`, `activation`, `operator`, or `scanner` (#10837: every capture owner stages one row per mark into the shared queue; the tick collapse folds them into the dirty log). The impact writer counts `fact_upsert` and `fact_retract` from the capturing statements' row counts, but only after its transaction commits: a rolled-back attempt, or a commit that fails, adds nothing, so those two sources match the log rows that exist, apart from a commit whose outcome is unknown (a connection lost after the server applied it), which leaves its rows uncounted. Database triggers write `activation`, `operator` and `scanner` rows and cannot emit a metric, so the maintainer counts those when a keyed tick or a full resweep (run when the stored contract is missing, NULL or lower) consumes them. A source that goes flat while its writes continue is a capture path that stopped. The scope-delete trigger writes its rows as `activation` (or `operator` for the suppression scope), the same sources as a pointer move, so a stopped delete capture does not show as a flat source: the `fact` rows it writes are the only difference. |
| `eshu_dp_supply_chain_impact_stale_copy_repairs_total` | counter | `transition` | Retraction-state flips a pass wrote against its stored baseline (#10765): `active_to_retracted` or `retracted_to_active`. The scope that first derives the retraction counts its own flip too, so a point is not necessarily a copy the holder fan-out repaired, and the counter does not say how many stale copies are still waiting: that number is not measured. Counted once per rewrite, after the writer commit. Quiet when no record is being rejected or restored. |
| `eshu_dp_supply_chain_impact_winners_dirty_log_depth` | gauge | none | Rows waiting in the dirty log at the last tick this instance sampled, plus the staged rows (the gauge unions both queues). |
| `eshu_dp_supply_chain_impact_winners_dirty_log_oldest_age_seconds` | gauge | none | Age of the oldest waiting row across both queues, 0 when both are empty. It bounds how far a winner can lag the facts. |
| `eshu_dp_supply_chain_impact_winners_staging_depth` | gauge | none | Rows waiting in the staging queue at the last tick this instance sampled. A depth that keeps climbing means captures outpace the per-tick collapse. |
| `eshu_dp_supply_chain_impact_winners_staging_oldest_age_seconds` | gauge | none | Age of the oldest staged row at the last tick this instance sampled, 0 when the queue is empty. It bounds how long a capture can sit before the collapse folds it in. |
| `eshu_dp_supply_chain_impact_winners_staging_depth_upper_bound` | gauge | none | 1 when the last `staging_depth` sample, and the `dirty_log_depth` that includes it, is an upper bound: past one collapse budget (50,000 staged rows) the sample reports the visible seq span instead of counting the whole queue (#11129). 0 when the depth is exact. The age gauges are exact either way. |
| `eshu_dp_supply_chain_impact_winners_staging_collapsed_rows_total` | counter | none | Staged rows one keyed tick collapsed into the dirty log: the seq-bounded delete count, so one collapsed group counts every mark it combined. |
| `eshu_dp_supply_chain_impact_winners_scope_remainder_converted_rows_total` | counter | none | Dirty-log fact rows a keyed tick wrote (inserted, or merged into a queued row) when it converted the unapplied remainder of a partly applied scope row (#11145). The rows keep the scope row's capture time, so while any is queued the watermark stays under that activation's scope mark. Recorded before the tick commits, so it includes a tick that later rolls back. |
| `eshu_dp_supply_chain_impact_winners_settle_skipped_rows_total` | counter | `reason` | Admitted dirty-log rows the applied drain left queued, per keyed tick (#9975 drain discriminator). `reason` is `admitted_not_in_chunk` (the chunk did not apply them: the bounded-tick remainder) or `in_chunk_version_mismatch` (the chunk applied them but their `dirty_version` moved after admission, so the version recheck kept them). A dominant `admitted_not_in_chunk` share with a flat watermark means the chunk bound holds the drain; a rising `in_chunk_version_mismatch` with a rising converted rate names convert self-bump as the suppressor. Zero when a tick drains its window. |
| `eshu_dp_supply_chain_impact_winners_write_conflicts_total` | counter | `site`, `failure_class` | Writer and tick statements the database aborted with a deadlock (`40P01`) or a serialization failure (`40001`) (#10851). `site` is `writer_capture` (the capture statement), `writer_commit` (the writer transaction commit) or `tick` (any keyed-tick phase, including the collapse, the settle and the tick commit); `failure_class` is `deadlock` or `serialization_failure`. The counter classifies the victim only: nothing retries, the transaction rolls back and the queue re-drives it. Steady state is zero; a rising rate names the contending site. |
| `eshu_dp_supply_chain_impact_winners_rows_total` | counter | `action` | Rows a committed resweep handled. `action` is `inserted`, `updated`, `deleted` or `unchanged`. Only the first three write a row version. |
| `eshu_dp_supply_chain_impact_winners_resweep_skipped_total` | counter | none | Resweeps that found another in flight, or a bounded full sweep start or step that found the supports-ready gate closed, so wrote and stamped nothing. A resweep can only overlap another after outlasting the lease TTL, so a rate without a matching `full_sweep_skips_total{reason="supports_not_ready"}` rate means statements run past 60 seconds. |
| `eshu_dp_supply_chain_impact_winners_watermark_age_seconds` | gauge | none | Seconds since the read watermark was stamped, computed at scrape time from the last watermark the instance saw. Every instance reports it, whether or not it holds the lease. It rises between resweeps, drops on each commit, and keeps climbing through a stall. It has no value until the instance first sees a watermark. |
| `supply_chain_impact.winners_resweep` | span | none | One resweep. Attributes `path`, `keys`, `inserted`, `updated`, `deleted`, `unchanged`, or `skipped` (`shard_id` and `shard_count` on sharded `K=16` ticks). Keyed ticks (`K=1` and `K=16`) add one `supply_chain_impact.winners_tick_phase` event per executed phase with `phase`, `duration_seconds`, `outcome` (`ok` or `error`), and closed `error_class` (`deadlock`, `serialization_failure`, or `statement_timeout`) when classified (#9975; see [Telemetry Traces](traces.md)). A failed resweep records the error on the span. |
| `eshu_dp_supply_chain_impact_winners_resweep_in_flight_age_seconds` | gauge | `path` | Seconds the resweep in flight on this instance has run, by `full` and `keyed`; 0 when none is in flight (#11117). |
| `eshu_dp_supply_chain_impact_winners_last_commit_timestamp_seconds` | gauge | `path` | Unix time of the last resweep this instance committed, by path. It is the commit time, not the watermark value the resweep stamped. No value until the path first commits. |
| `eshu_dp_supply_chain_impact_winners_contract_version` | gauge | `kind` | The stored contract version (`stored`, 0 when none is recorded) and this binary's (`binary`), from the last contract read. |
| `eshu_dp_supply_chain_impact_winners_full_resweeps_total` | counter | `reason` | Fulls this instance committed, by start reason. A bounded full sweep (#11119) is counted once, by the instance whose tick commits its final stamp, under the reason recorded when the sweep started, even when another route finishes it (a tick that did not claim the lease, or was skipped or found current, adds nothing, #11177): `no_watermark` (no resweep had committed), `contract_version` (stored version NULL or lower), `keyed_cap` (a keyed tick past the cap started the bounded full sweep), `scanned_volume` (a keyed tick whose first identifier alone passed twice the scanned-copies budget started the sweep, #11442), `supports_ready` (the supports table became ready after the last committed resweep, #10880 PR-C1). The bounded full's batch, lock-wait, start and finish signals are on [Bounded Full Winners Sweep](supply-chain-impact-winners-full-sweep.md). |
| `eshu_dp_supply_chain_impact_winners_stand_downs_total` | counter | none | Ticks this instance stood down because the stored contract is newer than its binary, at the tick's decision read or, for a keyed tick or a `supports_ready` full, at the re-read under the resweep lock. Any rate means mixed binaries. |
| `eshu_dp_supply_chain_impact_winners_supports_not_ready_total` | counter | `path` | Maintainer ticks refused because the supports table the maintainer's inputs read is not ready (the backfill marker incomplete, a marker for a higher contract version, or the old-writer fence set), by path `full` or `keyed` (#10880 PR-C1). A refused tick claims no lease, writes nothing and leaves the watermark alone. A count that keeps rising after a roll means the supports backfill has not completed; the first ready tick after such a period runs one full (`full_resweeps_total{reason="supports_ready"}`). |
| `supply chain impact winners maintainer waiting` | warn log | none | Logged once when the maintainer starts waiting for the supports table (the refused ticks above); a matching info log marks the resume. |
| `supply chain impact winners maintainer standing down` | warn log | none | Logged once when an instance starts standing down, with `stored_version` and `binary_version`; a matching info log marks the resume. |
| `supply chain impact winners full resweep recorded the contract` | info log | none | This instance claimed the lease and committed a full that recorded this binary's contract, with `reason` and the stored and binary versions it replaced. A tick that did not claim the lease, was skipped behind another instance or found the contract already current logs nothing (#11177). To see that the contract is in place, read the winners watermark row (`contract_version` set) or the `supply chain impact winners resweep committed` line with `path: full`. |
| `supply chain impact winners resweep committed` | info log | none | The same four counts plus `path`, `identifiers`, `keys`, `duration_seconds` and `previous_watermark_age_seconds` (`-1` for the first resweep). |
| `supply chain impact winners dirty log stats read failed` | warn log | none | The read behind the two dirty-log gauges failed; they keep the last sample. |
| `supply chain impact winners resweep skipped: another resweep is in flight or the supports gate is closed` | info log | none | The skip the counter counts. |
| `supply chain impact winners resweep failed` | error log | none | The wrapped cause: lease claim, statement, commit, or lease release. |
| `supply chain impact winners watermark read failed` | warn log | none | The read behind the age gauge failed. The gauge keeps aging the last watermark it saw. |

No label carries a canonical key, scope, repository, or CVE.

## Reading them at 3 AM

- Start with the watermark age, as `min()` across instances, because an instance
  sees another's commit only on its next tick. The API reports the read stale
  once it passes 120 seconds. Stamped before the statement runs, the age peaks at
  about twice the resweep time plus 30 seconds just before a commit. A value that keeps
  climbing past that means no instance is completing resweeps: check
  `rate(eshu_dp_supply_chain_impact_winners_resweep_duration_seconds_count[5m])`
  at zero, the failure log line, and the `supply_chain_impact_winners` lease.
- Then read `rows_total{action="unchanged"}` against the other three. On a
  quiet system `updated`, `inserted` and `deleted` stay near zero and
  `unchanged` equals the winner count. A sustained high `updated` rate means
  findings really are changing; check the findings counters before blaming the
  maintainer.
- Then read the resweep duration by `path`. A keyed tick follows the number of
  changed keys. Scale anchors do not compare across corpora (#9805 synthetic:
  0.36 s keyed, 5.6 s full; #9774 QA baseline: ~40 s per statement, nearly
  all read). What carries over is the gap: `full` is expected long
  (reads every finding); `keyed` near full-resweep time is an incident. Look
  for a plan change and `keys_per_sweep` near the cap, not the cadence.
- When a keyed tick is slow, split it by phase with
  `eshu_dp_supply_chain_impact_winners_tick_phase_duration_seconds{phase}` and
  the `supply_chain_impact.winners_tick_phase` events on
  `supply_chain_impact.winners_resweep` (`phase`, `duration_seconds`, `outcome`,
  and classified `error_class`). `build_idents`/`build_active_facts` is the read
  side (the supports probe since #10880 PR-C1): check buffer reads and CPU
  throttling; `apply`/`commit` is the write side; `collapse` is the staging
  drain; `consume` points at the dirty-log delete; `sweep_start` means over the
  cap; rising `claim` means a slow begin or try-lock round trip. The
  `build_active_facts` cost model is one index descent plus kept facts' heap
  rows per dirty identifier (~13 in benchmark runs), so slowness at ordinary
  counts means a lost index or grown kept set. Peak-watermark verdicts read the
  window max of
  per-instant `min()` across instances, never one instance's max.
- Then read the dirty log. `dirty_log_depth` should return to near zero after
  each keyed tick, and `dirty_log_oldest_age_seconds` bounds how far a winner
  can lag its facts. Every tick admits the oldest captures first, so while
  ticks run, `dirty_log_oldest_age_seconds` and `watermark_age_seconds` should
  fall or hold, not climb one second per second. If either keeps climbing, no
  instance is running keyed ticks: check the failure log line, the `supply_chain_impact_winners` lease, and
  the grants listed above (a missing maintainer grant fails the tick with
  `permission denied` and logs it). When the log is empty but work is pending,
  read `staging_depth`: captures stage there first, and a climbing staging
  depth with a flat log means the per-tick collapse budget is smaller than the
  capture rate. While `staging_depth_upper_bound` is 1 the depth is the seq
  span of the queue, not a count: read its trend, not its exact value.
- If the `collapse` and `stamp` phase times rise while `staging_depth` stays
  flat, suspect a held snapshot. The collapse and residual reads start at the
  oldest index entry, and a transaction older than the deleted rows keeps their
  index entries from being cleaned, so each read walks them. Find the holder
  with `SELECT pid, backend_xmin, xact_start, state, left(query, 80) FROM
  pg_stat_activity WHERE backend_xmin IS NOT NULL ORDER BY age(backend_xmin)
  DESC;`. At 2.5M deleted rows behind a held snapshot each of the three walks
  measured about 0.5 s; they return to tens of milliseconds once the snapshot
  ends and vacuum runs.
- `supports_not_ready_total` rising means the maintainer is waiting for the
  supports backfill and writing nothing; read it with the supports backfill
  gauges. After the table becomes ready expect one `full_resweeps_total` sample with
  `reason="supports_ready"`, then keyed ticks.
- `full_resweeps_total` says why each full ran. `no_watermark` and
  `contract_version` should appear once per contract change, not once per roll;
  after a roll with an unchanged contract, expect no increase and a keyed
  `last_commit_timestamp_seconds` within the lease TTL plus two intervals. A
  `contract_version` full on every roll means the stored version is being reset
  (a rollback runbook step, or a binary below the stored version writing it).
  A non-zero `stand_downs_total` means an older binary runs beside a newer one;
  `contract_version{kind}` shows both versions.
- `resweep_in_flight_age_seconds{path="full"}` climbing toward the usual full
  duration is a full in progress. A keyed in-flight age past a few minutes is not
  a stuck tick: a `keyed_cap` sweep is driven inside one keyed maintainer
  call, so `resweep_in_flight_age_seconds{path="keyed"}` climbs for hours on a
  healthy sweep. To tell a stuck sweep from a slow one, use the stuck-sweep
  test on the [full sweep](supply-chain-impact-winners-full-sweep.md) page:
  `batches_done` and `copies_scanned` rising with new `batch_duration` samples
  is healthy, flat while `in_progress` is 1 is stuck.
- A `full_resweeps_total{reason="keyed_cap"}` sample means a keyed tick passed
  the cap and started the bounded full sweep, which has now finished (see the
  [full sweep](supply-chain-impact-winners-full-sweep.md) page). Check what
  wrote that many changes at once (for example a mass re-ingest or a
  retirement purge).
- A rising `eshu_dp_supply_chain_impact_winners_chunked_ticks_total` with a
  falling `dirty_log_depth` is a backlog draining in bounded ticks: healthy. A
  rising chunked-ticks counter with a flat or climbing depth means arrivals
  outpace the 200-identifier bound; look for what writes so many changes (and for
  rewrites that change nothing) before touching the bound, and do not chase a
  faster tick. A bounded tick stamps the horizon over the
  rows it leaves queued (#10706), so the watermark age stays bounded by the
  tick cadence while the drain runs; if the watermark age keeps climbing while
  the depth falls, ticks are not committing (check the failure log line and the
  `supply_chain_impact_winners` lease) — that climb is a stall, not the drain.
- A rising `scope_remainder_converted_rows_total` with a flat watermark and a
  `dirty_log_oldest_age_seconds` that keeps growing means a large activation is
  draining over bounded ticks. The watermark is held at that activation's scope
  mark on purpose (#11145): advisory waits enqueued after the activation stay
  parked until its winners are applied. If `dirty_log_depth` falls tick by tick,
  this is the drain, not a stall.
- A dominant `settle_skipped_rows_total{reason="admitted_not_in_chunk"}` share means the
  chunk bound holds the drain (#9975): each tick applies only its chunk. A rising
  `{reason="in_chunk_version_mismatch"}` with a rising converted rate means the tick's
  own convert bumps rows it then fails to delete; the per-tick log fields carry the same split.
- A nonzero skip rate means statements run past the lease TTL. Skips are safe,
  but they are the signal that headroom is gone.
- To confirm write volume, compare `pg_stat_user_tables` for
  `supply_chain_impact_canonical_winners` against the counter: `n_tup_upd`
  follows `updated`, `n_tup_ins` follows `inserted`, and `n_tup_del` follows
  `deleted`, none of them the winner count.
