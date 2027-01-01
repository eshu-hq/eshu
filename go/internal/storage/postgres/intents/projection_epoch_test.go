// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type epochScriptResult struct {
	affected int64
	err      error
}

func (r epochScriptResult) LastInsertId() (int64, error) { return 0, nil }
func (r epochScriptResult) RowsAffected() (int64, error) { return r.affected, r.err }

type epochScriptRows struct {
	data    [][]any
	idx     int
	scanErr error
	iterErr error
}

func (r *epochScriptRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *epochScriptRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.data[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *bool:
			*d = row[i].(bool)
		default:
			return errors.New("unsupported scan dest")
		}
	}
	return nil
}

func (r *epochScriptRows) Err() error   { return r.iterErr }
func (r *epochScriptRows) Close() error { return nil }

type epochScriptCall struct {
	query string
	args  []any
}

type epochScriptDB struct {
	execRes   sql.Result
	execErr   error
	execCalls []epochScriptCall

	beginErr error
	tx       *epochScriptTx
	begins   int
}

func (d *epochScriptDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	d.execCalls = append(d.execCalls, epochScriptCall{query: query, args: args})
	if d.execErr != nil {
		return nil, d.execErr
	}
	if d.execRes != nil {
		return d.execRes, nil
	}
	return epochScriptResult{affected: 1}, nil
}

func (d *epochScriptDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("unexpected QueryContext outside tx")
}

func (d *epochScriptDB) Begin(context.Context) (db.Transaction, error) {
	d.begins++
	if d.beginErr != nil {
		return nil, d.beginErr
	}
	return d.tx, nil
}

type nonBeginnerEpochDB struct{}

func (nonBeginnerEpochDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return epochScriptResult{}, nil
}

func (nonBeginnerEpochDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &epochScriptRows{}, nil
}

type epochScriptTx struct {
	candidateRows db.Rows
	candidateErr  error
	lockRows      db.Rows
	lockErr       error
	reopenRes     sql.Result
	reopenErr     error
	stampRes      sql.Result
	stampErr      error
	commitErr     error

	queryCalls []epochScriptCall
	execCalls  []epochScriptCall
	committed  bool
	rolledBack bool
}

func (tx *epochScriptTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	tx.queryCalls = append(tx.queryCalls, epochScriptCall{query: query, args: args})
	switch query {
	case ListStaleEpochRepoDepCandidatesSQL:
		if tx.candidateErr != nil {
			return nil, tx.candidateErr
		}
		if tx.candidateRows != nil {
			return tx.candidateRows, nil
		}
		return &epochScriptRows{}, nil
	case lockStaleEpochIntentIDsSQL:
		if tx.lockErr != nil {
			return nil, tx.lockErr
		}
		if tx.lockRows != nil {
			return tx.lockRows, nil
		}
		return &epochScriptRows{}, nil
	default:
		return nil, errors.New("unexpected query")
	}
}

func (tx *epochScriptTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	tx.execCalls = append(tx.execCalls, epochScriptCall{query: query, args: args})
	switch query {
	case reopenStaleEpochIntentsSQL:
		if tx.reopenErr != nil {
			return nil, tx.reopenErr
		}
		if tx.reopenRes != nil {
			return tx.reopenRes, nil
		}
		return epochScriptResult{affected: 0}, nil
	case stampInactiveStaleEpochIntentsSQL:
		if tx.stampErr != nil {
			return nil, tx.stampErr
		}
		if tx.stampRes != nil {
			return tx.stampRes, nil
		}
		return epochScriptResult{affected: 0}, nil
	default:
		return nil, errors.New("unexpected exec")
	}
}

func (tx *epochScriptTx) Commit() error {
	if tx.commitErr != nil {
		return tx.commitErr
	}
	tx.committed = true
	return nil
}

func (tx *epochScriptTx) Rollback() error {
	tx.rolledBack = true
	return nil
}

func TestStaleEpochReopenCooldownValue(t *testing.T) {
	t.Parallel()

	if StaleEpochReopenCooldown != 10*time.Minute {
		t.Fatalf("StaleEpochReopenCooldown = %v, want 10m", StaleEpochReopenCooldown)
	}
}

