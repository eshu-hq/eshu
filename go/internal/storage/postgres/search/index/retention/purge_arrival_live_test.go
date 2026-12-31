// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package indexretention_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10855 disposable PostgreSQL 18 proof that the search index retention batch is wait-free: rows another session holds are skipped by the FOR UPDATE SKIP LOCKED page in under the 500 ms lock_timeout and the generation ends rows_held (never drained) until a later pass drains it once the holder lets go, for terms, documents and the superseded sweep's stats row; the real repository purge and a drain of the same generation, in both arrival orders with the second side arriving 0, 500, 700 and 800 ms after the first side queued or parked inside its batch transaction (the window in which a lock_timeout-based design lets the purge become the deadlock victim), complete with zero 40P01 on either side and PurgeRetired's scope cascade removes terms, documents and stats at once (the scope_id ON DELETE CASCADE from 003b remains; migration 191 dropped only the generation_id key); and EXPLAIN (ANALYZE, BUFFERS, WAL) of the shipped batch statements shows the LockRows page lock with its WAL cost per row
//eshu:readiness:env ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE ESHU_GENERATION_RETENTION_PROOF_DSN ESHU_POSTGRES_DSN

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
	indexretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention"
)

// heldWaitBudget bounds a wait-free batch that meets held rows. The batch's
// lock_timeout is 500 ms and the holder never lets go during the drain, so a
// statement that waits for a held row can only return after that timeout (or
// after the ~1 s deadlock check as the 40P01 victim); staying under this
// budget proves the page skipped the rows instead.
const heldWaitBudget = 450 * time.Millisecond

// The purge-first subtests seed purgeFirstDocuments documents of
// purgeFirstTermsPerDocument terms each, so a drain that deletes every terms
// page it can lock deletes purgeFirstTerms rows.
const (
	purgeFirstDocuments        = 300
	purgeFirstTermsPerDocument = 5
	purgeFirstTerms            = purgeFirstDocuments * purgeFirstTermsPerDocument
)

// holdSearchRows parks a transaction holding every row the locking select
// returns FOR UPDATE — the lock state a purge cascade or a writer in flight
// leaves behind — and returns its release (rollback), also cleanup.
func (f *liveFixture) holdSearchRows(t *testing.T, lockingSelect string, args ...any) (release func()) {
	t.Helper()
	tx, err := f.db.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	rows, err := tx.QueryContext(f.ctx, lockingSelect, args...)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("hold rows %.60q: %v", lockingSelect, err)
	}
	held := 0
	for rows.Next() {
		held++
	}
	if err := rows.Err(); err != nil || held == 0 {
		_ = rows.Close()
		_ = tx.Rollback()
		t.Fatalf("hold rows %.60q: locked %d rows, error %v", lockingSelect, held, err)
	}
	_ = rows.Close()
	released := false
	release = func() {
		if !released {
			released = true
			_ = tx.Rollback()
		}
	}
	t.Cleanup(release)
	return release
}

func (f *liveFixture) holdTerms(t *testing.T, scope, generation string) func() {
	t.Helper()
	return f.holdSearchRows(t, `SELECT 1 FROM eshu_search_index_terms WHERE scope_id = $1 AND generation_id = $2 FOR UPDATE`, scope, generation)
}

func (f *liveFixture) holdDocuments(t *testing.T, scope, generation string) func() {
	t.Helper()
	return f.holdSearchRows(t, `SELECT 1 FROM eshu_search_index_documents WHERE scope_id = $1 AND generation_id = $2 FOR UPDATE`, scope, generation)
}

func (f *liveFixture) holdStats(t *testing.T, scope, generation string) func() {
	t.Helper()
	return f.holdSearchRows(t, `SELECT 1 FROM eshu_search_index_stats WHERE scope_id = $1 AND generation_id = $2 FOR UPDATE`, scope, generation)
}

