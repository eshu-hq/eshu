// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package indexretention

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	retentioncache "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/cache"
)

// Generation names one superseded generation whose search index rows a pass
// pre-deletes. Every statement carries both ids, so a batch can never touch
// a row of another generation of the same scope.
type Generation struct {
	ScopeID      string
	GenerationID string
}

// Outcome is how one generation's pre-delete ended in a pass. The set is
// closed; only OutcomeDrained admits the generation to the locked prune.
type Outcome string

// Pre-delete outcomes.
const (
	// OutcomeDrained: a from-start page of both tables returned no row, so
	// the locked cascade has nothing left to delete for the generation.
	OutcomeDrained Outcome = "drained"
	// OutcomeLockBusy: another pass or a prune transaction holds the
	// generation's advisory lock; this pass leaves it alone.
	OutcomeLockBusy Outcome = "advisory_lock_busy"
	// OutcomeIneligible: for Drain, the generation is no longer a
	// superseded, non-active generation without live work; for SweepOrphan,
	// the generation exists or the scope's active pointer names it. The
	// batch deleted nothing.
	OutcomeIneligible Outcome = "ineligible"
	// OutcomeRowsHeld: another transaction holds rows of the generation (a
	// repository purge cascade, a writer), so the wait-free page skipped
	// them (#10855). Batches that deleted free rows still committed; the
	// generation is not drained and a later pass retries the held rows.
	OutcomeRowsHeld Outcome = "rows_held"
	// OutcomeLockYield: a batch hit lock_timeout or a deadlock and rolled
	// back with nothing applied; a writer holds rows of the generation.
	OutcomeLockYield Outcome = "lock_yield"
	// OutcomeStalled: a page found rows but deleted none of them, so another
	// page would loop on the same rows.
	OutcomeStalled Outcome = "stalled"
	// OutcomeBudget: the pass's row cap or deadline ran out first.
	OutcomeBudget Outcome = "budget_exhausted"
)

// Report is one generation's pre-delete in one pass. Rows deleted by earlier,
// committed batches stay deleted whatever the outcome.
type Report struct {
	Generation
	Outcome          Outcome
	Batches          int // committed batch transactions; a rolled-back attempt is not counted
	TermsDeleted     int64
	DocumentsDeleted int64
	// StatsDeleted counts the generation's eshu_search_index_stats rows the
	// #8231 superseded sweep removed after its terms and documents drained.
	// The pre-delete and orphan sweep never set it: their generations are
	// pruned with their stats row cascading.
	StatsDeleted int64
	// KeysetDuration is the forward keyset walk; SweepDuration is every
	// from-start re-sweep after the first short page, the walk over the dead
	// index entries the keyset pass left behind.
	KeysetDuration time.Duration
	SweepDuration  time.Duration
}

// Drained reports whether the generation may enter the locked prune.
func (r Report) Drained() bool { return r.Outcome == OutcomeDrained }

// Rows is the rows the generation's batches deleted in this pass.
func (r Report) Rows() int64 { return r.TermsDeleted + r.DocumentsDeleted + r.StatsDeleted }

// Budget bounds one pass's pre-delete across generations: the rows it may
// delete and the wall-clock deadline. The first batch of a pass always runs,
// so every pass makes progress on its oldest generation. A Budget is not safe
// for concurrent use; one pass drains its generations one after another.
type Budget struct {
	// RowCap is the most rows the pass deletes before it stops starting
	// batches. Zero or less stops after the first batch.
	RowCap int64
	// Deadline stops the pass from starting a batch at or after it. The zero
	// time means no deadline.
	Deadline time.Time

	rows int64
	// batches counts every batch attempt, rolled back or committed, so the
	// first-batch allowance in Exhausted is spent once per pass; committed
	// counts only the batches that committed (#8276 review).
	batches   int
	committed int
	// afterBatch, set only by tests, runs after each batch attempt.
	afterBatch func()
	// beforeInvalidate, set only by tests, runs inside a mutating batch
	// transaction after its page delete and before its cache invalidation,
	// while the batch still holds the generation row and its deleted rows.
	beforeInvalidate func()
	// onBatch, set only by the #8231 superseded pass, runs after each
	// committed batch with the context, the generation, the table label,
	// and the rows the batch deleted, so the sweep logs one line per batch.
	// The pre-delete and orphan passes leave it nil and log per generation.
	onBatch func(context.Context, Generation, string, int64)
}

