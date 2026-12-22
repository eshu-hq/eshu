// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package retention prunes superseded source-generation history in
// bounded Postgres transactions.
//
// [Runner] drains eligible batches beside normal reducer intent
// processing: a pass that prunes loops immediately, a pass that finds
// nothing sleeps the poll interval, and a pass that finds candidates
// but prunes none retries soon with backoff bounded by the poll
// interval (#7398). Lock-held candidates skipped by the candidate SELECT
// (which uses SKIP LOCKED) stay invisible by design and keep the full sleep;
// candidates explicitly skipped on advisory_lock_busy (pre-delete advisory
// lock contention) or work_lock_busy (NOWAIT work-row recheck SQLSTATE 55P03,
// #13068) report Skipped > 0 and take the bounded retry. A cycle the pruner
// refuses with [ErrKeyIndexUnavailable]
// reports failure reason key_index_unavailable and retries on its next
// poll; an operator rebuilds the index to clear it.
//
// When [Runner.OrphanSweeper] is set, [Runner.RunOnce] also runs the search
// index orphan census and sweep (#7427 PR2) after the prune returns, at most
// once per poll interval, and reports it on its own gauge, counter, phases
// and log line; a sweep failure is counted but does not fail the pass.
// Immediately after the catalog-only partition size census on that same due
// cadence (#10874), when [Runner.PartitionReindexer] is set and
// [Policy.SearchIndexReindexEnabled] holds (off by default), [Runner.RunOnce]
// selects at most one terms leaf (highest IndexBytes first) whose catalog PK
// size meets IndexBytes >= SearchIndexReindexMinIndexBytes (default 4 GiB),
// IndexBytes <= SearchIndexReindexMaxIndexBytes (default 256 GiB; leaves above
// emit skipped_max_index_bytes and enter cooldown without running DDL or taking
// another leaf's slot), and IndexBytes / EstimatedRows >=
// SearchIndexReindexMinIndexBytesPerRow (default 8 KiB/row, or zero
// EstimatedRows verified empty), respecting a per-leaf
// SearchIndexReindexCooldown (default 24h) across attempts without overlapping
// retention deletes (#11944 Stage 2). REINDEX INDEX CONCURRENTLY builds _ccnew
// proportional to live rows rather than dead index pages; MaxIndexBytes adds
// an explicit upper-bound operator safety guard.
//
// When [Runner.SupersededSweeper] is set and
// [Policy.SearchIndexSupersededSweepEnabled] holds, [Runner.RunOnce] then
// runs the flagged superseded sweep (#8231) under its own once-per-interval
// cadence: index rows of still-existing superseded generations are removed
// in committed batches while their facts stay held, reported on the
// superseded rows-swept counter, its two phases, per-batch and per-run log
// lines; a sweep failure is counted but does not fail the pass.
//
// When [Runner.RelationshipSweeper] is set, [Runner.RunOnce] finally runs the
// relationship retention census and sweep (#10823) after the superseded sweep,
// outside the prune transaction. The read-only census, and the orphan gauge it
// sets, run every time the sweep is due; the deletes of relationship evidence,
// candidate, resolved and generation rows run only when
// [Policy.RelationshipRetentionSweepEnabled] holds (the policy zero value is
// off; the reducer env default is on), bounded by
// [Policy.RelationshipRetentionRowCap] and a quarter of the poll interval.
// The sweep is due once per poll interval, or once per sixth of it after a pass
// the row cap, deadline or census list limit stopped; a failed pass, a clean
// pass and a pass that skipped a batch on a lock timeout keep the full
// interval. While the latest pass was capped, [Runner.Run] also holds its idle
// wait and its skipped-retry wait to at most a sixth of the poll interval, so a
// relationship backlog shortens the prune's own waits as well as the sweep's;
// the search index sweeps keep their own once-per-poll due checks. A prune that
// fails ([Runner.RunOnce] returns an error) waits the full poll interval even
// straight after a capped relationship pass. A sweep failure is counted but does
// not fail the pass.
//
// When [Runner.ContainerImageSupportSweeper] is set, [Runner.RunOnce] runs the
// unreferenced container-image support-set census and sweep (#12152) after the
// relationship sweep, outside the prune transaction. The read-only census and
// its unreferenced-sets gauge run whenever due; deletes of child supports
// (<= 10,000 rows/tx) and empty parent support sets older than the 1h grace
// window (referenced by neither active_set_id nor last_set_id) run only when
// [Policy.ContainerImageSupportRetentionDeletesEnabled] holds (off by default).
//
// The partition lease claim, each renewal, and the release run on a context
// that survives shutdown cancellation. The claim and release are bounded at
// 10s and a renewal at min(TTL/4, 10s), so a stalled database can delay
// shutdown by up to 20s (10s claim or in-flight renewal + 10s release;
// #12560). ReleasePartitionLease begins its transaction on the release
// context, so its COMMIT is bounded too. Every claim or renewal error is
// followed by an owner-scoped release, because either can commit before it
// errors; a renewal refused because another owner holds the lease skips the
// release only while the parent context is still live (passCtx's cancel
// cause is first-wins, so if the parent cancels first the owner-scoped
// release still runs). A renewal error that lands after the heartbeat stops
// is logged once at INFO ("dropped late partition lease renewal error after
// heartbeat stop", #12606) and otherwise dropped, and the ordinary release
// runs; a refusal is reported even after stop, with its lost-lease WARN, and
// skips the release only while the parent context is still live.
package retention
