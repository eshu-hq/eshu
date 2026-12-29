// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"

	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
)

// padQueueFakeRow widens a staged fake row to the column count the query
// scans, sharing the fixtures.PadQueueFakeRow rule so older fixtures keep
// exercising the behavior they were written for.
func padQueueFakeRow(destCount int, row []any) []any {
	return fixtures.PadQueueFakeRow(row, destCount)
}

type generationRetentionFakeDB struct {
	candidateRows [][]any
	countRows     [][]any
	// missingKeyIndexes answers the key-index precondition query: the names
	// of the #7279 key indexes the fake database reports missing or invalid.
	missingKeyIndexes []string
	// recountRows, when set, answers every row-count query after the first:
	// the recount the store issues after a row-limit skip.
	recountRows [][]any
	countCalls  int
	// ledgerCountRows answers the changed-since ledger row-count statement
	// (generation_id, table, count); ledgerDeleted is the ledger prune's
	// result row (links, deltas, buckets, activations). Both default to none.
	ledgerCountRows [][]any
	ledgerDeleted   []any
	// ledgerRecountRows, when set, answers every ledger count after the
	// first, as recountRows does for the main count.
	ledgerRecountRows [][]any
	ledgerCountCalls  int
	// ledgerCountScripts, when set, answers ledger count call i with entry i
	// (the last entry repeats), for fixtures whose recounts differ per round.
	ledgerCountScripts [][][]any
	// targetedLockMiss makes the targeted candidate lock query return no row,
	// as when another session holds the candidate after the selection's
	// savepoint rollback.
	targetedLockMiss bool
	// targetedLockRows, when set, answers the targeted lock with exactly
	// these candidate rows, so a test can drop one member of the set while
	// keeping the rest (a partial re-lock miss).
	targetedLockRows [][]any
	// workLockBusyIDs names generations whose fact_work_items row the fake
	// reports as locked by another session: the lock-and-recheck statement
	// (FOR UPDATE NOWAIT) answers SQLSTATE 55P03 for any call whose $1
	// generation list intersects this set, so a test can prove the
	// work_lock_busy deferral on both the single-candidate drop and the
	// multi-candidate per-item fallback.
	workLockBusyIDs []string
	// prescreenRows answers the own-fact pre-screen (generation_id,
	// own_facts); generations missing from it count as zero, as in the
	// store. Tests that need no pre-screened generation leave it unset.
	prescreenRows  [][]any
	prescreenCalls int
	// prescreenScripts answers the own-fact pre-screen call i with entry i
	// (the last entry repeats), so a test can change own facts between the
	// predrain read and the selection; when unset every call answers
	// prescreenRows.
	prescreenScripts [][][]any
	// orphanRepos answers the infra orphan repository list (one repo_id per
	// row). When unset the fake reports one repository, so the prune's
	// orphan delete runs exactly as before and positional exec scripts are
	// unchanged; tests that pin the delete's scope set it explicitly.
	orphanRepos []string
	// predrainLockScripts answers the chunk predrain batch lock call i with
	// entry i (the last entry repeats), so a test can flip eligibility
	// mid-drain; when unset the fake locks the requested generations from
	// the candidate rows exactly like the targeted re-lock.
	predrainLockScripts [][][]any
	predrainLockCalls   int
	// chunkPageRows answers the over-limit chunk page (fact_id, fact_kind,
	// is_tombstone, repo_id, relative_path, entity_id). chunkFilePrune and
	// chunkEntityPrune answer the chunk content prunes with one count row
	// each ([references, files] and [entities]); both default to zero.
	chunkPageRows    [][]any
	chunkFilePrune   []any
	chunkEntityPrune []any
	// chunkPageScripts answers the chunk page call i with entry i (the last
	// entry repeats), so a test can script shrinking pages; when unset
	// every call answers chunkPageRows.
	chunkPageScripts [][][]any
	chunkPageCalls   int
	// chunkDeleteFactsErr, when set, fails the next over-limit chunk fact
	// delete with that error (single-shot: cleared on use), so a test can
	// prove a lock_timeout mid-drain stops the drain instead of the pass.
	chunkDeleteFactsErr error
	execResults         []sql.Result
	queries             []fake.QueryCall
	execs               []fake.ExecCall
	// statements records every statement in the order the transaction issued
	// it, reads and writes together, including the transaction-local setting
	// statement that execs and execResults deliberately skip so the positional
	// exec scripts stay aligned with the retention deletes.
	statements []string
	// factKeyRows answers the #7420 key sidecar deletes by table name, and
	// factKeyExecs records them; they bypass the positional exec scripts.
	factKeyRows  map[string]int64
	factKeyExecs []fake.ExecCall
	// predeleteStatements records the #7427 search index pre-delete's
	// statements (the key-index check, the candidate read, its batch
	// transactions and
	// the prune transaction's per-generation try-lock) apart from statements,
	// so the prune transaction's positional scripts and order assertions are
	// unchanged. Every batch answers as eligible and empty (drained) unless
	// predeleteBatchRows supplies rows, answered in order.
	predeleteStatements []string
	predeleteBatchRows  [][]any
	// predeleteLockBusy names generations whose advisory lock the fake
	// reports as held by another session.
	predeleteLockBusy []string
	// predeleteBatchDelay makes every pre-delete batch statement take this
	// long, so a test can tell pre-delete time from prune time.
	predeleteBatchDelay time.Duration
	// expiredBlockedRows answers the #7585 PR2 expired-generations report:
	// one row per fixture superseded generation (scope id, generation id,
	// superseded at, is-active, live work, retrying work, uncovered,
	// delta-protected). The fake filters by the report's ceiling cutoff
	// arg ($1, strict `superseded_at < cutoff`) and caps at its limit arg
	// ($2), as the live statement does.
	expiredBlockedRows [][]any
	// expiredBlockedErr, when set, fails the #7585 PR3 report read so
	// telemetry failure-path tests can prove the failure signal.
	expiredBlockedErr error
}