// awaitSearchRowsUnlocked blocks until no session holds the rows the locking
// select names, then lets go at once. Rollback returns before the server has
// necessarily shed every lock, so a wait-free drain issued right after a
// release could still observe rows_held; acquiring the rows first proves a
// following drain cannot meet a held row.
func (f *liveFixture) awaitSearchRowsUnlocked(t *testing.T, lockingSelect string, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	defer cancel()
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin unlock waiter: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, lockingSelect, args...); err != nil {
		t.Fatalf("rows stayed locked: %v", err)
	}
}

// requireNoDeadlock fails when err is a deadlock (40P01), the outcome the
// wait-free batch exists to prevent.
func requireNoDeadlock(t *testing.T, who string, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
		t.Fatalf("%s was the deadlock victim: %v", who, err)
	}
}

// waitForQueryLockWait polls until a backend of this database waits on a
// lock while running a statement matching likePattern, or the timeout passes.
func (f *liveFixture) waitForQueryLockWait(t *testing.T, likePattern string, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		var waiting int
		if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE $1`, likePattern).Scan(&waiting); err != nil {
			t.Fatalf("poll lock waits: %v", err)
		}
		if waiting > 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestDrainSkipsRowsHeldByAnotherSessionLive is the #10855 core proof. A
// holder owns every row of one table of the superseded generation, the state
// a purge cascade in flight leaves. The drain must not wait for one of those
// rows: it deletes the other table's rows, ends rows_held well inside the
// lock_timeout, and never counts the generation drained while held rows
// remain. Once the holder lets go, the next drain removes them. A page
// without SKIP LOCKED fails both assertions: its DELETE waits out the
// 500 ms lock_timeout and the drain ends lock_yield instead.
func TestDrainSkipsRowsHeldByAnotherSessionLive(t *testing.T) {
	t.Run("terms held", func(t *testing.T) {
		f := openLiveFixture(t)
		f.seedIndex(t, f.old, 300, 5)

		release := f.holdTerms(t, f.scope, f.old)
		started := time.Now()
		report, err := indexretention.Drain(f.ctx, f.database, f.generation(f.old), unbounded())
		elapsed := time.Since(started)
		requireNoDeadlock(t, "the drain", err)
		if err != nil {
			t.Fatalf("Drain() error = %v", err)
		}
		if report.Outcome != indexretention.OutcomeRowsHeld || report.Drained() || report.Rows() != 0 {
			t.Fatalf("report = %+v, want rows_held with nothing deleted (terms come first)", report)
		}
		if elapsed > heldWaitBudget {
			t.Fatalf("drain took %s, want under %s: it waited for a held row", elapsed, heldWaitBudget)
		}
		t.Logf("drain with every terms row held returned %s in %s", report.Outcome, elapsed.Round(time.Millisecond))
		if terms, documents := f.counts(t, f.old); terms != 1500 || documents != 300 {
			t.Fatalf("generation keeps %d terms, %d documents, want 1500 and 300", terms, documents)
		}

		release()
		f.awaitSearchRowsUnlocked(t, `SELECT 1 FROM eshu_search_index_terms WHERE scope_id = $1 AND generation_id = $2 FOR UPDATE`, f.scope, f.old)
		report, err = indexretention.Drain(f.ctx, f.database, f.generation(f.old), unbounded())
		if err != nil || !report.Drained() || report.TermsDeleted != 1500 || report.DocumentsDeleted != 300 {
			t.Fatalf("drain after release = %+v, %v, want drained with every row deleted", report, err)
		}
	})

	t.Run("documents held", func(t *testing.T) {
		f := openLiveFixture(t)
		f.seedIndex(t, f.old, 300, 5)

		release := f.holdDocuments(t, f.scope, f.old)
		started := time.Now()
		report, err := indexretention.Drain(f.ctx, f.database, f.generation(f.old), unbounded())
		elapsed := time.Since(started)
		requireNoDeadlock(t, "the drain", err)
		if err != nil {
			t.Fatalf("Drain() error = %v", err)
		}
		if report.Outcome != indexretention.OutcomeRowsHeld || report.Drained() {
			t.Fatalf("report = %+v, want rows_held and not drained", report)
		}
		if report.TermsDeleted != 1500 || report.DocumentsDeleted != 0 {
			t.Fatalf("report deleted %d terms, %d documents, want the free terms committed and no document", report.TermsDeleted, report.DocumentsDeleted)
		}
		if elapsed > heldWaitBudget {
			t.Fatalf("drain took %s, want under %s: it waited for a held row", elapsed, heldWaitBudget)
		}
		t.Logf("drain with every documents row held returned %s in %s", report.Outcome, elapsed.Round(time.Millisecond))
		if terms, documents := f.counts(t, f.old); terms != 0 || documents != 300 {
			t.Fatalf("generation keeps %d terms, %d documents, want 0 and the held 300", terms, documents)
		}

		release()
		f.awaitSearchRowsUnlocked(t, `SELECT 1 FROM eshu_search_index_documents WHERE scope_id = $1 AND generation_id = $2 FOR UPDATE`, f.scope, f.old)
		report, err = indexretention.Drain(f.ctx, f.database, f.generation(f.old), unbounded())
		if err != nil || !report.Drained() || report.DocumentsDeleted != 300 {
			t.Fatalf("drain after release = %+v, %v, want drained with the held documents deleted", report, err)
		}
	})
}

// TestSweepSupersededSkipsAHeldStatsRowLive covers the stats pick: a holder
// owns the superseded generation's stats row, so the sweep must skip it
// without waiting, leave the generation unswept, and remove the row on the
// next sweep once the holder lets go. Without the skipping pick the DELETE
// waits out the lock_timeout and the batch rolls back as a lock yield.
func TestSweepSupersededSkipsAHeldStatsRowLive(t *testing.T) {
	f := openLiveFixture(t)
	f.seedStats(t, f.old, 300)

	release := f.holdStats(t, f.scope, f.old)
	started := time.Now()
	sweep, err := indexretention.SweepSuperseded(f.ctx, f.database, time.Time{}, 0, nil)
	elapsed := time.Since(started)
	requireNoDeadlock(t, "the sweep", err)
	if err != nil {
		t.Fatalf("SweepSuperseded() error = %v", err)
	}
	if sweep.Candidates != 1 || sweep.Unswept != 1 || sweep.RowsSwept[indexretention.StatsTable] != 0 {
		t.Fatalf("sweep = %+v, want the held-stats generation listed and unswept", sweep)
	}
	if elapsed > heldWaitBudget {
		t.Fatalf("sweep took %s, want under %s: it waited for the held stats row", elapsed, heldWaitBudget)
	}
	t.Logf("sweep with the stats row held returned in %s", elapsed.Round(time.Millisecond))
	if got := f.statsCount(t, f.old); got != 1 {
		t.Fatalf("stats rows = %d, want the held row left", got)
	}

	release()
	f.awaitSearchRowsUnlocked(t, `SELECT 1 FROM eshu_search_index_stats WHERE scope_id = $1 AND generation_id = $2 FOR UPDATE`, f.scope, f.old)
	sweep, err = indexretention.SweepSuperseded(f.ctx, f.database, time.Time{}, 0, nil)
	if err != nil || sweep.Unswept != 0 || sweep.RowsSwept[indexretention.StatsTable] != 1 {
		t.Fatalf("sweep after release = %+v, %v, want the stats row swept", sweep, err)
	}
	if got := f.statsCount(t, f.old); got != 0 {
		t.Fatalf("stats rows after release = %d, want none", got)
	}
}

// drainPurgeScope is one repository the real purge will retire; its only
// generation is superseded and carries search index rows the drain owns.
type drainPurgeScope struct{ partition, scopeID, generationID string }

// seedDrainPurgeScope inserts the smallest shape the real purge accepts: a
// repository scope with a NULL active pointer, one terminal superseded
// generation, its terminal work row, and the pending retirement.
func (f *liveFixture) seedDrainPurgeScope(t *testing.T, name string) drainPurgeScope {
	t.Helper()
	p := drainPurgeScope{partition: "PARTITION:" + name, scopeID: "purge-" + name}
	p.generationID = p.scopeID + "-gen-old"
	f.exec(t, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
    observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $2, 'git_collector', $3, NOW(), NOW(), 'active', NULL, '{}'::jsonb)`,
		p.scopeID, "key-"+p.scopeID, p.partition)
	f.exec(t, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, superseded_at, payload)