// Batches is the batch transactions the pass committed so far. A busy lock,
// an ineligible generation or a lock yield rolls back and is not counted.
func (b *Budget) Batches() int { return b.committed }

// Rows is the rows the pass deleted so far.
func (b *Budget) Rows() int64 { return b.rows }

// Exhausted reports whether the pass may start no further batch.
func (b *Budget) Exhausted(now time.Time) bool {
	if b.batches == 0 {
		return false
	}
	return b.rows >= b.RowCap || (!b.Deadline.IsZero() && !now.Before(b.Deadline))
}

// cursor is a keyset position; the zero value is the start of the keyspace.
type cursor struct{ first, second string }

// table is one search index table the pre-delete drains, in drain order.
type table struct {
	// label is the table's metric label, reported to the budget's onBatch
	// hook with each committed batch. The pre-delete and orphan table sets
	// leave it empty: their passes never set the hook.
	label string
	query string
	args  func(Generation, cursor) []any
	// probe and probeArgs are the table's held probe (#10855): after a short
	// page, whether a row of the generation still exists at or after the
	// batch's cursor. They take the batch's page arguments without the bound.
	probe     string
	probeArgs func(Generation, cursor) []any
	// add charges deleted rows to the report's counter for the table.
	add func(*Report, int64)
}

// tableSet builds the drain order (terms, then documents) for one pair of
// batch statements that share the termsBatchBody and documentsBatchBody
// argument shapes.
func tableSet(termsQuery, documentsQuery string) [2]table {
	return [2]table{
		{
			query: termsQuery,
			args: func(g Generation, c cursor) []any {
				return []any{g.ScopeID, g.GenerationID, c.first, c.second, BatchRows}
			},
			probe: termsHeldProbeQuery,
			probeArgs: func(g Generation, c cursor) []any {
				return []any{g.ScopeID, g.GenerationID, c.first, c.second}
			},
			add: func(r *Report, n int64) { r.TermsDeleted += n },
		},
		{
			query: documentsQuery,
			args: func(g Generation, c cursor) []any {
				return []any{g.ScopeID, g.GenerationID, c.first, BatchRows}
			},
			probe: documentsHeldProbeQuery,
			probeArgs: func(g Generation, c cursor) []any {
				return []any{g.ScopeID, g.GenerationID, c.first}
			},
			add: func(r *Report, n int64) { r.DocumentsDeleted += n },
		},
	}
}

// predeleteTables drains a superseded generation; orphanTables drains a
// generation scope_generations no longer holds (#7427 PR2).
var (
	predeleteTables = tableSet(deleteTermsBatchQuery, deleteDocumentsBatchQuery)
	orphanTables    = tableSet(sweepTermsBatchQuery, sweepDocumentsBatchQuery)
)

// batchResult is one committed batch.
type batchResult struct {
	eligible bool
	selected int64
	deleted  int64
	// held reports that the batch's short page skipped rows another
	// transaction holds (#10855): the held probe still found a row of the
	// generation at or after the batch's cursor.
	held bool
	last cursor
}

// Drain pre-deletes one superseded generation's eshu_search_index_terms and
// eshu_search_index_documents rows in committed batch transactions of at
// most BatchRows rows, terms first. Each table walks its primary key forward
// in keyset pages until a page comes back short, then re-sweeps from the
// start of the keyspace until a from-start page returns no row: that re-sweep
// catches a row inserted behind the cursor and pays the dead-index-entry walk
// here, unlocked, instead of under the prune's scope lock. Only then is the
// table drained.
//
// Every batch is its own transaction: it takes the generation's advisory lock
// with pg_try_advisory_xact_lock(LockClass, hashtext(generation_id)), sets a
// lock_timeout below deadlock_timeout (a relation-lock backstop; see
// lockTimeoutSetting), takes FOR KEY SHARE SKIP LOCKED on the generation row
// (so this transaction already holds the lock its cache invalidation needs,
// in the purge cascade's lock order on an upgraded install), and runs one statement that re-checks
// eligibility in its own snapshot and locks its page FOR UPDATE SKIP LOCKED,
// so it never waits for a row lock another transaction holds (#10855). A
// short page is settled by the table's held probe: rows still held elsewhere
// end the drain rows_held, not drained. A busy lock, an ineligible
// generation, a lock yield, a stalled page or a spent budget ends the
// generation's drain with that outcome and a nil error; the caller moves on.
// ctx is checked
// before every batch. An error (a cancelled ctx included) returns the report
// so far with an empty Outcome; a rerun converges because every batch is
// idempotent and committed batches stay deleted.
func Drain(ctx context.Context, database db.Beginner, generation Generation, budget *Budget) (Report, error) {
	return drain(ctx, database, generation, budget, predeleteTables[:])
}