// isSearchIndexPredeleteStatement reports whether a statement belongs to the
// #7427 pre-delete rather than to the prune transaction's own scripts.
func isSearchIndexPredeleteStatement(query string) bool {
	return strings.Contains(query, generationRetentionSearchIndexReadMarker) ||
		strings.Contains(query, "pre-delete batch") ||
		strings.Contains(query, "generation row key-share lock") ||
		strings.Contains(query, "held probe") ||
		strings.Contains(query, "pg_try_advisory_xact_lock(7427") ||
		strings.HasPrefix(query, "SELECT set_config('lock_timeout'")
}

// answerSearchIndexPredelete answers one pre-delete statement.
func (database *generationRetentionFakeDB) answerSearchIndexPredelete(query string, args []any) (db.Rows, error) {
	database.predeleteStatements = append(database.predeleteStatements, query)
	switch {
	case strings.Contains(query, "ranked_superseded_generations"):
		return &fake.Rows{Data: generationRetentionCandidateFakeRows(database.candidateRows, args), Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "search index generation try-lock"):
		ids, _ := args[0].([]string)
		locked := make([][]any, 0, len(ids))
		for _, id := range ids {
			if !slices.Contains(database.predeleteLockBusy, id) {
				locked = append(locked, []any{id})
			}
		}
		return &fake.Rows{Data: locked, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "pg_try_advisory_xact_lock(7427"):
		id, _ := args[0].(string)
		return &fake.Rows{Data: [][]any{{!slices.Contains(database.predeleteLockBusy, id)}}, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "generation row key-share lock"):
		// #10855: the generation row exists and its key-share lock is free;
		// predeleteLockBusy generations never reach it (the try lock above).
		return &fake.Rows{Data: [][]any{{true, true}}, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "held probe"):
		// #10855: no row of the generation is held elsewhere.
		return &fake.Rows{Data: [][]any{{false}}, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "pre-delete batch"):
		time.Sleep(database.predeleteBatchDelay)
		if len(database.predeleteBatchRows) > 0 {
			row := database.predeleteBatchRows[0]
			database.predeleteBatchRows = database.predeleteBatchRows[1:]
			return &fake.Rows{Data: [][]any{row}, Adapt: padQueueFakeRow}, nil
		}
		return &fake.Rows{Data: [][]any{{true, int64(0), int64(0), "", ""}}, Adapt: padQueueFakeRow}, nil
	}
	return nil, sql.ErrNoRows
}

func (database *generationRetentionFakeDB) Begin(context.Context) (db.Transaction, error) {
	return &generationRetentionFakeTx{database: database}, nil
}

func (database *generationRetentionFakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, sql.ErrConnDone
}

