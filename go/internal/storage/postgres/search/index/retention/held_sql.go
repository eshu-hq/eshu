// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package indexretention

// generationRowLockQuery takes, without waiting, the FOR KEY SHARE row lock
// on the generation's scope_generations row that the batch's row-count-cache
// invalidation takes after a mutating batch — but the batch takes it first,
// before it holds any search index row (#10855). The lock order is the
// point: on an upgraded install the repository purge reaches the search rows
// through its scope cascade holding the generation row (the cascade fires
// the generations foreign key before the search index ones; a fresh install
// fires the search index foreign keys first, see README.md), so a batch that deletes search rows
// first and only then waits for KEY SHARE (the pre-#10855 order) closes a
// lock cycle the deadlock detector breaks on whichever side queued first —
// measured live on PostgreSQL 18.7 with the purge as the 40P01 victim while
// deleting a terms tuple the batch held. Taking the generation lock first
// aligns the orders (generation row, then search rows), and SKIP LOCKED
// makes acquiring it wait-free: a generation row another transaction is
// deleting or updating exclusively ends the batch rows_held with nothing
// deleted, and a later pass retries. Invalidation later in the same
// transaction re-acquires a lock this transaction already holds, so it never
// waits either (its fail-closed contract, #11937 F9, is unchanged: a batch
// that cannot take the lock deletes nothing, so no delete ever commits
// without its invalidation). The query returns whether the generation row
// exists and whether this transaction now holds its KEY SHARE; a missing row
// (the orphan sweep's generations) exists=false and the batch proceeds to
// its eligibility re-check. KEY SHARE is the weakest row lock: it conflicts
// only with a delete or a key-column update of the generation row, never
// with ingestion's own KEY SHARE foreign-key checks or status updates.
// $1 generation id.
const generationRowLockQuery = `-- retention: search index generation row key-share lock
WITH gen AS MATERIALIZED (
    SELECT generation.generation_id
    FROM scope_generations AS generation
    WHERE generation.generation_id = $1
),
locked AS MATERIALIZED (
    SELECT generation.generation_id
    FROM scope_generations AS generation
    WHERE generation.generation_id = $1
    FOR KEY SHARE OF generation SKIP LOCKED
)
SELECT EXISTS (SELECT 1 FROM gen), EXISTS (SELECT 1 FROM locked)
`

// The held probes settle a short page (#10855), like the relationship
// retention settle read: after the batch statement, in the same transaction,
// they report whether a row of the generation still exists at or after the
// batch's cursor. The batch's own deletes are invisible to the probe; rows
// another session holds, deleted but did not commit, or dropped by the
// page's lock re-check are not. A short page with a true probe skipped rows
// it could not lock, so the generation ends rows_held for a later pass; a
// false probe at a from-start cursor is what proves the table drained. The
// probe takes no row lock and re-checks no eligibility: it runs only after
// the batch found the generation eligible in this transaction, and its only
// decision is held now versus the walk's next step, so a generation that
// turns ineligible in between is at worst retried. A full page never probes:
// it advances the cursor, and held rows behind it are settled by the
// from-start re-sweep. Each probe is one primary-key seek. Arguments match
// the batch's page arguments without the page bound.
const termsHeldProbeQuery = `-- retention: search index terms held probe
SELECT EXISTS (
    SELECT 1
    FROM eshu_search_index_terms AS term
    WHERE term.scope_id = $1
      AND term.generation_id = $2
      AND (term.term_key, term.document_id) >= ($3::text, $4::text)
)
`

const documentsHeldProbeQuery = `-- retention: search index documents held probe
SELECT EXISTS (
    SELECT 1
    FROM eshu_search_index_documents AS document
    WHERE document.scope_id = $1
      AND document.generation_id = $2
      AND document.document_id >= $3::text
)
`

// statsHeldProbeQuery is the stats sweep's probe: after a stats batch that
// deleted nothing, it tells a stats row another session holds from a stats
// row already gone. $1 scope id, $2 generation id.
const statsHeldProbeQuery = `-- retention: search index stats held probe
SELECT EXISTS (
    SELECT 1
    FROM eshu_search_index_stats AS stats
    WHERE stats.scope_id = $1
      AND stats.generation_id = $2
)
`