VALUES ($1, $2, 'push', NOW() - interval '10 days', NOW() - interval '10 days', 'superseded', NOW() - interval '9 days', '{}'::jsonb)`, p.generationID, p.scopeID)
	f.exec(t, `INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
VALUES ($1, $2, $3, 'reducer', 'd1', 'superseded', NOW(), NOW())`, "work-"+p.scopeID, p.scopeID, p.generationID)
	store := retirementstore.NewRetirementStore(f.database)
	if _, err := store.InsertPending(f.ctx, retirementstore.RetirementRequest{
		RetirementID: "rr_" + name, RepoID: p.partition, ScopeID: p.scopeID,
		ReasonCode: retirementstore.RetirementReasonOperatorRetired, ActorClass: "operator", IdempotencyKeyHash: name + "-key",
	}); err != nil {
		t.Fatalf("InsertPending: %v", err)
	}
	return p
}

// seedDrainPurgeIndex gives the purge generation docs documents with
// termsPerDoc terms each, plus its stats row.
func (f *liveFixture) seedDrainPurgeIndex(t *testing.T, p drainPurgeScope, docs, termsPerDoc int) {
	t.Helper()
	f.exec(t, `INSERT INTO eshu_search_index_documents (scope_id, generation_id, document_id, fact_id, repo_id,
    source_kind, document, document_length, updated_at)