// QueryContext answers the statement the store issues on the pool, outside
// any transaction: the #7427 pre-delete's key-index check, recorded in
// predeleteStatements only.
func (database *generationRetentionFakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	database.predeleteStatements = append(database.predeleteStatements, query)
	switch {
	case strings.Contains(query, "generation_retention_key_indexes"):
		rows := make([][]any, 0, len(database.missingKeyIndexes))
		for _, name := range database.missingKeyIndexes {
			rows = append(rows, []any{name})
		}
		return &fake.Rows{Data: rows, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, generationRetentionExpiredReportMarker):
		if database.expiredBlockedErr != nil {
			return nil, database.expiredBlockedErr
		}
		return &fake.Rows{Data: filterGenerationRetentionExpiredRows(database.expiredBlockedRows, args), Adapt: padQueueFakeRow}, nil
	}
	return nil, sql.ErrConnDone
}

// filterGenerationRetentionPrescreenRows answers an own-fact pre-screen
// with only the requested generations' rows, as the real statement does.
func filterGenerationRetentionPrescreenRows(rows [][]any, args []any) [][]any {
	if len(args) == 0 {
		return rows
	}
	ids, _ := args[0].([]string)
	matched := make([][]any, 0, len(rows))
	for _, row := range rows {
		if id, _ := row[0].(string); slices.Contains(ids, id) {
			matched = append(matched, row)
		}
	}
	return matched
}

// filterGenerationRetentionExpiredRows answers the expired-generations
// report the way the live statement does: only fixture rows strictly older
// than the ceiling cutoff arg ($1) are returned, oldest first, capped at
// the limit arg ($2).
func filterGenerationRetentionExpiredRows(rows [][]any, args []any) [][]any {
	if len(args) == 0 {
		return nil
	}
	cutoff, ok := args[0].(time.Time)
	if !ok {
		return nil
	}
	limit := len(rows)
	if len(args) >= 2 {
		if queryLimit, ok := args[1].(int); ok && queryLimit >= 0 && queryLimit < limit {
			limit = queryLimit
		}
	}
	filtered := make([][]any, 0, len(rows))
	for _, row := range rows {
		supersededAt, ok := row[2].(time.Time)
		if !ok || !supersededAt.Before(cutoff) {
			continue
		}
		filtered = append(filtered, row)
	}
	// Mirror the live statement's ORDER BY superseded_at ASC,
	// generation_id ASC before the LIMIT cap, so the oldest rows win.
	slices.SortFunc(filtered, func(a, b []any) int {
		aTime, aOK := a[2].(time.Time)
		bTime, bOK := b[2].(time.Time)
		if aOK && bOK {
			if c := aTime.Compare(bTime); c != 0 {
				return c
			}
		}
		aID, _ := a[1].(string)
		bID, _ := b[1].(string)
		return strings.Compare(aID, bID)
	})
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return filtered
}

type generationRetentionFakeTx struct {
	database *generationRetentionFakeDB
}