func TestMarkIntentsCompletedWithEpochUnit(t *testing.T) {
	t.Parallel()

	now := time.Date(2027, time.January, 1, 21, 0, 0, 0, time.UTC)

	t.Run("empty intent slice skips database", func(t *testing.T) {
		t.Parallel()
		sdb := &epochScriptDB{}
		store := NewSharedIntentStore(sdb)
		n, err := store.MarkIntentsCompletedWithEpoch(t.Context(), nil, now, 1)
		if err != nil || n != 0 || len(sdb.execCalls) != 0 {
			t.Fatalf("got n=%d err=%v calls=%d, want 0/nil/0", n, err, len(sdb.execCalls))
		}
	})

	t.Run("non-positive epoch delegates to legacy MarkIntentsCompleted", func(t *testing.T) {
		t.Parallel()
		sdb := &epochScriptDB{execRes: epochScriptResult{affected: 2}}
		store := NewSharedIntentStore(sdb)
		n, err := store.MarkIntentsCompletedWithEpoch(t.Context(), []string{"a", "b"}, now, 0)
		if err != nil || n != 2 {
			t.Fatalf("got n=%d err=%v, want 2/nil", n, err)
		}
		if len(sdb.execCalls) != 1 || sdb.execCalls[0].query == markIntentsCompletedWithEpochSQL {
			t.Fatalf("expected legacy MarkIntentsCompleted SQL, got %+v", sdb.execCalls)
		}
	})

	t.Run("positive epoch stamps projection_epoch", func(t *testing.T) {
		t.Parallel()
		sdb := &epochScriptDB{execRes: epochScriptResult{affected: 3}}
		store := NewSharedIntentStore(sdb)
		n, err := store.MarkIntentsCompletedWithEpoch(t.Context(), []string{"a", "b", "c"}, now, 2)
		if err != nil || n != 3 {
			t.Fatalf("got n=%d err=%v, want 3/nil", n, err)
		}
		if len(sdb.execCalls) != 1 || sdb.execCalls[0].query != markIntentsCompletedWithEpochSQL {
			t.Fatalf("expected markIntentsCompletedWithEpochSQL, got %+v", sdb.execCalls)
		}
		if gotEpoch := sdb.execCalls[0].args[2]; gotEpoch != 2 {
			t.Fatalf("epoch arg = %v, want 2", gotEpoch)
		}
	})

	t.Run("exec error wraps cause", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("exec boom")
		sdb := &epochScriptDB{execErr: wantErr}
		store := NewSharedIntentStore(sdb)
		if _, err := store.MarkIntentsCompletedWithEpoch(t.Context(), []string{"a"}, now, 1); !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want wrapping %v", err, wantErr)
		}
	})

	t.Run("rows affected error wraps cause", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("rows affected boom")
		sdb := &epochScriptDB{execRes: epochScriptResult{err: wantErr}}
		store := NewSharedIntentStore(sdb)
		if _, err := store.MarkIntentsCompletedWithEpoch(t.Context(), []string{"a"}, now, 1); !errors.Is(err, wantErr) {
			t.Fatalf("err = %v, want wrapping %v", err, wantErr)
		}
	})
}

