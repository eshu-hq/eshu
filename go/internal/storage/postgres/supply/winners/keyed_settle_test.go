// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var (
	errSettleUnscriptedQuery = errors.New("unscripted settle query")
	errSettleScanArity       = errors.New("settle scan arity mismatch")
	errSettleScanType        = errors.New("settle scan unsupported destination")
)

// TestWinnersDirtyKeyOrderClauseIsExact pins the rendered lock order byte
// for byte: permuting or dropping one sort column must fail here, not pass
// a substring census.
func TestWinnersDirtyKeyOrderClauseIsExact(t *testing.T) {
	t.Parallel()

	want := "c.kind, c.package_id, c.repository_id, c.subject_digest, c.c0, " +
		"c.advisory_id, c.scope_id, c.generation_id, c.seq"
	if got := winnersDirtyKeyOrderClause("c"); got != want {
		t.Errorf("winnersDirtyKeyOrderClause(c) = %q, want %q", got, want)
	}
}

// TestWinnersDrainStatementsLockKeysInOrder pins arbiter verdict R2 for
// eshu-hq/eshu#10827: every multi-row dirty-log accessor takes locks in one
// total order over the conflict key. Both drain statements lock the admitted
// rows ordered by the full conflict key (kind, fact five-tuple, scope pair,
// seq tiebreak) with FOR UPDATE, recheck the admitted dirty_version after
// locking (a concurrent re-mark stays queued), and tally version sums, not
// row counts.
func TestWinnersDrainStatementsLockKeysInOrder(t *testing.T) {
	t.Parallel()

	for name, statement := range map[string]string{
		"applied": deleteWinnersKeyedAppliedDirtySQL,
		"all":     deleteWinnersKeyedAllDirtySQL,
	} {
		for _, want := range []string{
			"FOR UPDATE",
			"ORDER BY",
			"dirty_version",
			"sum(dirty_version)",
			"kind",
			"package_id",
			"repository_id",
			"subject_digest",
			"c0",
			"advisory_id",
			"scope_id",
			"generation_id",
		} {
			if !strings.Contains(statement, want) {
				t.Errorf("%s drain statement does not contain %q", name, want)
			}
		}
	}
}

// TestWinnersConvertRemainderIsKeyOrderedUpsert pins the R2 convert path: a
// partially applied scope row's remainder becomes fact rows through a
// K-ordered upsert (a concurrent writer may have marked the same key while
// the tick ran) before the lock/delete, so conversion never violates the
// versioned unique indexes.
func TestWinnersConvertRemainderIsKeyOrderedUpsert(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"ON CONFLICT",
		"DO UPDATE",
		"dirty_version",
		"ORDER BY si.package_id, si.repository_id, si.subject_digest, si.c0, si.advisory_id",
	} {
		if !strings.Contains(convertWinnersKeyedScopeRemainderSQL, want) {
			t.Errorf("convert scope remainder statement does not contain %q", want)
		}
	}
	// One statement may propose each conflict key only once: the SELECT arm
	// must collapse one identifier arriving under two scope-row sources by
	// grouping on the key, never DISTINCT over (source, key).
	if !strings.Contains(convertWinnersKeyedScopeRemainderSelectSQL, "MIN(c.source)") {
		t.Error("convert SELECT arm does not pick the converted source deterministically via MIN(c.source)")
	}
	if !strings.Contains(convertWinnersKeyedScopeRemainderSelectSQL, "GROUP BY si.package_id") {
		t.Error("convert SELECT arm does not group by the conflict key; a mixed-source remainder would propose one key twice")
	}
	if strings.Contains(convertWinnersKeyedScopeRemainderSelectSQL, "DISTINCT") {
		t.Error("convert SELECT arm still carries DISTINCT; grouping by the conflict key owns dedup")
	}
}

// TestWinnersConsumedTempCarriesDirtyVersion pins that the admitted window
// carries each row's dirty_version: the settle recheck compares the locked
// log row against the admitted version, so the temp table must hold it.
func TestWinnersConsumedTempCarriesDirtyVersion(t *testing.T) {
	t.Parallel()

	if !strings.Contains(createWinnersKeyedConsumedSQL, "dirty_version") {
		t.Errorf("consumed temp DDL does not carry dirty_version:\n%s", createWinnersKeyedConsumedSQL)
	}
	if !strings.Contains(admitWinnersKeyedWindowSQL, "dirty_version") {
		t.Errorf("admit window statement does not carry dirty_version:\n%s", admitWinnersKeyedWindowSQL)
	}
}

// settleFakeTx scripts settleWinnersKeyedDirtyLog's statements and records
// them, so the test pins that the scope-remainder convert runs before the
// drain delete on the applied path and never runs on the over-cap path.
type settleFakeTx struct {
	queries []string
	drained [][2]any
	// converted and convertErr script the convert's RowsAffected (#11145).
	converted  int64
	convertErr error
	// skippedNotInChunk and skippedMismatch script the #9975 settle skip
	// counts the applied drain reports after it deletes.
	skippedNotInChunk int64
	skippedMismatch   int64
}

func (tx *settleFakeTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	tx.queries = append(tx.queries, query)
	if query == convertWinnersKeyedScopeRemainderSQL {
		return settleFakeResult{rows: tx.converted, err: tx.convertErr}, nil
	}
	return settleFakeResult{}, nil
}