func (tx *generationRetentionFakeTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	if isSearchIndexPredeleteStatement(query) {
		return tx.database.answerSearchIndexPredelete(query, args)
	}
	if strings.HasPrefix(query, statements.RowCountCacheMarkerRead) ||
		strings.HasPrefix(query, statements.RowCountCacheMarkerLiveContentFlags) {
		return &fake.Rows{}, nil
	}
	tx.database.queries = append(tx.database.queries, fake.QueryCall{Query: query, Args: args})
	tx.database.statements = append(tx.database.statements, query)
	switch {
	case strings.Contains(query, "generation_retention_key_indexes"):
		rows := make([][]any, 0, len(tx.database.missingKeyIndexes))
		for _, name := range tx.database.missingKeyIndexes {
			rows = append(rows, []any{name})
		}
		return &fake.Rows{Data: rows, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "ranked_superseded_generations"):
		return &fake.Rows{Data: generationRetentionCandidateFakeRows(tx.database.candidateRows, args), Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "generation_retention_row_counts"):
		tx.database.countCalls++
		rows := tx.database.countRows
		if tx.database.countCalls > 1 && tx.database.recountRows != nil {
			rows = tx.database.recountRows
		}
		return &fake.Rows{Data: generationRetentionCountFakeRows(rows, args), Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "retention: chunk predrain batch lock"):
		// The predrain batch lock carries the targeted lock's marker as
		// the query it weakens, so this case stays first.
		if scripts := tx.database.predrainLockScripts; len(scripts) > 0 {
			call := min(tx.database.predrainLockCalls, len(scripts)-1)
			tx.database.predrainLockCalls++
			return &fake.Rows{Data: scripts[call], Adapt: padQueueFakeRow}, nil
		}
		if len(args) < 5 {
			return &fake.Rows{}, nil
		}
		ids, _ := args[4].([]string)
		locked := make([][]any, 0, len(ids))
		for _, row := range tx.database.candidateRows {
			if id, _ := row[1].(string); slices.Contains(ids, id) {
				locked = append(locked, row)
			}
		}
		return &fake.Rows{Data: locked, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, statements.LockAndRecheckCandidateWorkMarker):
		if len(args) > 0 {
			if ids, ok := args[0].([]string); ok {
				for _, id := range ids {
					if slices.Contains(tx.database.workLockBusyIDs, id) {
						return nil, &pgconn.PgError{Code: "55P03", Message: "canceling statement due to lock timeout"}
					}
				}
			}
		}
		return &fake.Rows{}, nil
	case strings.Contains(query, "retention: targeted candidate lock"):
		if tx.database.targetedLockMiss {
			return &fake.Rows{}, nil
		}
		if rows := tx.database.targetedLockRows; rows != nil {
			return &fake.Rows{Data: rows, Adapt: padQueueFakeRow}, nil
		}
		if len(args) < 5 {
			return &fake.Rows{}, nil
		}
		ids, _ := args[4].([]string)
		locked := make([][]any, 0, len(ids))
		for _, row := range tx.database.candidateRows {
			if id, _ := row[1].(string); slices.Contains(ids, id) {
				locked = append(locked, row)
			}
		}
		return &fake.Rows{Data: locked, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "retention: over-limit chunk page"):
		if scripts := tx.database.chunkPageScripts; len(scripts) > 0 {
			call := min(tx.database.chunkPageCalls, len(scripts)-1)
			tx.database.chunkPageCalls++
			return &fake.Rows{Data: scripts[call], Adapt: padQueueFakeRow}, nil
		}
		return &fake.Rows{Data: tx.database.chunkPageRows, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "retention: over-limit chunk file prune"):
		prune := tx.database.chunkFilePrune
		if prune == nil {
			prune = []any{int64(0), int64(0), int64(0)}
		}
		return &fake.Rows{Data: [][]any{prune}, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "retention: over-limit chunk entity prune"):
		prune := tx.database.chunkEntityPrune
		if prune == nil {
			prune = []any{int64(0)}
		}
		return &fake.Rows{Data: [][]any{prune}, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "retention: orphan repository list"):
		repos := tx.database.orphanRepos
		if repos == nil {
			repos = []string{"orphan-repo"}
		}
		rows := make([][]any, 0, len(repos))
		for _, repo := range repos {
			rows = append(rows, []any{repo})
		}
		return &fake.Rows{Data: rows, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "retention: own-fact pre-screen"):
		if scripts := tx.database.prescreenScripts; len(scripts) > 0 {
			call := min(tx.database.prescreenCalls, len(scripts)-1)
			tx.database.prescreenCalls++
			rows := filterGenerationRetentionPrescreenRows(scripts[call], args)
			return &fake.Rows{Data: rows, Adapt: padQueueFakeRow}, nil
		}
		tx.database.prescreenCalls++
		if len(args) == 0 {
			return &fake.Rows{Data: tx.database.prescreenRows, Adapt: padQueueFakeRow}, nil
		}
		return &fake.Rows{Data: filterGenerationRetentionPrescreenRows(tx.database.prescreenRows, args), Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "del_activations"):
		deleted := tx.database.ledgerDeleted
		if deleted == nil {
			deleted = []any{int64(0), int64(0), int64(0), int64(0)}
		}
		// The expected counts equal the deleted ones: no concurrent writer.
		row := append(append([]any{}, deleted...), deleted[0], deleted[1], deleted[2])
		return &fake.Rows{Data: [][]any{row}, Adapt: padQueueFakeRow}, nil
	case strings.Contains(query, "doomed AS MATERIALIZED"):
		// The ledger count takes (scope ids, generation ids); filter on the
		// generation ids.
		if len(args) < 2 {
			return nil, sql.ErrNoRows
		}
		tx.database.ledgerCountCalls++
		rows := tx.database.ledgerCountRows
		if tx.database.ledgerCountCalls > 1 && tx.database.ledgerRecountRows != nil {
			rows = tx.database.ledgerRecountRows
		}
		if scripts := tx.database.ledgerCountScripts; len(scripts) > 0 {
			rows = scripts[min(tx.database.ledgerCountCalls, len(scripts))-1]
		}
		return &fake.Rows{Data: generationRetentionCountFakeRows(rows, args[1:]), Adapt: padQueueFakeRow}, nil
	default:
		return nil, sql.ErrNoRows
	}
}