func TestReopenStaleEpochIntentsGuardAndHappyPathsUnit(t *testing.T) {
	t.Parallel()

	now := time.Date(2027, time.January, 1, 21, 30, 0, 0, time.UTC)

	t.Run("unsupported domain rejected", func(t *testing.T) {
		t.Parallel()
		sdb := &epochScriptDB{tx: &epochScriptTx{}}
		store := NewSharedIntentStore(sdb)
		if _, _, err := store.ReopenStaleEpochIntents(t.Context(), "code_calls", 1, 16, now); err == nil {
			t.Fatal("expected error for unsupported domain")
		}
	})

	t.Run("zero targetEpoch or zero limit returns zero without Begin", func(t *testing.T) {
		t.Parallel()
		sdb := &epochScriptDB{tx: &epochScriptTx{}}
		store := NewSharedIntentStore(sdb)
		for _, tc := range [][2]int{{0, 16}, {1, 0}, {-1, 16}, {1, -1}} {
			r, s, err := store.ReopenStaleEpochIntents(t.Context(), repoDependencyProjectionDomain, tc[0], tc[1], now)
			if err != nil || r != 0 || s != 0 {
				t.Fatalf("tc=%v got (%d,%d,%v), want (0,0,nil)", tc, r, s, err)
			}
		}
		if sdb.begins != 0 {
			t.Fatalf("begins = %d, want 0", sdb.begins)
		}
	})

	t.Run("non-beginner rejected", func(t *testing.T) {
		t.Parallel()
		store := NewSharedIntentStore(nonBeginnerEpochDB{})
		if _, _, err := store.ReopenStaleEpochIntents(t.Context(), repoDependencyProjectionDomain, 1, 16, now); err == nil {
			t.Fatal("expected error when database does not implement db.Beginner")
		}
	})

	t.Run("empty candidates rolls back cleanly without locking", func(t *testing.T) {
		t.Parallel()
		tx := &epochScriptTx{candidateRows: &epochScriptRows{}}
		sdb := &epochScriptDB{tx: tx}
		store := NewSharedIntentStore(sdb)
		r, s, err := store.ReopenStaleEpochIntents(t.Context(), repoDependencyProjectionDomain, 1, 20, now)
		if err != nil || r != 0 || s != 0 {
			t.Fatalf("got (%d,%d,%v), want (0,0,nil)", r, s, err)
		}
		if !tx.rolledBack || tx.committed {
			t.Fatalf("rolledBack=%v committed=%v, want true/false", tx.rolledBack, tx.committed)
		}
		if len(tx.queryCalls) != 1 {
			t.Fatalf("queryCalls = %d, want 1", len(tx.queryCalls))
		}
		// Verify cooldownCutoff and scanLimit = max(20*8, 128) = 160.
		if gotCutoff := tx.queryCalls[0].args[1].(time.Time); !gotCutoff.Equal(now.Add(-StaleEpochReopenCooldown)) {
			t.Fatalf("cooldownCutoff = %v, want %v", gotCutoff, now.Add(-StaleEpochReopenCooldown))
		}
		if gotScan := tx.queryCalls[0].args[2].(int); gotScan != 160 {
			t.Fatalf("scanLimit = %d, want 160", gotScan)
		}
	})

	t.Run("mixed active and inactive candidates lock once sorted and commit without rollback", func(t *testing.T) {
		t.Parallel()
		tx := &epochScriptTx{
			candidateRows: &epochScriptRows{
				data: [][]any{
					{"id-z", "unit-a", true},
					{"id-a2", "unit-a", true},  // duplicate active unit ignored
					{"id-a3", "unit-a", false}, // inactive row on reopening unit skipped
					{"id-b1", "unit-b", true},  // exceeds unitLimit=1 -> skipped
					{"id-m", "unit-inactive", false},
					{"id-skipped", "unit-inactive", false},
				},
			},
			// SKIP LOCKED acquires id-m and id-z, skipping id-skipped.
			lockRows: &epochScriptRows{
				data: [][]any{{"id-m"}, {"id-z"}},
			},
			reopenRes: epochScriptResult{affected: 1},
			stampRes:  epochScriptResult{affected: 1},
		}
		sdb := &epochScriptDB{tx: tx}
		store := NewSharedIntentStore(sdb)

		r, s, err := store.ReopenStaleEpochIntents(t.Context(), repoDependencyProjectionDomain, 1, 1, now)
		if err != nil || r != 1 || s != 1 {
			t.Fatalf("got (%d,%d,%v), want (1,1,nil)", r, s, err)
		}
		if !tx.committed || tx.rolledBack {
			t.Fatalf("committed=%v rolledBack=%v, want true/false", tx.committed, tx.rolledBack)
		}
		// Globally sorted lock set covers reopen + inactive union.
		gotLockIDs := tx.queryCalls[1].args[0].([]string)
		wantLockIDs := []string{"id-m", "id-skipped", "id-z"}
		if !reflect.DeepEqual(gotLockIDs, wantLockIDs) {
			t.Fatalf("lock IDs = %v, want %v", gotLockIDs, wantLockIDs)
		}
		if len(tx.execCalls) != 2 {
			t.Fatalf("execCalls = %d, want 2", len(tx.execCalls))
		}
		if gotReopen := tx.execCalls[0].args[0].([]string); !reflect.DeepEqual(gotReopen, []string{"id-z"}) {
			t.Fatalf("reopen IDs = %v, want [id-z]", gotReopen)
		}
		if gotStamp := tx.execCalls[1].args[0].([]string); !reflect.DeepEqual(gotStamp, []string{"id-m"}) {
			t.Fatalf("stamp IDs = %v, want [id-m]", gotStamp)
		}
	})

	t.Run("reopen-only skips stamp and inactive-only skips reopen", func(t *testing.T) {
		t.Parallel()

		txReopenOnly := &epochScriptTx{
			candidateRows: &epochScriptRows{data: [][]any{{"id-1", "unit-1", true}}},
			lockRows:      &epochScriptRows{data: [][]any{{"id-1"}}},
			reopenRes:     epochScriptResult{affected: 1},
		}
		r, s, err := NewSharedIntentStore(&epochScriptDB{tx: txReopenOnly}).ReopenStaleEpochIntents(t.Context(), repoDependencyProjectionDomain, 1, 16, now)
		if err != nil || r != 1 || s != 0 || len(txReopenOnly.execCalls) != 1 {
			t.Fatalf("reopen-only got (%d,%d,%v) execs=%d", r, s, err, len(txReopenOnly.execCalls))
		}

		txInactiveOnly := &epochScriptTx{
			candidateRows: &epochScriptRows{data: [][]any{{"id-2", "unit-2", false}}},
			lockRows:      &epochScriptRows{data: [][]any{{"id-2"}}},
			stampRes:      epochScriptResult{affected: 1},
		}
		r, s, err = NewSharedIntentStore(&epochScriptDB{tx: txInactiveOnly}).ReopenStaleEpochIntents(t.Context(), repoDependencyProjectionDomain, 1, 16, now)
		if err != nil || r != 0 || s != 1 || len(txInactiveOnly.execCalls) != 1 {
			t.Fatalf("inactive-only got (%d,%d,%v) execs=%d", r, s, err, len(txInactiveOnly.execCalls))
		}
	})
}