func (tx *settleFakeTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	tx.queries = append(tx.queries, query)
	switch query {
	case deleteWinnersKeyedAppliedDirtySQL, deleteWinnersKeyedAllDirtySQL:
		return &settleFakeRows{rows: tx.drained}, nil
	case countWinnersKeyedSettleSkippedNotInChunkSQL:
		return &settleFakeRows{rows: [][2]any{{tx.skippedNotInChunk, nil}}}, nil
	case countWinnersKeyedSettleSkippedVersionMismatchSQL:
		return &settleFakeRows{rows: [][2]any{{tx.skippedMismatch, nil}}}, nil
	case countWinnersKeyedRemainingSQL:
		return &settleFakeRows{rows: [][2]any{{int64(0), nil}}}, nil
	case selectWinnersKeyedRemainingMinSQL:
		return &settleFakeRows{rows: [][2]any{{nil, nil}}}, nil
	case selectWinnersStagingResidualSQL:
		// The residual read scans four columns (count, lo, hi, min); the
		// four-destination arm of Scan reads them as an empty queue.
		return &settleFakeRows{rows: [][2]any{{nil, nil}}}, nil
	}
	return nil, errSettleUnscriptedQuery
}

func (tx *settleFakeTx) Commit() error   { return nil }
func (tx *settleFakeTx) Rollback() error { return nil }

type settleFakeResult struct {
	rows int64
	err  error
}

func (settleFakeResult) LastInsertId() (int64, error)   { return 0, nil }
func (r settleFakeResult) RowsAffected() (int64, error) { return r.rows, r.err }

type settleFakeRows struct {
	rows [][2]any
}

func (r *settleFakeRows) Next() bool { return len(r.rows) > 0 }

func (r *settleFakeRows) Scan(dest ...any) error {
	if len(dest) == 4 {
		// The staging residual read (#11129): an empty queue.
		r.rows = r.rows[1:]
		count, ok := dest[0].(*int64)
		lo, okLo := dest[1].(*sql.NullInt64)
		hi, okHi := dest[2].(*sql.NullInt64)
		oldest, okMin := dest[3].(*sql.NullTime)
		if !ok || !okLo || !okHi || !okMin {
			return errSettleScanType
		}
		*count, *lo, *hi, *oldest = 0, sql.NullInt64{}, sql.NullInt64{}, sql.NullTime{}
		return nil
	}
	if len(dest) < 1 || len(dest) > 2 {
		return errSettleScanArity
	}
	row := r.rows[0]
	r.rows = r.rows[1:]
	switch d := dest[0].(type) {
	case *string:
		s, _ := row[0].(string)
		*d = s
	case *sql.NullTime:
		*d = sql.NullTime{}
		return nil
	case *int64:
		// The remaining-depth probe scans one column; the drain tally
		// scans (source, total).
		if len(dest) == 1 {
			n, _ := row[0].(int64)
			*d = n
			return nil
		}
		n, _ := row[1].(int64)
		*d = n
	default:
		return errSettleScanType
	}
	switch d := dest[1].(type) {
	case *int64:
		n, _ := row[1].(int64)
		*d = n
	case *sql.NullTime:
		*d = sql.NullTime{}
	default:
		return errSettleScanType
	}
	return nil
}

func (r *settleFakeRows) Err() error   { return nil }
func (r *settleFakeRows) Close() error { return nil }

// TestSettleWinnersKeyedDirtyLogConvertsBeforeItDeletes pins the settle
// order (#10706 named constraint): the scope-remainder convert commits
// atomically with the applied rows' deletion, so it must run first; the
// over-cap fallback deletes everything the tick admitted and converts
// nothing.
func TestSettleWinnersKeyedDirtyLogConvertsBeforeItDeletes(t *testing.T) {
	t.Parallel()

	applied := &settleFakeTx{drained: [][2]any{{"fact_upsert", int64(3)}}}
	if _, _, _, _, _, err := settleWinnersKeyedDirtyLog(context.Background(), applied, false, nil); err != nil {
		t.Fatalf("settle applied: %v", err)
	}
	convertIdx, drainIdx := -1, -1
	for i, q := range applied.queries {
		switch q {
		case convertWinnersKeyedScopeRemainderSQL:
			convertIdx = i
		case deleteWinnersKeyedAppliedDirtySQL:
			drainIdx = i
		}
	}
	if convertIdx < 0 || drainIdx < 0 || convertIdx > drainIdx {
		t.Errorf("applied settle order: convert index %d, drain index %d, want convert before drain", convertIdx, drainIdx)
	}

	overCap := &settleFakeTx{drained: [][2]any{{"fact_upsert", int64(3)}}}
	if _, _, _, _, _, err := settleWinnersKeyedDirtyLog(context.Background(), overCap, true, nil); err != nil {
		t.Fatalf("settle over-cap: %v", err)
	}
	for _, q := range overCap.queries {
		if q == convertWinnersKeyedScopeRemainderSQL {
			t.Errorf("over-cap settle runs the scope-remainder convert, want the all-rows drain only")
		}
		if q == deleteWinnersKeyedAppliedDirtySQL {
			t.Errorf("over-cap settle runs the applied drain, want the all-rows drain")
		}
	}
	found := false
	for _, q := range overCap.queries {
		if q == deleteWinnersKeyedAllDirtySQL {
			found = true
		}
	}
	if !found {
		t.Errorf("over-cap settle never ran the all-rows drain")
	}
}
