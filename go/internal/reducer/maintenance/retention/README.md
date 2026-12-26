# Generation Retention Runner

## Purpose

Prunes superseded source-generation history (including the changed-since
ledger tables, #7127) in bounded transactions on its own poll interval,
so durable snapshot history stays available without reprocessing
obsolete generations. Moved here from the flat `maintenance` package
under #7648.

## Ownership boundary

Owns the drain loop, the skipped-pass backoff, and the per-cycle
accounting. Does not own candidate selection, locking, or the prune
transaction (the storage `Pruner` implementation), or the `Service`
side-runner startup loop in the reducer root.

## Exported surface

- `Runner`, `Config` — the drain loop, `BatchCooldown` inter-batch yield (#10792), and partition lease settings (`LeaseOwner`, `LeaseTTL`)
- `PartitionLeaseManager` — optional single-owner partition lease port (`generation_retention`, partition `0/1`) claimed around `RunOnce`, renewed at `TTL/2` with a bounded per-call renewal timeout on a shutdown-surviving context, canceling the pass context immediately if renewal loses ownership or fails with a non-cancel error (#4449), and released with `context.WithoutCancel` on exit (#10792). The claim and release are each bounded at 10s and a renewal at min(TTL/4, 10s), so a stalled database can delay shutdown by up to 20s (10s claim or in-flight renewal + 10s release; #12560); `ReleasePartitionLease` begins its transaction on the release context, so its `COMMIT` is bounded too. Every claim or renewal error is followed by an owner-scoped release, because either can commit before it errors (a renewal refused because another owner holds the lease skips the release only while the parent context is still live; because `passCtx`'s cancel cause is first-wins, the owner-scoped release still runs if the parent cancels first). A renewal error that lands after the heartbeat stops is logged once at INFO (`dropped late partition lease renewal error after heartbeat stop`, #12606) and otherwise dropped, and the ordinary release runs; a refusal is reported even after stop, with its lost-lease WARN, and skips the release only while the parent context is still live; the release WARN carries `release_trigger` (`claim_error` with `claim_error`, which names the renewal failure after a renewal error, or `cycle_exit`)
- `Policy` — retained count/age bounds, batch limits, and the #7427
  search index pre-delete deadline (a quarter of the poll interval when unset)
- `Result` — pruned counts, skips, ledger share, lock hold
- `Pruner` — storage port (`PruneSupersededGenerations`)
- `ErrKeyIndexUnavailable` — pruner refusal marker
- `OrphanSweeper`, `OrphanSweepResult` — the #7427 PR2 search index orphan
  census and sweep port; `Runner.OrphanSweeper` and `Runner.Now` (sweep
  cadence clock)
- `SupersededSweeper`, `SupersededSweepResult` — the flagged #8231 search
  index superseded sweep port; `Runner.SupersededSweeper` runs after the
  orphan sweep when `Policy.SearchIndexSupersededSweepEnabled` is set (off
  by default)
- `RelationshipSweeper`, `RelationshipSweepRequest`, `RelationshipSweepResult`,
  `RelationshipSkipLockTimeout` — the #10823 relationship retention census and
  sweep port (`relationship_sweep.go`); `Runner.RelationshipSweeper` runs after
  the superseded sweep, takes the census whenever it is due and deletes only
  when `Policy.RelationshipRetentionSweepEnabled` is set (the policy zero
  value is off; the reducer env default is on), within
  `Policy.RelationshipRetentionRowCap` rows
- `ContainerImageSupportSweeper`, `ContainerImageSupportSweepRequest`,
  `ContainerImageSupportSweepResult`, `ContainerImageSupportSkipLockTimeout` —
  the #12152 unreferenced container-image support-set census and GC port
  (`container_image_support_sweep.go`); `Runner.ContainerImageSupportSweeper`
  runs last, takes the read-only census whenever due and deletes only when
  `Policy.ContainerImageSupportRetentionDeletesEnabled` is set (off by default)
- `PartitionSizesCensuser`, `PartitionSizesResult`, `PartitionLeafSize` —
  the #10874 catalog-only per-leaf terms size census (`partition_size_census.go`)
- `PartitionReindexer`, `SearchIndexReindexRequest`,
  `SearchIndexReindexResult` — the #11944 Stage 2 bounded online per-leaf PK
  reclaimer (`search_index_reindex.go`); `Runner.PartitionReindexer` runs
  immediately after `censusPartitionSizesIfDue` on the same due cadence when
  `Policy.SearchIndexReindexEnabled` holds (off by default), picks at most one
  leaf (highest `IndexBytes` first within
  `SearchIndexReindexMinIndexBytes`..`SearchIndexReindexMaxIndexBytes`) per
  poll interval under per-leaf cooldown (default 24h); leaves above
  `SearchIndexReindexMaxIndexBytes` emit `skipped_max_index_bytes` and enter
  cooldown without consuming another leaf's slot

See `doc.go` for the full contract.

## Dependencies

- `internal/telemetry` — counters, histograms, log attributes
- `pkg/log` — structured error logging

Never `internal/reducer`.

## Telemetry

- Metrics: `eshu_dp_generation_retention_generations_pruned_total`,
  `eshu_dp_generation_retention_rows_pruned_total{table}`,
  `eshu_dp_generation_retention_failures_total{reason}` (includes `lease_lost` when partition lease renewal loses ownership or fails with a non-cancel error and cancels the in-flight pass, #10792),
  `eshu_dp_generation_retention_skipped_total{reason}` (includes `lease_contended` when another pod holds the `generation_retention` partition lease, #10792),
  `eshu_dp_generation_retention_duration_seconds`,
  `eshu_dp_generation_retention_batch_size`,
  `eshu_dp_generation_retention_oldest_eligible_age_seconds`,
  `eshu_dp_generation_retention_phase_duration_seconds{phase}`,
  `eshu_dp_generation_retention_scope_lock_hold_seconds`,
  `eshu_dp_generation_retention_over_limit_batches_total`,
  `eshu_dp_generation_retention_search_index_batches` (#7427 pre-delete
  batches committed per pass),
  `eshu_dp_search_index_orphan_generations{table}` and
  `eshu_dp_search_index_orphan_rows_swept_total{table}` (#7427 PR2 orphan
  census and sweep; phases `census_search_index_orphans` and
  `sweep_search_index_orphans`; failure reason `search_index_orphan_sweep`),
  `eshu_dp_search_index_superseded_rows_swept_total{table}` (#8231 flagged
  superseded sweep; tables add `eshu_search_index_stats`; phases
  `census_search_index_superseded` and `sweep_search_index_superseded`;
  failure reason `search_index_superseded_sweep`),
  `eshu_dp_relationship_retention_orphan_generations{table}`,
  `eshu_dp_relationship_retention_rows_swept_total{table}`,
  `eshu_dp_relationship_retention_generations_skipped_total{reason}` and
  `eshu_dp_relationship_retention_capped_total{cap}` (#10823 relationship
  census and sweep; phases `census_relationship_orphans` and
  `sweep_relationship_orphans`; failure reason `relationship_orphan_sweep`),
  `eshu_dp_retention_container_image_support_unreferenced_sets`,
  `eshu_dp_retention_container_image_support_rows_swept_total{table}`,
  `eshu_dp_retention_container_image_support_sets_skipped_total{reason}`, and
  `eshu_dp_retention_container_image_support_capped_total{cap}` (#12152
  container-image support-set census and GC; phases
  `census_container_image_supports` and `sweep_container_image_supports`;
  failure reason `container_image_support_sweep`),
  `eshu_dp_search_index_partition_bytes{partition,component}`,
  `eshu_dp_search_index_partition_estimated_rows{partition}`,
  `eshu_dp_search_index_partition_bytes_per_row{partition,component}` (#10874;
  phase `census_search_index_partition_sizes`, failure reason
  `search_index_partition_size_census`), and
  `eshu_dp_search_index_partition_reindex_total{partition,outcome}`,
  `eshu_dp_search_index_partition_reindex_bytes_reclaimed_total{partition}`,
  `eshu_dp_search_index_partition_reindex_duration_seconds{partition,outcome}`
  (#11944 Stage 2; phase `reindex_search_index_partition`, failure reasons
  `search_index_partition_reindex` and `search_index_partition_reindex_cleanup`)
- Spans: none here; the drain runs inline in the side-runner goroutine, and
  the relationship sweep's pass span `generation_retention.relationship_sweep`
  is opened by the storage leaf (`storage/postgres/retention/relationships`)
- Logs: `generation retention cycle completed` (`lease_acquired`,
  pruned/skipped totals, ledger share, lock hold, `search_index_batches`);
  INFO `generation retention partition lease held by another owner`
  (`partition_id`, `partition_count`, `lease_owner`, `lease_ttl_seconds`) on
  contention; WARN `generation retention partition lease renewal failed`, WARN
  `generation retention partition lease lost during renewal`, WARN `generation
  retention partition lease release failed; the lease may stay held until its
  TTL`, and ERROR `generation retention cycle aborted: partition lease lost
  during renewal` (`failure_class=generation_retention_lease_lost`, #10792);
  WARN when the ledger delete differs from
  its pre-count; WARN `generation retention fact key delete differs from
  its pre-count` (`fact_key_rows_pruned`, `fact_key_rows_counted`) when the
  #7420 whole-generation key sidecar delete removes a different number of
  rows than the batch counted — keys written between the pre-count and
  the delete (#10512 counts orphans too; `factkeys.OrphanCensusSQL` shows
  any); `generation retention search index orphan sweep completed`
  (pairs_scanned, orphan_generations, rows_swept, batches committed,
  unswept_generations) and ERROR `generation retention search
  index orphan sweep failed`; `generation retention search index superseded
  sweep completed` (candidates, rows_swept, batches, unswept_generations),
  per-batch `generation retention search index superseded batch committed`
  (scope_id, generation_id, table, batch_rows_deleted), and ERROR
  `generation retention search index superseded sweep failed` (all #8231,
  only when the sweep is enabled); `generation retention relationship sweep
  completed` (deletes_enabled, orphan_generations, census_saturated,
  rows_swept, generations_swept, skipped, batches, capped) and ERROR
  `generation retention relationship sweep failed` (#10823; the per-batch
  lines come from the storage leaf); `generation retention search index
  partition reindex completed` / `skipped` / `skipped: index size exceeds max
  guard` / `failed` (`partition`, `leaf`, `index_bytes_before`,
  `index_bytes_after`, `bytes_reclaimed`, `duration_seconds`, `outcome`,
  `index_bytes`, `max_index_bytes`) and WARN `generation retention search
  index partition invalid index cleanup failed` (`partition`, `leaf`,
  `cleanup_error`, #11944 Stage 2)

## Gotchas / invariants

- The orphan sweep runs after the prune transaction ends, at most once per
  poll interval per reducer replica (a draining backlog runs passes back to back and the census
  walks every search index pair), and also when the prune failed. A sweep
  failure does not fail the pass. `Policy.SearchIndexPredeleteRowCap` bounds
  both the pre-delete and the sweep (unset: 2,000,000 each).
- Since migration 191 (#7427 PR3) no foreign key removes a pruned
  generation's `eshu_search_index_terms` rows: the store's pre-delete
  (drained generations only) and this runner's orphan sweep do. Do not run
  without the sweeper on a database where 191 applied; the image carrying
  191 must carry it. Retention keeps running through the migration (no
  quiesce step). Post-deploy census and runbook:
  (#7427).

- A skipped-only pass retries soon (1m doubling per consecutive
  skipped-only pass, capped at the poll interval) instead of sleeping
  the full interval (#7398). Lock-held candidates skipped by the
  candidate SELECT (which uses `SKIP LOCKED`) stay invisible by design
  and keep the full sleep; candidates explicitly skipped on
  `advisory_lock_busy` or `work_lock_busy` (`NOWAIT` work-row recheck
  `55P03`, #13068) report `Skipped > 0` and take the bounded retry.

- `ScopeLockHold` is the window a concurrent fact insert into a
  pruned scope waits out (#7279); since #7334 it spans the targeted
  re-lock to the commit (selection, pre-screen and planning counts run
  unlocked). Keep the transaction bounded.
- The unexported `contextDone` helper is duplicated in the `infra`
  leaf; the two shared one copy before the #7648 split.

## Related docs

- `docs/public/reference/fact-schema-versioning.md`
- `docs/internal/observability/telemetry-coverage.md`