func TestReopenStaleEpochIntentsErrorWrappingAndRollbackUnit(t *testing.T) {
	t.Parallel()

	now := time.Date(2027, time.January, 1, 21, 30, 0, 0, time.UTC)
	wantErr := errors.New("db fault")

	cases := []struct {
		name         string
		makeDB       func() (*epochScriptDB, *epochScriptTx)
		wantRollback bool
	}{
		{
			name: "begin error",
			makeDB: func() (*epochScriptDB, *epochScriptTx) {
				return &epochScriptDB{beginErr: wantErr}, nil
			},
			wantRollback: false,
		},
		{
			name: "candidate query error",
			makeDB: func() (*epochScriptDB, *epochScriptTx) {
				tx := &epochScriptTx{candidateErr: wantErr}
				return &epochScriptDB{tx: tx}, tx
			},
			wantRollback: true,
		},
		{
			name: "candidate scan error",
			makeDB: func() (*epochScriptDB, *epochScriptTx) {
				tx := &epochScriptTx{candidateRows: &epochScriptRows{data: [][]any{{"id-1", "u-1", true}}, scanErr: wantErr}}
				return &epochScriptDB{tx: tx}, tx
			},
			wantRollback: true,
		},
		{
			name: "candidate rows err",
			makeDB: func() (*epochScriptDB, *epochScriptTx) {
				tx := &epochScriptTx{candidateRows: &epochScriptRows{iterErr: wantErr}}
				return &epochScriptDB{tx: tx}, tx
			},
			wantRollback: true,
		},
		{
			name: "lock query error",
			makeDB: func() (*epochScriptDB, *epochScriptTx) {
				tx := &epochScriptTx{
					candidateRows: &epochScriptRows{data: [][]any{{"id-1", "u-1", true}}},
					lockErr:       wantErr,
				}
				return &epochScriptDB{tx: tx}, tx
			},
			wantRollback: true,
		},
		{
			name: "lock scan error",
			makeDB: func() (*epochScriptDB, *epochScriptTx) {
				tx := &epochScriptTx{
					candidateRows: &epochScriptRows{data: [][]any{{"id-1", "u-1", true}}},
					lockRows:      &epochScriptRows{data: [][]any{{"id-1"}}, scanErr: wantErr},
				}
				return &epochScriptDB{tx: tx}, tx
			},
			wantRollback: true,
		},
		{
			name: "lock rows err",
			makeDB: func() (*epochScriptDB, *epochScriptTx) {
				tx := &epochScriptTx{
					candidateRows: &epochScriptRows{data: [][]any{{"id-1", "u-1", true}}},
					lockRows:      &epochScriptRows{iterErr: wantErr},
				}
				return &epochScriptDB{tx: tx}, tx
			},
			wantRollback: true,
		},
		{
			name: "reopen exec error",
			makeDB: func() (*epochScriptDB, *epochScriptTx) {
				tx := &epochScriptTx{
					candidateRows: &epochScriptRows{data: [][]any{{"id-1", "u-1", true}}},
					lockRows:      &epochScriptRows{data: [][]any{{"id-1"}}},
					reopenErr:     wantErr,
				}
				return &epochScriptDB{tx: tx}, tx
			},
			wantRollback: true,
		},
		{
			name: "reopen rows affected error",
			makeDB: func() (*epochScriptDB, *epochScriptTx) {
				tx := &epochScriptTx{
					candidateRows: &epochScriptRows{data: [][]any{{"id-1", "u-1", true}}},
					lockRows:      &epochScriptRows{data: [][]any{{"id-1"}}},
					reopenRes:     epochScriptResult{err: wantErr},
				}
				return &epochScriptDB{tx: tx}, tx
			},
			wantRollback: true,
		},
		{
			name: "stamp exec error",
			makeDB: func() (*epochScriptDB, *epochScriptTx) {
				tx := &epochScriptTx{
					candidateRows: &epochScriptRows{data: [][]any{{"id-1", "u-1", false}}},
					lockRows:      &epochScriptRows{data: [][]any{{"id-1"}}},
					stampErr:      wantErr,
				}
				return &epochScriptDB{tx: tx}, tx
			},
			wantRollback: true,
		},
		{
			name: "stamp rows affected error",
			makeDB: func() (*epochScriptDB, *epochScriptTx) {
				tx := &epochScriptTx{
					candidateRows: &epochScriptRows{data: [][]any{{"id-1", "u-1", false}}},
					lockRows:      &epochScriptRows{data: [][]any{{"id-1"}}},
					stampRes:      epochScriptResult{err: wantErr},
				}
				return &epochScriptDB{tx: tx}, tx
			},
			wantRollback: true,
		},
		{
			name: "commit error",
			makeDB: func() (*epochScriptDB, *epochScriptTx) {
				tx := &epochScriptTx{
					candidateRows: &epochScriptRows{data: [][]any{{"id-1", "u-1", true}}},
					lockRows:      &epochScriptRows{data: [][]any{{"id-1"}}},
					reopenRes:     epochScriptResult{affected: 1},
					commitErr:     wantErr,
				}
				return &epochScriptDB{tx: tx}, tx
			},
			wantRollback: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sdb, tx := tc.makeDB()
			_, _, err := NewSharedIntentStore(sdb).ReopenStaleEpochIntents(t.Context(), repoDependencyProjectionDomain, 1, 16, now)
			if !errors.Is(err, wantErr) {
				t.Fatalf("err = %v, want wrapping %v", err, wantErr)
			}
			if tx != nil && tx.rolledBack != tc.wantRollback {
				t.Fatalf("rolledBack = %v, want %v", tx.rolledBack, tc.wantRollback)
			}
		})
	}
}

func TestStaleEpochLockAndFilterHelpersEmptyInputs(t *testing.T) {
	t.Parallel()

	locked, err := lockStaleEpochIDSet(t.Context(), &epochScriptTx{}, nil)
	if err != nil || locked != nil {
		t.Fatalf("lockStaleEpochIDSet(nil) = (%v, %v), want (nil, nil)", locked, err)
	}
	if got := filterLockedIDs(nil, map[string]struct{}{"a": {}}); got != nil {
		t.Fatalf("filterLockedIDs(nil, non-empty) = %v, want nil", got)
	}
	if got := filterLockedIDs([]string{"a"}, nil); got != nil {
		t.Fatalf("filterLockedIDs(non-empty, nil) = %v, want nil", got)
	}
}