SELECT $1, $2, 'doc-' || d, 'fact-' || d, $1, 'file', '{"t":"x"}'::jsonb, 10, now()
FROM generate_series(0, $3::int - 1) AS d`, p.scopeID, p.generationID, docs)
	f.exec(t, `INSERT INTO eshu_search_index_terms (scope_id, generation_id, document_id, term_key, term, term_frequency)
SELECT $1, $2, 'doc-' || d, 'tk-' || k, 'term-' || k, 1
FROM generate_series(0, $3::int - 1) AS d, generate_series(0, $4::int - 1) AS k`, p.scopeID, p.generationID, docs, termsPerDoc)
	f.exec(t, `INSERT INTO eshu_search_index_stats (scope_id, generation_id, document_count, average_document_length, updated_at)
VALUES ($1, $2, $3, 10.0, now())`, p.scopeID, p.generationID, docs)
}

// drainPurgeCounts is the purge generation's search index row counts.
type drainPurgeCounts struct{ terms, documents, stats int64 }

func (f *liveFixture) drainPurgeCounts(t *testing.T, p drainPurgeScope) drainPurgeCounts {
	t.Helper()
	var c drainPurgeCounts
	if err := f.db.QueryRowContext(f.ctx, `SELECT
    (SELECT count(*) FROM eshu_search_index_terms WHERE scope_id = $1 AND generation_id = $2),
    (SELECT count(*) FROM eshu_search_index_documents WHERE scope_id = $1 AND generation_id = $2),
    (SELECT count(*) FROM eshu_search_index_stats WHERE scope_id = $1 AND generation_id = $2)`,
		p.scopeID, p.generationID).Scan(&c.terms, &c.documents, &c.stats); err != nil {
		t.Fatalf("count purge generation rows: %v", err)
	}
	return c
}

// drainPurgeOutcome is what one PurgeRetired call returned.
type drainPurgeOutcome struct {
	result retirementstore.PurgeResult
	err    error
}

// startDrainPurge runs the real repository purge for p in the background.
func (f *liveFixture) startDrainPurge(p drainPurgeScope) <-chan drainPurgeOutcome {
	done := make(chan drainPurgeOutcome, 1)
	go func() {
		purger := retirementstore.NewRetirementPurger(f.database, f.database)
		result, err := purger.PurgeRetired(f.ctx, retirementstore.PurgeRequest{RepoIDs: []string{p.partition}})
		done <- drainPurgeOutcome{result: result, err: err}
	}()
	return done
}

func waitForDrainPurge(t *testing.T, done <-chan drainPurgeOutcome) drainPurgeOutcome {
	t.Helper()
	select {
	case got := <-done:
		return got
	case <-time.After(60 * time.Second):
		t.Fatal("the purge did not finish")
		return drainPurgeOutcome{}
	}
}

// requireDrainPurgeCompleted fails unless the purge retired exactly p's
// repository; a deadlock victim would surface here as a 40P01 error.
func requireDrainPurgeCompleted(t *testing.T, got drainPurgeOutcome, p drainPurgeScope) {
	t.Helper()
	requireNoDeadlock(t, "the purge", got.err)
	if got.err != nil {
		t.Fatalf("PurgeRetired: %v", got.err)
	}
	if len(got.result.Completed) != 1 || got.result.Completed[0] != p.partition || len(got.result.Blocked) != 0 {
		t.Fatalf("purge result = %+v, want %s completed and nothing blocked", got.result, p.partition)
	}
}

// requirePurgeGenerationGone asserts PurgeRetired's scope cascade removed
// every search index row at once: all three tables keep their scope_id
// REFERENCES ingestion_scopes ON DELETE CASCADE from 003b, and migration
// 191 dropped only the terms generation_id key, so deleting the scope
// cascades terms, documents and stats together with no sweep left to run.
func (f *liveFixture) requirePurgeGenerationGone(t *testing.T, p drainPurgeScope) {
	t.Helper()
	if got := f.drainPurgeCounts(t, p); got != (drainPurgeCounts{}) {
		t.Fatalf("after the purge = %+v, want every search index row cascaded away", got)
	}
}

// TestPurgeAndDrainInBothArrivalOrdersLive races the real repository purge
// against a drain of the same generation, in both arrival orders, with the
// second side arriving 0, 500, 700 and 800 ms after the first side queued or
// parked — the delays at which a batch that waits on the purge's rows under
// a 500 ms lock_timeout leaves the purge (queued first) as the deadlock
// victim, because its ~1 s deadlock check fires before the batch's timeout.
// The wait-free batch never waits for a row lock, so neither side may end as
// a 40P01 victim at any delay, and the generation the drain could not finish
// is never counted drained.
//
// Purge first: a holder owns the generation's documents rows, so the purge
// parks inside its scope cascade (in the upgraded cascade order it already
// holds the generation row when it waits for the first documents row). The
// drain starts after the delay; in that order it must end rows_held with
// nothing deleted, inside the lock_timeout, because its
// generation-row key-share lock skips the row the purge is deleting — a
// drain that deleted terms first and then waited for that row would end
// lock_yield only after the timeout. Releasing the holder lets the purge
// finish.
//
// Batch first: the drain parks inside its first batch transaction, after
// deleting a page of terms and before its cache invalidation, still holding
// the generation row's key share and the deleted rows. The purge starts and
// queues on a lock behind those rows; after the delay the batch resumes, so
// its invalidation runs while the purge is queued. A batch that had not
// taken the generation lock before deleting would wait for it there and
// close the cycle, leaving the first-queued side as the deadlock victim.
//
// The whole race runs under both foreign key cascade orders (see
// cascadeOrder), because the order decides whether the purge already holds the
// generation row when it parks on the documents rows. With scope_generations
// first (an upgraded install) it does, and the drain must end rows_held with
// nothing deleted. With the search index tables first (a fresh install) the
// purge has not reached the generation row, so the drain legitimately deletes
// the terms pages it can lock before it meets the held documents rows and
// ends rows_held; it still deletes no documents or stats row, waits for
// nothing, never ends as a deadlock victim, and the purge still completes
// and removes the generation once the holder releases.
func TestPurgeAndDrainInBothArrivalOrdersLive(t *testing.T) {
	for _, order := range []cascadeOrder{cascadeUpgradedOrder, cascadeFreshOrder} {
		t.Run(order.name, func(t *testing.T) {
			f := openLiveFixture(t)
			f.useCascadeOrder(t, order)
			runPurgeAndDrainArrivalOrders(t, f, order)
		})
	}
}

// runPurgeAndDrainArrivalOrders runs every arrival order and delay of the
// purge-versus-drain race on f, whose cascade order is order.
func runPurgeAndDrainArrivalOrders(t *testing.T, f *liveFixture, order cascadeOrder) {
	t.Helper()
	delays := []time.Duration{0, 500 * time.Millisecond, 700 * time.Millisecond, 800 * time.Millisecond}

	for _, delay := range delays {
		t.Run(fmt.Sprintf("purge first, drain arrives %s later", delay), func(t *testing.T) {
			p := f.seedDrainPurgeScope(t, fmt.Sprintf("pf%d", delay.Milliseconds()))
			f.seedDrainPurgeIndex(t, p, purgeFirstDocuments, purgeFirstTermsPerDocument)

			release := f.holdDocuments(t, p.scopeID, p.generationID)
			purge := f.startDrainPurge(p)
			if !f.waitForQueryLockWait(t, "DELETE FROM ingestion_scopes%", 30*time.Second) {
				t.Fatal("the purge never queued in its cascade behind the held documents rows")
			}
			time.Sleep(delay)
			started := time.Now()
			report, err := indexretention.Drain(f.ctx, f.database,
				indexretention.Generation{ScopeID: p.scopeID, GenerationID: p.generationID}, unbounded())
			elapsed := time.Since(started)
			requireNoDeadlock(t, "the drain", err)
			if err != nil {
				t.Fatalf("Drain() error = %v", err)
			}
			if order.generationsFirst {
				if report.Outcome != indexretention.OutcomeRowsHeld || report.Drained() || report.Rows() != 0 {
					t.Fatalf("report = %+v, want rows_held with nothing deleted while the purge holds the generation row", report)
				}
			} else if report.Outcome != indexretention.OutcomeRowsHeld || report.Drained() ||
				report.DocumentsDeleted != 0 || report.StatsDeleted != 0 || report.TermsDeleted != purgeFirstTerms {
				t.Fatalf("report = %+v, want rows_held, not drained, with only the %d terms rows deleted: the purge has not reached the generation row, so the drain deletes the terms it can lock and meets the held documents rows", report, purgeFirstTerms)
			}
			if elapsed > heldWaitBudget {
				t.Fatalf("drain took %s, want under %s: it waited for the generation row or a search row", elapsed, heldWaitBudget)
			}
			t.Logf("drain against the parked purge ended %s in %s (purge queued %s earlier)",
				report.Outcome, elapsed.Round(time.Millisecond), delay)

			release()
			requireDrainPurgeCompleted(t, waitForDrainPurge(t, purge), p)
			f.requirePurgeGenerationGone(t, p)
		})
	}

	for _, delay := range delays {
		t.Run(fmt.Sprintf("batch first, purge arrives %s later", delay), func(t *testing.T) {
			p := f.seedDrainPurgeScope(t, fmt.Sprintf("bf%d", delay.Milliseconds()))
			f.seedDrainPurgeIndex(t, p, 4500, 10)

			parked := make(chan struct{})
			resume := make(chan struct{})
			var parkOnce, resumeOnce sync.Once
			releaseDrain := func() { resumeOnce.Do(func() { close(resume) }) }
			defer releaseDrain()
			budget := unbounded()
			indexretention.SetBeforeInvalidate(budget, func() {
				parking := false
				parkOnce.Do(func() { parking = true; close(parked) })
				if parking {
					<-resume
				}
			})
			type drainResult struct {
				report indexretention.Report
				err    error
			}
			drained := make(chan drainResult, 1)
			go func() {
				ctx, cancel := context.WithTimeout(f.ctx, 90*time.Second)
				defer cancel()
				report, err := indexretention.Drain(ctx, f.database,
					indexretention.Generation{ScopeID: p.scopeID, GenerationID: p.generationID}, budget)
				drained <- drainResult{report, err}
			}()
			select {
			case <-parked:
			case <-time.After(30 * time.Second):
				t.Fatal("the drain never parked inside its first batch transaction")
			}
			purge := f.startDrainPurge(p)
			if !f.waitForQueryLockWait(t, "DELETE FROM ingestion_scopes%", 30*time.Second) {
				t.Fatal("the purge never queued in its cascade behind the rows the parked batch holds")
			}
			time.Sleep(delay)
			releaseDrain()

			var got drainResult
			select {
			case got = <-drained:
			case <-time.After(60 * time.Second):
				t.Fatal("the drain did not finish")
			}
			requireNoDeadlock(t, "the drain", got.err)
			if got.err != nil {
				t.Fatalf("Drain() error = %v", got.err)
			}
			t.Logf("drain resumed with the purge queued behind its parked batch ended %s after deleting %d rows (resumed %s after the purge queued)",
				got.report.Outcome, got.report.Rows(), delay)
			requireDrainPurgeCompleted(t, waitForDrainPurge(t, purge), p)
			f.requirePurgeGenerationGone(t, p)
		})
	}
}

// walBytesPattern reads the byte count from an EXPLAIN WAL summary line
// (the fpi count is omitted when no full-page image was written).
var walBytesPattern = regexp.MustCompile(`WAL: records=\d+(?: fpi=\d+)? bytes=(\d+)`)

// TestDrainBatchPlanIsWaitFreeLive records the shipped batch statements'
// plans and WAL cost on this PostgreSQL (#10855 evidence): each page must
// lock its rows (LockRows over the keyset scan), and the log carries the
// EXPLAIN (ANALYZE, BUFFERS, WAL) output and WAL bytes per deleted row.
func TestDrainBatchPlanIsWaitFreeLive(t *testing.T) {
	f := openLiveFixture(t)
	f.seedIndex(t, f.old, 2500, 10)
	// Seed statistics are stale until analyzed; analyze so the plans below
	// reflect steady-state Tid Scan execution, not the empty-table estimate.
	f.exec(t, `ANALYZE eshu_search_index_terms, eshu_search_index_documents`)

	for _, tc := range []struct {
		name  string
		query string
		args  []any
		rows  int64 // rows the page deletes
	}{
		{"terms", indexretention.DeleteTermsBatchQuery, []any{f.scope, f.old, "", "", indexretention.BatchRows}, indexretention.BatchRows},
		{"documents", indexretention.DeleteDocumentsBatchQuery, []any{f.scope, f.old, "", indexretention.BatchRows}, 2500},
	} {
		tx, err := f.db.BeginTx(f.ctx, nil)
		if err != nil {
			t.Fatalf("%s: begin: %v", tc.name, err)
		}
		rows, err := tx.QueryContext(f.ctx, "EXPLAIN (ANALYZE, BUFFERS, WAL, FORMAT TEXT) "+tc.query, tc.args...)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("%s: explain: %v", tc.name, err)
		}
		var plan strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("%s: scan plan: %v", tc.name, err)
			}
			plan.WriteString(line)
			plan.WriteByte('\n')
		}
		_ = rows.Close()
		_ = tx.Rollback()
		text := plan.String()
		t.Logf("%s batch plan:\n%s", tc.name, text)
		if !strings.Contains(text, "LockRows") {
			t.Fatalf("%s: plan has no LockRows node: the page does not lock its rows", tc.name)
		}
		match := walBytesPattern.FindStringSubmatch(text)
		if match == nil {
			t.Fatalf("%s: plan has no WAL summary line", tc.name)
		}
		var walBytes int64
		if _, err := fmt.Sscan(match[1], &walBytes); err != nil {
			t.Fatalf("%s: parse WAL bytes: %v", tc.name, err)
		}
		t.Logf("%s batch: WAL %d bytes for %d deleted rows = %d bytes/row", tc.name, walBytes, tc.rows, walBytes/tc.rows)
	}
	if terms, documents := f.counts(t, f.old); terms != 25000 || documents != 2500 {
		t.Fatalf("after the rolled-back explains %d terms, %d documents remain, want 25000 and 2500", terms, documents)
	}
}