// generationRetentionCountFakeRows answers only for the generation ids the
// row-count query was given, as the real statement does.
func generationRetentionCountFakeRows(rows [][]any, args []any) [][]any {
	if len(args) == 0 {
		return rows
	}
	ids, ok := args[0].([]string)
	if !ok {
		return rows
	}
	filtered := make([][]any, 0, len(rows))
	for _, row := range rows {
		if generationID, _ := row[0].(string); slices.Contains(ids, generationID) {
			filtered = append(filtered, row)
		}
	}
	return filtered
}

func generationRetentionCandidateFakeRows(rows [][]any, args []any) [][]any {
	limit := len(rows)
	if len(args) >= 3 {
		if queryLimit, ok := args[2].(int); ok && queryLimit >= 0 && queryLimit < limit {
			limit = queryLimit
		}
	}
	if len(args) < 4 {
		return rows[:limit]
	}
	excluded, ok := args[3].([]string)
	if !ok || len(excluded) == 0 {
		return rows[:limit]
	}
	excludedSet := make(map[string]struct{}, len(excluded))
	for _, generationID := range excluded {
		excludedSet[generationID] = struct{}{}
	}
	filtered := make([][]any, 0, len(rows))
	for _, row := range rows {
		generationID, _ := row[1].(string)
		if _, ok := excludedSet[generationID]; ok {
			continue
		}
		filtered = append(filtered, row)
		if len(filtered) >= limit {
			break
		}
	}
	return filtered
}

func (tx *generationRetentionFakeTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	if isSearchIndexPredeleteStatement(query) {
		tx.database.predeleteStatements = append(tx.database.predeleteStatements, query)
		return fake.Result{}, nil
	}
	if strings.HasPrefix(query, statements.RowCountCacheMarkerSetLockTimeout) ||
		strings.HasPrefix(query, statements.RowCountCacheMarkerEnsureEpochs) ||
		strings.HasPrefix(query, statements.RowCountCacheMarkerUpsert) ||
		strings.HasPrefix(query, statements.RowCountCacheMarkerInvalidate) {
		return fake.Result{}, nil
	}
	tx.database.statements = append(tx.database.statements, query)
	// Transaction-local settings and savepoints are recorded in statements
	// but skip the positional exec scripts, which follow the deletes.
	for _, prefix := range []string{"SET LOCAL ", "SAVEPOINT ", "RELEASE SAVEPOINT ", "ROLLBACK TO SAVEPOINT "} {
		if strings.HasPrefix(query, prefix) {
			return fake.Result{}, nil
		}
	}
	if strings.Contains(query, "retention: over-limit chunk fact delete") && tx.database.chunkDeleteFactsErr != nil {
		err := tx.database.chunkDeleteFactsErr
		tx.database.chunkDeleteFactsErr = nil
		return nil, err
	}
	if strings.HasPrefix(query, fenceFailedGenerationForPredrainMarker) {
		return fake.Result{}, nil
	}
	if strings.Contains(query, "retention: over-limit chunk supports delete") {
		return fakeRowsAffected{}, nil
	}
	if strings.HasPrefix(query, factkeys.DeleteMarker) {
		tx.database.factKeyExecs = append(tx.database.factKeyExecs, fake.ExecCall{Query: query, Args: args})
		for table, rows := range tx.database.factKeyRows {
			if strings.Contains(query, "DELETE FROM "+table+"\n") {
				return fakeRowsAffected{n: rows}, nil
			}
		}
		return fakeRowsAffected{}, nil
	}
	tx.database.execs = append(tx.database.execs, fake.ExecCall{Query: query, Args: args})
	if len(tx.database.execResults) == 0 {
		return fake.Result{}, nil
	}
	result := tx.database.execResults[0]
	tx.database.execResults = tx.database.execResults[1:]
	return result, nil
}

func (tx *generationRetentionFakeTx) Commit() error { return nil }

func (tx *generationRetentionFakeTx) Rollback() error { return nil }

type fakeRowsAffected struct {
	n int64
}

func (r fakeRowsAffected) LastInsertId() (int64, error) { return 0, nil }

func (r fakeRowsAffected) RowsAffected() (int64, error) { return r.n, nil }
