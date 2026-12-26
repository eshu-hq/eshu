<!-- docs-catalog
title: Timed Graph Rebuild on QA
description: The Kubernetes procedure for timing a full graph rebuild from facts on the QA environment, with the QA reference points it is measured against.
type: operate
audience: operator
entrypoint: false
landing: false
-->

# Timed graph rebuild on QA

This page times the procedure in
[Rebuild the graph from facts](../../public/operate/graph-rebuild-from-facts.md) on a real
deployment. The Compose fixture corpus proves the mechanism runs (341 s for 67
scopes); it says nothing about what a rebuild costs at QA size. That number is
the recovery time the graph's sizing and its recovery objective rest on
(#10883).

**Status: procedure ready, timed run not yet executed.** The reference points
below are measured. The wall-clock rebuild at QA size is pending a drill window
with the entry criteria below. Do not quote a QA rebuild time until that run
lands.

## Entry criteria

All must hold, else NO-GO:

1. The winners contract on QA matches the pinned binary, and the pin is
   frozen. The authority is `contract_version` in
   `supply_chain_impact_winners_materialization`: it must equal the pinned
   binary's `SupplyChainImpactWinnersContractVersion` (defined in
   `go/internal/storage/postgres/supply_chain_impact_winners_contract.go`;
   read it from the commit the QA image was built from, and do not copy a
   number into a booking). No winners full resweep may be in flight. The image
   pin stays frozen from the moment the full records the contract until the
   drill ends. Any pin that bumps the contract re-arms a full resweep and makes
   the drill NO-GO again. The log line `supply chain impact winners full
   resweep recorded the contract` only corroborates the table: the instance
   that stored the full logs it, no other instance does, and logs rotate (see
   [supply-chain impact winners telemetry](../../public/reference/telemetry/supply-chain-impact-supports.md#supply-chain-impact-winners-resweep)).
   Until the contract is recorded, the first full resweep is still a multi-hour
   reducer rewrite (about 6,400 s, measured on QA on 2026-11-21 under an
   earlier pin). A full records its contract in the transaction that commits
   it, so a restart before the commit discards the work. A rebuild timed during
   a full would mix two workloads and measure the wrong graph. A #10880 slice
   gates the drill only through this criterion: a slice that does not bump the
   contract does not gate it, and one that does re-arms it.
2. No sibling lane holds the QA stack (check the epic #10860 drive claims and
   the [QA drill window](qa-drill-window.md) calendar).
3. The window is booked under the QA drill window with a named drill owner.
4. Pre-wipe evidence from the next section is captured fresh in the window.
   Numbers from an earlier day are stale.
5. Pre-existing queue is dispositioned. Snapshot `fact_work_items GROUP BY
   status` before the window. Replay every pre-existing `dead_letter` pair
   first, before the window, with `POST /api/v0/admin/replay` (it takes
   `work_item_ids`, `scope_id`, `stage`, or `failure_class`, plus a `reason`
   and an `idempotency_key`; it has no `domain` selector). To replay one
   domain, list its rows with `POST /api/v0/admin/dead-letters/query`
   (`domain` filter, plus `limit` of 1 to 500 and `timeout_ms` of 1 to
   30000, both required or the route answers 400) and pass the returned ids
   as `work_item_ids`. The replay route replays at most `limit` rows and
   `limit` defaults to 100 when unset, so set
   `limit` explicitly and repeat the call, each time with a fresh
   `idempotency_key`, until the census count for the pair is zero. A pair
   with a failure class in the unsafe-replay set (`input_invalid`,
   `unsafe_payload`, and the manual-review triage classes) is refused or
   skipped unless `force` is set. List those rows separately: a skipped row is
   not a replay re-failure. Each needs an explicit `force` decision after the
   cause is addressed, or a named accept with owner sign-off and a linked
   cause. Only a pair that dead-letters again after the replay may be
   named-accepted on the re-failure path, with owner sign-off and a linked
   cause for each pair. Never silently delete a row. A sign-off given on a census older
   than the window is void: take the census again at booking. At booking, read
   the deployment environment on the reducer and confirm the poison-liveness
   auto-retry switch (see
   [Service Runtimes](../../public/deployment/service-runtimes.md)) is unset or false.
   If it is true, set it false before the window. That sweep re-drives old
   dead letters, and one that fails again counts in the cohort below. The timed
   stop below is defined on the rebuild cohort, not on the raw queue totals.
6. A restorable copy of the graph exists and has been proven to load, per
   [Restorable copy and abort path](#restorable-copy-and-abort-path). The
   graph volume's storage class deletes the disk with its claim, and this
   environment has no VolumeSnapshot support, so the wipe is otherwise
   one-way. The owner has also confirmed, at booking, what an abort does
   with the queue: the default in that section (a full `recover-generations`
   after the restore) or a different ruling.
7. The queue can reach terminal. The timed stop needs both queues terminal,
   and a producer that keeps adding work, or a reducer that does not drain,
   makes that stop unreachable. Before booking:
   - Every fact producer is frozen for the whole window, from the pre-dump
     stop to a passing run or a finished restore. Freeze producers, not the
     ingester process: the ingester also hosts the in-process projector
     (`buildIngesterProjectorService` runs under the same `compositeRunner` as
     its collector), and the projector queue drains only while it runs. Resolve
     the producer list live, the same discovery-gated way execution step 1
     resolves the graph writers. Each collector runtime and the workflow
     coordinator go to zero, webhook intake stops queueing triggers (drain or
     clear any trigger queued before `t_freeze`: with the handoff on and
     scheduled sync off, the ingester still claims those), and the
     ingester's own collection is switched off with
     `ESHU_REPO_SCHEDULED_SYNC_ENABLED=false` (startup refuses that setting
     unless `ESHU_WEBHOOK_TRIGGER_HANDOFF_ENABLED=true`; see the
     [ingester README](https://github.com/eshu-hq/eshu/blob/main/go/cmd/ingester/README.md)).
     Read the workloads, not this list. Prove inflow is zero: from the freeze
     time `t_freeze`, `SELECT count(*) FROM fact_work_items WHERE stage =
     'projector' AND created_at >= :'t_freeze'` stays at zero until the
     `recover-generations` submit, and `eshu_dp_queue_depth` for the projector
     queue receives no new work.
   - With inflow frozen as above (freeze the producers for this 60-minute
     test too, not only from the pre-dump stop), the reducer queue shows
     `pending` plus `retrying` falling for 60 minutes, and its oldest age ends
     the 60 minutes below where it started (a stuck queue's age grows one
     second per second). Falling counts are the primary signal: one item in
     retry backoff can hold the oldest age up while the rest drains, so read a
     rising age with falling counts as a prompt to look at that item, not as
     an automatic NO-GO. No sweep is in flight. Read `eshu_dp_queue_depth` and
     `eshu_dp_queue_oldest_age_seconds`. A queue that does not drain with no
     inflow cannot reach the stop, so the drill stays NO-GO.

## QA reference points (2026-11-21, pre-rebuild)

Measured read-only against the QA `eshu` namespace. Re-capture every row in
the drill window before the wipe.

| Signal | Value | How |
| --- | --- | --- |
| Graph nodes | 1,295,209 | `MATCH (n) RETURN count(n)` via `cypher-shell` on the Neo4j pod |
| Graph relationships | 3,062,391 | `MATCH ()-[r]->() RETURN count(r)` |
| Graph store (`/data`) | 7.4 GiB | `du -sh /data` on the Neo4j pod |
| Largest store files | strings 2.9G, schema (indexes) 1.1G, propertystore 641M, relstore 128M, arrays 65M, nodestore 19M | `du -sh /data/databases/neo4j/*` |
| Neo4j edition | Community 2026.08.1 (no clustering, no online backup) | `CALL dbms.components()` |
| Neo4j pod usage | 7m CPU / ~39 GiB RSS | `kubectl top pod` |
| Neo4j pod reserved | 32 CPU / 224 GiB (request = limit) | deployment spec |
| Neo4j heap / page cache | 31g / 160g | QA overlay in the GitOps repo |
| Graph PVC | 500 GiB, ~1.5% used | `kubectl get pvc eshu-neo4j-data` |
| Postgres scopes | 12,363 rows in `ingestion_scopes` | read replica |
| Postgres facts | 92,918,239 rows in `fact_records` | read replica |
| Rebuild queue depth | pending 7,784; retrying 3,966; claimed 21; running 3; dead_letter 2,924; succeeded 247,924; superseded 9,734 | `GROUP BY status` on `fact_work_items` |

Current standing-backlog latencies and peaks are in the Sizing section of
[Graph Backend Operations](../../public/reference/graph-backend-operations.md#sizing-neo4j-qa-measured).

## The clock

From the [Performance SLO contract](../../public/reference/local-performance-envelope.md#scale-lab-slo-contract-runtimenoregression):
start when `POST /api/v0/admin/recover-generations` with `all_scopes: true`
returns, stop when both queues are terminal — nothing in `fact_work_items`
outside `succeeded`/`superseded`, and no `shared_projection_intents` row with
`completed_at IS NULL`. Wipe and schema reapply sit outside the measurement.

The stop is defined on the rebuild cohort: compare against the pre-wipe
snapshot from entry criterion 5. At stop there must be zero new
`failed`/`dead_letter` rows in the cohort. Any new cohort dead letter during
the drain is a failed run, not a timing result, and the run aborts (see
[Abort and restore](#restorable-copy-and-abort-path)). No owner decision
happens mid-run: sign-off for classes that dead-letter without a rebuild is
given before the window under criterion 5.

The cohort is every row that matches this predicate. `:'t_submit'` is the
database clock, read with `SELECT clock_timestamp()` just before you submit
`recover-generations` (a minute earlier is also safe: the workers are stopped
until the submit, so nothing can dead-letter in between). Do not use the
operator's own clock.

Record that value, then run the poll with the value passed in as a psql
variable. `psql -c` does not interpolate `:'t_submit'`, and a `\gset` value
does not survive separate `kubectl exec` calls, so a `-c` poll would error and
count as an abort. Save the query below as a local poll.sql scratch file (not a repository file) and run:

```bash
psql -v t_submit='<recorded clock_timestamp>' -f poll.sql
```

```sql
SELECT domain, failure_class, count(*)
FROM fact_work_items
WHERE status IN ('failed', 'dead_letter')
  AND updated_at >= :'t_submit'
  AND (domain, COALESCE(failure_class, '')) NOT IN
      (('example_domain', 'example_failure_class'))  -- placeholder pair
GROUP BY 1, 2;
```

The `NOT IN` list is the pre-window sign-off, one `('domain', 'class')` row
per pair. The row shown is a placeholder: replace it with your own signed-off
list. With no signed-off pairs, delete the whole `AND (domain, ...) NOT IN
...` line: an empty `NOT IN ()` is a syntax error in Postgres.

A row the rebuild never touched keeps its old `updated_at`, so the
pre-existing dead letters from criterion 5 stay outside. A pair that
dead-letters on QA with no rebuild running is excluded only if criterion 5
named it, after the replay, as a `(domain, failure_class)` pair with a linked
cause. Every other pair counts.

An excluded pair is not unwatched. Give each one a row budget before the
window: its measured arrival rate over the 24 hours before booking times the
window length in hours, rounded up. Do not add the pair's residue count: the
poll only matches rows with `updated_at >= t_submit`, so untouched residue
never matches, and adding it would hide a real arrival burst of that size. Poll
the excluded pairs with the same `t_submit`, in a second statement in
the same local poll.sql file:

```sql
SELECT domain, COALESCE(failure_class, '') AS failure_class, count(*)
FROM fact_work_items
WHERE status IN ('failed', 'dead_letter')
  AND updated_at >= :'t_submit'
  AND (domain, COALESCE(failure_class, '')) IN
      (('example_domain', 'example_failure_class'))  -- the same placeholder pair
GROUP BY 1, 2;
```

Replace the placeholder with the same signed-off list. With no signed-off
pairs, delete this whole second statement from the local poll.sql file: an empty `IN ()` is
a syntax error too, and a poll that errors is an abort. Arrivals above a
pair's budget abort the run. The budget assumes the 24-hour historical arrival
rate holds during the window. A full re-projection may produce arrivals faster
per scope than that history, so the abort is conservative: a breach is a
signal to look at the pair, and the owner may rule on it, but the run does not
count as passed until then.

`advisory_group_winners_watermark_stale` is not eligible for exclusion. The
code defines it as the signal that the winners maintainer is down
(`go/internal/reducer/advisory/group/handler.go`, the doc comment on
`WinnersWatermarkStaleFailureClass`). It must show zero arrivals for the 24
hours before booking, and any arrival during the run is an abort. On
2026-11-22 the `advisory_group_projection` / `advisory_group_winners_watermark_stale`
class grew by 695 rows in one day; that is a maintainer fault to fix before
booking, not a rate to sign off.

Poll both statements every minute during the drain. One row from the first
statement is an abort, a budget breach from the second is an abort, and so is
a poll that errors: an error is not a pass.

## Kubernetes execution shape

The Compose procedure applies with these substitutions. Resolve every
discovery-gated step live; workload names below are examples from the 2026-11-21
stack, not pins.

1. Discover every graph writer live: list workloads whose environment carries
   `NEO4J_URI` or `ESHU_GRAPH_BACKEND`, and scale each writer (ingester,
   projector, resolution engine, and any other workload that writes canonical
   graph rows) to zero. Keep the API and read-only MCP up by name: the API
   carries the same variables but serves the read path and the submit step
   below, so it must not match this predicate. Anything that writes canonical
   graph rows must be stopped, or the rebuild races it. Recheck here that the
   reducer's poison-liveness auto-retry switch is still unset or false (entry
   criterion 5). Also freeze every fact producer (entry criterion 7) and
   keep it frozen until the run passes or the restore finishes: collectors and
   the workflow coordinator at zero, webhook intake stopped, and the ingester's
   scheduled sync off. The ingester is both a producer and the host of the
   in-process projector, so it is a graph writer here (scale it to zero in this
   step) but it does not stay at zero: step 5 starts it again with collection
   off.
2. Take and prove the offline graph copy first (copy steps 1 to 5 in
   [Restorable copy and abort path](#restorable-copy-and-abort-path); entry
   criterion 6). Then scale the Neo4j workload to zero (a Deployment or
   StatefulSet, per the kind in the chart manifest; it is already at zero
   after the copy), delete and recreate only the `eshu-neo4j-data` PVC from
   the chart manifest, scale back to one, and wait for Bolt to answer. Never
   delete `eshu-neo4j-dump`.
3. Force schema reapply through whichever workload runs migrations in this
   environment, per the schema step in
   [Rebuild the graph from facts](../../public/operate/graph-rebuild-from-facts.md). Confirm it
   took effect before continuing: read the migration workload's logs for
   `bootstrap.graph.(applied|force_reapply)` and require `graph schema
   applied`. `graph schema already applied` means the force-reapply variable
   did not reach the container — leaving it out is a silent failure that
   writes every node with no indexes and no constraints, appearing to work
   while slow and unenforced. Unset the variable afterwards: on a graph that
   survived, re-running `CREATE CONSTRAINT` costs minutes per constraint.
4. Scale the API back up if it was stopped and wait for `/health` to answer
   before submitting — the submit below POSTs to the API while projection
   workers stay stopped, which is what makes the recovery lease fence
   deterministic. Submit `recover-generations` with `all_scopes: true`, a
   fresh `idempotency_key`, and an admin token. Record `enqueued`,
   `skipped_scopes`, and the five dedup counters from the response. The clock
   starts here.
5. Scale the graph writers back up, including the ingester so its projector
   drains the projector queue, with its collection still off (scheduled sync
   disabled, entry criterion 7). The other fact producers (collectors, the
   coordinator, webhook intake) stay frozen. Watch both queues drain. Sample
   `kubectl top pod -n eshu <neo4j-pod> --containers` for the Neo4j pod every
   minute for the peak-memory row, and scrape the
   `eshu_dp_neo4j_query_duration_seconds` histograms at start and end for the
   latency rows. `kubectl top` needs metrics-server (`metrics.k8s.io`) in the
   cluster; a missing server or an error is not a pass, it means no sample was
   taken. `<neo4j-pod>` is resolved live at execution (workload discovery, as
   in [Kubernetes execution shape](#kubernetes-execution-shape)) and the
   resolved name is recorded in the evidence; no label selector is pinned here
   because the chart labels live outside this repo. The reported peak is the
   maximum of the 1-minute point samples over the drain window, with each
   sample timestamped; it is a lower bound, since spikes shorter than a minute
   can fall between samples. The peak source of record is the QA Prometheus
   fallback, not the `kubectl top` samples: `max_over_time(
   container_memory_working_set_bytes{container="neo4j"}[W])` for memory and
   `max_over_time(rate(container_cpu_usage_seconds_total{container="neo4j"}
   [5m])[W:5m])` for CPU with `W` set to the drain window, per
   [Graph Backend Operations](../../public/reference/graph-backend-operations.md#sizing-neo4j-qa-measured).
   Those queries use 30-second samples, and the 5-minute CPU rate averages out
   bursts shorter than five minutes.
6. Verify: zeroed queues, then the pre/post identity comparison and at least
   one real query, per the Compose procedure.

## Restorable copy and abort path

The Neo4j edition here has no online backup, the storage class
(`gp3-fast`) deletes the disk when its claim is deleted, and the cluster has
no VolumeSnapshot resource type. Execution step 2 therefore destroys the only
copy of the graph. Take an offline dump to a new claim before it, prove the
dump loads, and keep it until the run passes. Do the copy steps in the window
with every graph writer at zero (execution step 1) and before the wipe
(execution step 2). The commands come from `neo4j-admin database dump --help`
and `database load --help` on the `neo4j:2026.08.1-community` image that QA
runs; the dump and load runs themselves are NOT_CHECKED until the drill
executes them.

**Copy steps**

1. **Record the pre-dump counts.** With Neo4j still up and writers at zero,
   run `cypher-shell` for node count, relationship count, per-label counts for
   the ten largest labels, and the output of `SHOW INDEXES` and `SHOW
   CONSTRAINTS` (name and state). These are the identity targets for the
   verification load and for the restore.
2. **Create the dump claim `eshu-neo4j-dump`.** Use the same storage class,
   50 GiB (the store is about 7.4 GiB, the reference table above),
   `ReadWriteOnce`. Create it outside the chart and Argo CD: no
   `app.kubernetes.io/instance` label and no Argo tracking annotation, so no
   sync prunes it. The class deletes the disk with the claim, so the wipe
   deletes only `eshu-neo4j-data`. The claim binds on first use.
3. **Stop Neo4j.** Scale the Neo4j workload to zero and wait for the pod to
   exit. A database mounted by a running server cannot be dumped.
4. **Dump in a one-shot pod.** Run a pod from the same image and digest as the
   live Neo4j container, with the same `securityContext` (user and group
   7474, `fsGroup` 7474, read-only root filesystem, no added capabilities).
   Mount `eshu-neo4j-data` at `/data` and `eshu-neo4j-dump` at `/dump`. The data
   volume is zonal, so schedule the pod in the volume's zone. The vendor docs
   say the dump target must not be world-readable or world-executable, and a
   fresh volume root usually is. So dump into a subdirectory created with mode
   0750, and use that same path in every command below and in the restore:

   ```bash
   mkdir -m 0750 /dump/graph
   neo4j-admin database dump neo4j --to-path=/dump/graph --verbose
   neo4j-admin database load neo4j --from-path=/dump/graph --info
   sha256sum /dump/graph/neo4j.dump
   ```

   Record the file size, the `--info` output (file count, byte count, format),
   and the digest. The dump covers the `neo4j` database only. It carries no
   users or roles (vendor docs). NOT_CHECKED: whether 2026.08.1 refuses or only
   warns on a looser target mode.
5. **Prove it loads.** Create a second new claim, `eshu-neo4j-verify` (30
   GiB). Run a scratch pod from the same image, with the same user, group and
   `securityContext` as copy step 4 (`/dump/graph` is mode 0750 with group
   7474, so another identity cannot read it), with `eshu-neo4j-verify` at
   `/data` and `eshu-neo4j-dump` at `/dump` (read-only). Load, then start
   Neo4j in that pod with `NEO4J_AUTH=none`, a 4 GiB heap, a 16 GiB page cache,
   and no Service, so only a `kubectl exec` can reach it:

   ```bash
   neo4j-admin database load neo4j --from-path=/dump/graph --overwrite-destination=true
   ```

   If `SHOW DATABASES` on the scratch server lists no `neo4j`, run `CREATE
   DATABASE neo4j` on the `system` database and record that the step was
   needed; NOT_CHECKED whether Community needs it after a load into a fresh
   claim. The verification passes only when every number from copy step 1
   matches and every index and constraint is `ONLINE`. Delete the scratch pod
   and the `eshu-neo4j-verify` claim afterwards.
   **If verification fails**, do not wipe. Scale Neo4j back to one against the
   untouched `eshu-neo4j-data`, scale the writers back to their previous
   counts, delete the scratch resources, keep `eshu-neo4j-dump` for diagnosis,
   stop the window, and post the mismatching numbers. A dump that was never
   loaded is not a backup.
6. **Optional second copy.** Before deleting `eshu-neo4j-data`, set the bound
   PersistentVolume's `persistentVolumeReclaimPolicy` to `Retain`, so the disk
   outlives its claim. This costs one idle 500 GiB volume, which someone must
   delete by hand after the run. Re-attaching a retained volume is NOT_CHECKED
   and is a fallback, not the restore path.

Time budget. The drill has not measured either number. Plan 45 minutes for
copy steps 1 to 5 (claim binding, scheduling, dump, load, counts) and 30
minutes for a restore, and replace both with the measured values after the
first run. The volume is provisioned for 16,000 IOPS and 1,000 MB/s, so the
dump and the load are not expected to be the long pole. The 24-hour cap runs
from the wipe (execution step 2) to a finished restore or a passing run. The
copy steps come before the wipe and do not count against it.

**Abort and restore.** Abort at the 24-hour cap, or at once when the cohort
predicate in [The clock](#the-clock) returns a row. Then restore:

1. Scale every graph writer to zero with the same predicate as execution step
   1, and Neo4j to zero.
2. Re-run `sha256sum /dump/graph/neo4j.dump` in a pod with `eshu-neo4j-dump` at
   `/dump` and require the digest recorded in copy step 4. Then, in a pod with
   `eshu-neo4j-data` at `/data` and `eshu-neo4j-dump` at `/dump` (read-only),
   run the same user, group and `securityContext` as the live container:

   ```bash
   neo4j-admin database load neo4j --from-path=/dump/graph --overwrite-destination=true
   ```

3. Scale Neo4j to one and wait for Bolt to answer. Do not force a schema
   reapply: the dump carries the schema, and the load restores it with its
   indexes and constraints. Read `SHOW INDEXES` and `SHOW CONSTRAINTS`
   instead. The `system` database on the claim, with its users and roles, was
   not touched by the rebuild.
4. Compare every number from copy step 1. Leave the writers at zero for now.
5. Unless the owner ruled otherwise under entry criterion 6, submit the
   `recover-generations` call described in the paragraph after this list now,
   with the writers still at zero and the API up. Then scale the writers back up (the
   ingester with its collection still off; the other producers stay frozen).
6. Keep `eshu-neo4j-dump` until the owner confirms the graph. Then delete it
   (50 GiB, and the class deletes the disk with the claim). Do the same on a
   passing run once the evidence is recorded.

**What an abort does with the queue (default).** Nothing re-enqueues a
`succeeded` row after a restore. Every succeeded-to-pending path in the code
runs on a Postgres-side event or an explicit admin call, and the restore is an
offline `neo4j-admin database load` that changes no Postgres row. The rebuild
marks `fact_work_items` rows `succeeded` for a graph that the restore discards,
and an item that was pending before the wipe is one of them. Accepting the
restored graph as is would lose that work. So after the restore
(restore step 5, before any writer starts), submit
`POST /api/v0/admin/recover-generations` with `all_scopes: true` and no wipe,
with an admin token, a `reason`, and a fresh `idempotency_key`. The request
takes `all_scopes` or a `scope_ids` list, never both (the handler returns 400).
The full recovery is valid without a wipe because inflow was frozen (entry
criterion 7): the restored graph holds nothing that Postgres cannot account
for, and `MERGE` makes the re-projection idempotent. Recovery will not race a
reducer that holds a live lease, and the writers were hard-stopped mid-drain,
so a lease can still be live. Two separate bounds apply. First, the
transaction waits up to five minutes for live leases on the affected
generations to drain or expire (`DefaultRefinalizeDrainTimeout`); past that it
aborts with an in-flight reducers error (see
[If the rebuild is interrupted](../../public/operate/graph-rebuild-from-facts.md#if-the-rebuild-is-interrupted)).
Second, it waits up to 30 seconds to take the reducer claim fence
(`DefaultRefinalizeClaimFenceRetryBudget`); past that the API answers 409
`blocked/claim_fence_busy`. If the submit is refused for either reason, keep
the writers at zero and retry with a fresh `idempotency_key`. A narrower replay by
`scope_ids` needs the owner's ruling before the window, recorded under entry
criterion 6. The dump's `--info` output and the count comparison still prove
the restore matches the pre-wipe stop. This second full drain is outside the
24-hour cap and the 30-minute restore budget: both end at the finished
restore, and the drain after an abort is not a timed result. Time it only to
size the next attempt.

## Evidence template

Record the run where the SLO number lives
([Performance SLO contract](../../public/reference/local-performance-envelope.md#scale-lab-slo-contract-runtimenoregression)):

- `graph_rebuild_seconds`, corpus (scopes, `fact_records`), backend image,
  machine class, `enqueued` / `skipped_scopes`, peak Neo4j RSS and CPU during
  the drain, read/write latency histograms over the drain window, and the
  post-rebuild identity comparison.
- Whether the time is acceptable against the #10862 target (ten times one
  organization: about 94,000 scopes and 840 million facts). No recovery time
  objective is committed anywhere; the run sizes the objective, it does not
  pass or fail one. If the number rules out rebuild-as-recovery at the 10x
  target, say what changes (reserved capacity, seeded standby, or the deferred
  replication items named in the rebuild page).

## Related pages

- [Rebuild the graph from facts](../../public/operate/graph-rebuild-from-facts.md) — the procedure.
- [Graph Backend Operations](../../public/reference/graph-backend-operations.md#sizing-neo4j-qa-measured) —
  the sizing guidance these numbers feed.
- [QA drill window](qa-drill-window.md) — booking and roles.