// SweepOrphan is Drain for an orphan generation (#7427 PR2): the same
// committed keyset batches, re-sweep, advisory lock, lock_timeout and budget,
// but each batch deletes only while the (scope_id, generation_id) pair is
// absent from scope_generations and the scope's active pointer does not name
// it, re-checked in the batch's own snapshot. A generation that exists, in
// any status, ends OutcomeIneligible with no row deleted.
func SweepOrphan(ctx context.Context, database db.Beginner, generation Generation, budget *Budget) (Report, error) {
	return drain(ctx, database, generation, budget, orphanTables[:])
}

// drain runs one generation's batches over a table set for Drain,
// SweepOrphan, and the #8231 superseded sweep.
func drain(ctx context.Context, database db.Beginner, generation Generation, budget *Budget, specs []table) (Report, error) {
	report := Report{Generation: generation, Outcome: OutcomeDrained}
	for _, spec := range specs {
		if outcome, err := drainTable(ctx, database, spec, &report, budget); err != nil || outcome != OutcomeDrained {
			report.Outcome = outcome
			return report, err
		}
	}
	return report, nil
}

// drainTable runs one table's keyset walk and re-sweep for Drain.
func drainTable(ctx context.Context, database db.Beginner, spec table, report *Report, budget *Budget) (Outcome, error) {
	var at cursor
	sweeping := false
	for {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("search index pre-delete: %w", err)
		}
		if budget.Exhausted(time.Now()) {
			return OutcomeBudget, nil
		}
		started := time.Now()
		result, outcome, err := runBatch(ctx, database, spec, report.Generation, at, budget.beforeInvalidate)
		if sweeping {
			report.SweepDuration += time.Since(started)
		} else {
			report.KeysetDuration += time.Since(started)
		}
		budget.batches++
		if err != nil {
			return "", err
		}
		if budget.afterBatch != nil {
			budget.afterBatch()
		}
		if outcome != "" {
			return outcome, nil
		}
		report.Batches++ // committed batches only (#8276 review)
		budget.committed++
		spec.add(report, result.deleted)
		budget.rows += result.deleted
		if budget.onBatch != nil {
			budget.onBatch(ctx, report.Generation, spec.label, result.deleted)
		}
		switch {
		case result.held:
			// Rows at or after the cursor are held elsewhere; another page
			// would skip them again. The deleted free rows stay committed
			// and a later pass retries the rest (#10855).
			return OutcomeRowsHeld, nil
		case result.selected >= BatchRows:
			at = result.last
		case at == (cursor{}) && result.selected == 0:
			return OutcomeDrained, nil
		case result.selected > 0 && result.deleted == 0:
			return OutcomeStalled, nil
		default:
			at, sweeping = cursor{}, true
		}
	}
}

