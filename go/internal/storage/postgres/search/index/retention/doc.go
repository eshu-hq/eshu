// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package indexretention pre-deletes a superseded generation's persisted
// search index rows (eshu_search_index_terms and eshu_search_index_documents)
// in small committed transactions before generation retention prunes the
// generation (#7427). It is the `search/index/retention/` leaf of
// storage/postgres.
//
// Before it, those rows went only through the scope_generations foreign-key
// cascade inside the retention prune transaction, while that transaction
// held the generation's ingestion_scopes row lock. The terms cascade ran on
// the hash-partitioned parent, so its cost followed the whole leaf partition,
// not the generation. Drain removes the rows first, outside any retention
// row lock. Migration 191 (#7427 PR3) then dropped the terms generation
// foreign key, so no terms statement runs under that lock and Drain and
// SweepOrphans are the only removers of a pruned generation's terms; the
// documents and stats generation keys stay.
//
// Drain walks one table's primary key in keyset pages of BatchRows rows, each
// page its own transaction, then re-sweeps from the start of the keyspace
// until a from-start page is empty. Every batch statement re-checks, in its
// own snapshot, that the generation is superseded or a never-activated failed
// generation, not the scope's active generation, and has no claimed, running,
// or retrying work item (plus pending work for the failed class only, #12049);
// an ineligible generation loses no row. Every batch and the retention prune
// take the same per-generation advisory lock,
// pg_try_advisory_xact_lock(LockClass, hashtext(generation_id)), and never
// wait for it, so a batch and the cascade never delete one generation's rows
// at once. The batch is also wait-free against transactions that take no
// advisory lock — above all the repository purge, whose scope cascade locks
// the same terms, documents and stats rows in the opposite order (#10855):
// each batch first takes FOR KEY SHARE SKIP LOCKED on the generation row —
// the lock its cache invalidation takes after a mutating batch, taken up
// front so the batch's lock order matches the cascade's (generation row,
// then search rows) and invalidation never waits — then each page locks the
// rows it deletes FOR UPDATE SKIP LOCKED (the stats pick alike), so a row
// another transaction holds is skipped, never waited on, and the batch
// cannot be a link in a lock cycle with the purge. A held generation row,
// or a short page settled by a lock-free held probe in the same transaction,
// ends the generation rows_held (OutcomeRowsHeld), not drained, and a later
// pass retries it. lock_timeout (500 ms, below deadlock_timeout) remains
// only as a backstop for a relation-level lock such as DDL — never as the
// deadlock defence: a timeout ends only its own waiter, and the purge's
// deadlock check can fire first when the batch starts waiting late (the
// #10823 lesson).
//
// Pass drains a retention pass's candidates oldest first under one Budget (a
// row cap and a deadline; the first batch always runs) and records which
// generations drained; the retention store admits only those to its prune
// and calls TryLockGenerations inside its prune transaction before its
// re-lock. Rows deleted by committed batches stay deleted whatever happens
// next; that is safe because superseded is terminal, a never-activated failed
// generation is only drained when it has no live or pending work (and if later
// replayed, reducer projection rebuilds its search index from retained facts;
// chunk predrain durably fences failed generations to superseded before
// deleting any facts, #12049), and every reader joins the scope's active
// generation.
//
// TakeCensus and SweepOrphans find and delete orphan rows (#7427 PR2): search
// index rows whose (scope_id, generation_id) pair scope_generations no longer
// holds. The census walks each terms leaf's and the documents table's
// primary-key prefix with a loose index scan; SweepOrphan drains one orphan
// generation with Drain's batches, but each batch deletes only while the pair
// is still missing and the scope's active pointer does not name it. The
// retention runner calls SweepOrphans after its pass, outside any retention
// transaction.
//
// SweepSuperseded removes the index rows of still-existing superseded
// generations whose facts the history hold keeps (#8231): terms and documents
// in committed keyset batches plus the generation's stats row, oldest first,
// each batch re-checking in its own snapshot that the generation row exists,
// is terminal superseded, is not the scope's live active generation, and has
// no live work. A NULL active pointer or a missing generation row deletes
// nothing. The runner calls it after the orphan sweep, at most once per poll
// interval, only when its superseded-sweep policy is enabled (off by
// default), and still outside any retention transaction. Facts are never
// touched: facts stay held, so a swept generation's index can be rebuilt by
// a future backfill; no automated restore path exists today, never eager.
//
// ReindexPartition runs an automated bounded online REINDEX INDEX CONCURRENTLY
// on one eshu_search_index_terms leaf primary key (#11944 Stage 2) on a dedicated
// pooled connection. It acquires a session advisory try-lock under LockClass
// (keyed disjointly as 'reindex:' || canonicalLeaf), skips non-blockingly when
// pg_locks already shows ShareUpdateExclusiveLock or stronger on the leaf or
// PK, runs DROP INDEX CONCURRENTLY IF EXISTS on leftover invalid _ccnew/_ccold
// non-PK indexes before REINDEX and in a context.WithoutCancel cleanup before
// unlocking after any REINDEX failure (recording any unresolved primary+fallback
// cleanup error in ReindexReport.CleanupErr without masking the primary error),
// and keeps lock_timeout = '0' per #7004 bounded by statement_timeout and context
// deadline. REINDEX INDEX CONCURRENTLY builds _ccnew proportional to live rows
// rather than bloated dead pages, while DefaultReindexMaxIndexBytes (256 GiB)
// provides an explicit upper-bound operator guard. When EstimatedRows <= 0, an
// O(1) SELECT NOT EXISTS (SELECT 1 FROM leaf LIMIT 1) check admits only genuinely
// empty bloated leaves and skips non-empty leaves whose stats are stale
// (ReindexOutcomeSkippedStaleStats).
//
// This package must not import the parent postgres package.
package indexretention
