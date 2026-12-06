# Generation Retention Search Index Pre-Delete

Before each generation-retention pass opens its prune transaction, it deletes
the candidates' `eshu_search_index_terms` and `eshu_search_index_documents`
rows in committed batches (#7427). The prune then admits only generations the
pre-delete drained and whose per-generation advisory lock it takes; since
migration 191 no terms statement runs under the scope lock at all. The
pass-level retention series, the `predelete_search_index` and
`sweep_search_index` phases, and the `search_index_undrained` and
`advisory_lock_busy` skip reasons stay in
[Reducer And Storage Metrics](metrics-reducer-storage.md).

| Metric | Type | Meaning |
|---|---|---|
| `eshu_dp_generation_retention_search_index_batches` | histogram | Search index pre-delete batch transactions (20,000 rows at most each) one pass committed before its prune transaction (#7427); a busy, ineligible or yielded attempt rolls back and is not counted. Two batches drain an empty generation; the default 2,000,000-row cap is about 100 full batches, and the same policy cap bounds one orphan sweep. Rows deleted land on `eshu_dp_generation_retention_rows_pruned_total{table="eshu_search_index_terms"|"eshu_search_index_documents"}`. The orphan sweep's rows are not counted here: see `eshu_dp_search_index_orphan_generations` and `eshu_dp_search_index_orphan_rows_swept_total` in [metrics](metrics.md). |

## Superseded sweep (flagged, #8231)

Superseded generations stay retained while the fact-history hold keeps their
facts, but nothing reads their search index rows: every reader joins the
scope's active generation. The superseded sweep reclaims those rows —
`eshu_search_index_terms`, `eshu_search_index_documents`, and each swept
generation's single `eshu_search_index_stats` row — in committed batches of
at most 20,000 rows, oldest generation first, without changing the
fact-history hold. Exact historical diff, provenance, pinned work, and
in-flight work stay as they are.

**Flag.** `ESHU_GENERATION_RETENTION_SEARCH_INDEX_SUPERSEDED_SWEEP_ENABLED`
(bool, default `false`). With the switch off the sweep issues no SQL. The
runner runs it after the orphan sweep, at most once per poll interval, still
outside any retention transaction and holding no retention row lock.

> Enablement is HELD until the gate-(b) evidence lands: do not set this flag
> until primary dead-tuple/bloat measurements for the terms and documents
> families are attached to #8231. Build, flag, metric, log, and runbook ship
> first; no default-on, no production run before that evidence.

**Safety.** Every batch re-checks in its own snapshot that the generation row
still exists, is terminal superseded, is not the scope's live active
generation, and has no claimed, running, or retrying work — the same
fail-closed outcomes as the generation freshness check (a NULL active
pointer or a missing generation row deletes nothing). A generation pruned
between the listing and a batch leaves orphan rows for the unchanged orphan
census and sweep.

**Metric.** `eshu_dp_search_index_superseded_rows_swept_total{table}`
(counter; `table` is `eshu_search_index_terms`, `eshu_search_index_documents`,
or `eshu_search_index_stats`). Listing and sweep wall time land on the
`census_search_index_superseded` and `sweep_search_index_superseded` phases
of `eshu_dp_generation_retention_phase_duration_seconds`; sweep failures on
`eshu_dp_generation_retention_failures_total{reason="search_index_superseded_sweep"}`
without failing the retention pass.

**Logs.** One `generation retention search index superseded batch committed`
line per committed batch (`scope_id`, `generation_id`, `table`,
`batch_rows_deleted`), plus one `generation retention search index
superseded generation swept` completion line per generation and one
`generation retention search index superseded sweep completed` summary per
run (`candidates`, `rows_swept`, `batches`, `unswept_generations`).

**Rollback.** The sweep deletes derived rows only; facts are never touched.
To stop: unset the flag and roll the reducer — committed batches stay
deleted, later passes simply list nothing new. To restore a swept
generation's index (never eager): facts stay held, so the index can be rebuilt
by a future backfill projection for that generation; no automated restore
path exists today. The index writer upserts are idempotent, so a rebuild
converges without
touching any other generation. There is no eager rebuild after a sweep.

## Per-partition size census (#10874)

After each due orphan sweep, still outside any retention transaction, the
runner takes one catalog-only size pass over the 64 `eshu_search_index_terms`
leaves (`pg_class`/`pg_inherits` only: no heap scan, no `count(*)`, no row
lock) and records it on three gauges — `eshu_dp_search_index_partition_bytes`
(by `partition` `p00`-`p63`, `component` `heap`/`index`/`total`),
`eshu_dp_search_index_partition_estimated_rows` (by `partition`), and
`eshu_dp_search_index_partition_bytes_per_row` (by `partition`, `component` `total`-only) —
plus the `census_search_index_partition_sizes` phase on
`eshu_dp_generation_retention_phase_duration_seconds`. A failed census lands on
`eshu_dp_generation_retention_failures_total{reason="search_index_partition_size_census"}`
without failing the pass; the gauges keep their last census. A leaf that trips
a suspect threshold logs one `generation retention search index partition size
suspect` WARN line per pass (`partition`, `leaf`, `suspect`, byte and row
counts, `bytes_per_row`); scope and generation identifiers never reach metric
labels.

A suspect verdict is a detector, not a reclaim figure: estimated rows come
from `n_live_tup` (else `reltuples`), which read 6x off exact on p29. The
initial WARN threshold is 4 GiB total with 8 KiB/row, PAGE (operator action) is
16 GiB with 32 KiB/row; calibrate both against the all-64-leaf distribution
measured on the QA copy before locking constants.

**Operator response (PAGE).** Confirm on the primary catalogs (sizes plus an
exact `count(*)`), then follow the Decision-1 rebuild playbook in the
#10874 evidence note:
per-leaf `REINDEX INDEX CONCURRENTLY` measured first on a physical copy, heap
shrink only as a gated second step. Never `VACUUM FULL`, non-concurrent
`REINDEX`, `CLUSTER`, or `DETACH` a live leaf.

## Automated online PK reindex

Immediately after each due size census inside `runPostPruneSweeps` (never
overlapping retention delete transactions), when
`ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_ENABLED` is `true` (default
`false`, fail-closed; enablement stays held until an operator verifies primary
disk headroom and a `>= 4 GiB` leaf online shrink within the 30-minute timeout
in a shared QA environment), the runner inspects the census result and admits at
most one terms leaf per poll interval, highest `IndexBytes` first:

- **Strict index-byte admission and upper-bound guard:** a non-empty leaf
  qualifies only when
  `IndexBytes >= ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MIN_INDEX_BYTES`
  (default `4 GiB`), `IndexBytes <= ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MAX_INDEX_BYTES`
  (default `256 GiB`), **and** `IndexBytes / EstimatedRows >= ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MIN_INDEX_BYTES_PER_ROW`
  (default `8 KiB/row`). It never triggers on `TotalBytes`, so retained heap
  never re-triggers PK rebuilds. `REINDEX INDEX CONCURRENTLY` builds `_ccnew`
  proportional to live rows rather than bloated dead pages, while
  `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MAX_INDEX_BYTES` provides an
  explicit upper-bound operator safety guard: an otherwise-eligible leaf whose
  `IndexBytes > MaxIndexBytes` is skipped safely with
  `outcome="skipped_max_index_bytes"`, logs a `WARN` (`partition`, `leaf`,
  `index_bytes`, `max_index_bytes`), and enters per-leaf cooldown without
  running DDL or consuming another leaf's slot. If `IndexBytes >= min` while
  `EstimatedRows <= 0`, an O(1) `SELECT NOT EXISTS (SELECT 1 FROM leaf LIMIT 1)`
  check admits empty bloated leaves and skips non-empty stale-stats leaves
  (`skipped_stale_stats`) without entering cooldown or spending the cycle slot.
- **Session and lock safety:** executes on a dedicated pooled connection with
  `lock_timeout = '0'` (#7004) so unrelated open transactions never abort
  `VirtualXactLock` snapshot waits mid-build. Takes a session advisory try-lock
  under `LockClass` (`7427`, keyed disjointly on `'reindex:' || canonicalLeaf`),
  skips non-blockingly if `pg_locks` shows `ShareUpdateExclusiveLock` or stronger,
  resolves the valid primary key and any leftover invalid `_ccnew`/`_ccold`
  indexes from catalogs, runs `DROP INDEX CONCURRENTLY IF EXISTS` before `REINDEX`
  and again inside a bounded `context.WithoutCancel` cleanup on failure before
  unlocking (surfacing unresolved primary+fallback cleanup errors via `CleanupErr`,
  a `WARN` log with `partition`, `leaf`, and `cleanup_error`, and
  `eshu_dp_generation_retention_failures_total{reason="search_index_partition_reindex_cleanup"}`
  without masking the primary reindex error), and resets session timeouts before
  returning the connection.
- **Configuration (all validated strictly at reducer startup):**
  `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_ENABLED` (`false`; accepts
  `strconv.ParseBool` values),
  `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_TIMEOUT` (`30m`; must be
  `> 0`), `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_COOLDOWN` (`24h`
  per-leaf across `reindexed`, `failed`, `skipped_lock_held`,
  `skipped_advisory_busy`, and `skipped_max_index_bytes`; must be `> 0`),
  `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MIN_INDEX_BYTES` (`4294967296`;
  must be `> 0`), `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MAX_INDEX_BYTES`
  (`274877906944`, `256 GiB`; must be `> 0` and `>= _MIN_INDEX_BYTES`), and
  `ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MIN_INDEX_BYTES_PER_ROW`
  (`8192`; must be `> 0`).
- **Metrics and logs:** `eshu_dp_search_index_partition_reindex_total{partition,outcome}`,
  `eshu_dp_search_index_partition_reindex_bytes_reclaimed_total{partition}`,
  `eshu_dp_search_index_partition_reindex_duration_seconds{partition,outcome}`
  (0.1 s–3600 s), phase `reindex_search_index_partition` on
  `eshu_dp_generation_retention_phase_duration_seconds`, failure reasons
  `search_index_partition_reindex` and `search_index_partition_reindex_cleanup` on
  `eshu_dp_generation_retention_failures_total`, and structured logs (`generation
  retention search index partition reindex completed` / `skipped` / `skipped:
  index size exceeds max guard` / `failed`, plus `WARN` `generation retention
  search index partition invalid index cleanup failed`) carrying `partition`,
  `leaf`, `index_bytes_before`, `index_bytes_after`, `bytes_reclaimed`,
  `duration_seconds`, `outcome`, `index_bytes`, `max_index_bytes`, and
  `cleanup_error`.