// runBatch runs one pre-delete batch transaction. A non-empty outcome means
// the batch applied nothing and the generation's drain ends there.
// beforeInvalidate is a test-only hook invoked inside the transaction after
// a mutating page delete and before the cache invalidation; pass nil outside
// tests.
func runBatch(ctx context.Context, database db.Beginner, spec table, generation Generation, at cursor, beforeInvalidate func()) (result batchResult, outcome Outcome, err error) {
	tx, err := database.Begin(ctx)
	if err != nil {
		return result, "", fmt.Errorf("search index pre-delete: begin: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(ctx, setLockTimeoutQuery, lockTimeoutSetting); err != nil {
		return result, "", fmt.Errorf("search index pre-delete: set lock_timeout: %w", err)
	}
	locked, err := queryBool(ctx, tx, tryLockQuery, generation.GenerationID)
	if err != nil {
		return result, "", fmt.Errorf("search index pre-delete: try lock: %w", err)
	}
	if !locked {
		return result, OutcomeLockBusy, nil
	}
	if held, err := lockGenerationRow(ctx, tx, generation.GenerationID); err != nil {
		if isLockYield(err) {
			return result, OutcomeLockYield, nil
		}
		return result, "", fmt.Errorf("search index pre-delete: %w", err)
	} else if held {
		return result, OutcomeRowsHeld, nil
	}
	rows, err := tx.QueryContext(ctx, spec.query, spec.args(generation, at)...)
	if err != nil {
		if isLockYield(err) {
			return result, OutcomeLockYield, nil
		}
		return result, "", fmt.Errorf("search index pre-delete: batch: %w", err)
	}
	if err := scanBatch(rows, &result); err != nil {
		if isLockYield(err) {
			return result, OutcomeLockYield, nil
		}
		return result, "", fmt.Errorf("search index pre-delete: batch: %w", err)
	}
	if !result.eligible {
		return result, OutcomeIneligible, nil
	}
	if result.selected < BatchRows {
		// A short page may be short because the wait-free page skipped rows
		// another transaction holds. Settle it before committing, in this
		// transaction, so the walk never reads held rows as drained (#10855).
		held, err := queryBool(ctx, tx, spec.probe, spec.probeArgs(generation, at)...)
		if err != nil {
			if isLockYield(err) {
				return result, OutcomeLockYield, nil
			}
			return result, "", fmt.Errorf("search index pre-delete: held probe: %w", err)
		}
		result.held = held
	}
	if result.deleted > 0 {
		if beforeInvalidate != nil {
			beforeInvalidate()
		}
		if err := retentioncache.Invalidate(ctx, tx, generation.GenerationID); err != nil {
			if isLockYield(err) {
				return result, OutcomeLockYield, nil
			}
			return result, "", fmt.Errorf("search index pre-delete: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return result, "", fmt.Errorf("search index pre-delete: commit: %w", err)
	}
	committed = true
	return result, "", nil
}

// scanBatch reads the batch statement's single result row.
func scanBatch(rows db.Rows, result *batchResult) error {
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return errors.New("batch returned no row")
	}
	if err := rows.Scan(&result.eligible, &result.selected, &result.deleted, &result.last.first, &result.last.second); err != nil {
		return err
	}
	return rows.Err()
}

// lockGenerationRow takes the batch transaction's FOR KEY SHARE lock on the
// generation row without waiting (#10855; see generationRowLockQuery) and
// reports whether another transaction holds that row exclusively, so the
// batch must end rows_held before it deletes anything. A missing generation
// row is not held: the batch statement's eligibility re-check decides. The
// only wait left is a relation-level lock on scope_generations, which
// lock_timeout bounds and the caller reports as a lock yield.
func lockGenerationRow(ctx context.Context, tx db.Queryer, generationID string) (held bool, err error) {
	rows, err := tx.QueryContext(ctx, generationRowLockQuery, generationID)
	if err != nil {
		return false, fmt.Errorf("generation row lock: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var exists, locked bool
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, fmt.Errorf("generation row lock: %w", err)
		}
		return false, errors.New("generation row lock returned no row")
	}
	if err := rows.Scan(&exists, &locked); err != nil {
		return false, fmt.Errorf("generation row lock: %w", err)
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("generation row lock: %w", err)
	}
	return exists && !locked, nil
}

// queryBool reads one boolean column from a single-row query.
func queryBool(ctx context.Context, q db.Queryer, query string, args ...any) (bool, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	var value bool
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, err
		}
		return false, errors.New("query returned no row")
	}
	if err := rows.Scan(&value); err != nil {
		return false, err
	}
	return value, rows.Err()
}

// isLockYield reports the errors that mean another session holds rows the
// batch needs: lock_timeout expiry or a detected deadlock. Both roll the
// batch back with nothing applied.
func isLockYield(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Code == "55P03" || pgErr.Code == "40P01"
}
