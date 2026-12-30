// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func TestProjectorQueueExecTerminalFailGoScopePaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	goWork := projector.ScopeGenerationWork{
		Scope:        scope.IngestionScope{ScopeID: "go-reachability://repository:r_00000002"},
		Generation:   scope.ScopeGeneration{ScopeID: "go-reachability://repository:r_00000002", GenerationID: "g1"},
		WorkItemID:   "refinalize_go_g1",
		AttemptCount: 1,
	}
	nonGoWork := projector.ScopeGenerationWork{
		Scope:        scope.IngestionScope{ScopeID: "git-scope:repository:r_00000002"},
		Generation:   scope.ScopeGeneration{ScopeID: "git-scope:repository:r_00000002", GenerationID: "g1"},
		WorkItemID:   "projector_git_g1",
		AttemptCount: 1,
	}

	stub := &stubGoEvidenceFencer{}
	queried := false
	qNonGo := NewProjectorQueue(&goFenceTestDB{
		queryFn: func(string, ...any) (db.Rows, error) { queried = true; return &goFenceTestRows{}, nil },
	}, "owner", time.Minute)
	qNonGo.GoEvidenceFencer = stub
	if _, err := qNonGo.execTerminalFail(ctx, nonGoWork, now, "cls", "msg", "{}"); err != nil || queried || len(stub.calls) != 0 {
		t.Fatalf("non-go fail = (err=%v queried=%v calls=%d), want nil/false/0", err, queried, len(stub.calls))
	}

	execed := false
	qUnwired := NewProjectorQueue(&goFenceTestDB{
		queryFn: func(string, ...any) (db.Rows, error) { return &goFenceTestRows{data: [][]any{{true}}}, nil },
		execFn:  func(string, ...any) (sql.Result, error) { execed = true; return goFenceTestResult{rows: 1}, nil },
	}, "owner", time.Minute)
	if _, err := qUnwired.execTerminalFail(ctx, goWork, now, "cls", "msg", "{}"); err != nil || !execed {
		t.Fatalf("unwired go fail = (err=%v execed=%v), want nil/true", err, execed)
	}

	fenceBoom := errors.New("fence failed")
	execed = false
	qFenceErr := NewProjectorQueue(&goFenceTestDB{
		queryFn: func(string, ...any) (db.Rows, error) { return &goFenceTestRows{data: [][]any{{true}}}, nil },
		execFn:  func(string, ...any) (sql.Result, error) { execed = true; return goFenceTestResult{rows: 1}, nil },
	}, "owner", time.Minute)
	qFenceErr.GoEvidenceFencer = &stubGoEvidenceFencer{errs: []error{fenceBoom}}
	if _, err := qFenceErr.execTerminalFail(ctx, goWork, now, "cls", "msg", "{}"); !errors.Is(err, fenceBoom) || execed {
		t.Fatalf("fence err = (err=%v execed=%v), want fenceBoom/false", err, execed)
	}

	stubOK := &stubGoEvidenceFencer{results: []scannercomponent.StaleEvidenceFenceResult{{Fenced: 1, HoldersReopened: 1}}}
	execed = false
	qNoTx := NewProjectorQueue(&goFenceTestDB{
		queryFn: func(string, ...any) (db.Rows, error) { return &goFenceTestRows{data: [][]any{{true}}}, nil },
		execFn:  func(string, ...any) (sql.Result, error) { execed = true; return goFenceTestResult{rows: 1}, nil },
	}, "owner", time.Minute)
	qNoTx.GoEvidenceFencer = stubOK
	if _, err := qNoTx.execTerminalFail(ctx, goWork, now, "cls", "msg", "{}"); err != nil || !execed || len(stubOK.calls) != 1 {
		t.Fatalf("no-tx go fail = (err=%v execed=%v calls=%d), want nil/true/1", err, execed, len(stubOK.calls))
	}

	recheckCount := 0
	txDB := &goFenceTestTxDB{
		goFenceTestDB: goFenceTestDB{
			queryFn: func(string, ...any) (db.Rows, error) {
				return &goFenceTestRows{data: [][]any{{recheckCount > 0}}}, nil
			},
		},
		txQueryFn: func(string, ...any) (db.Rows, error) {
			recheckCount++
			return &goFenceTestRows{data: [][]any{{recheckCount == 1}}}, nil
		},
	}
	stubRetry := &stubGoEvidenceFencer{results: []scannercomponent.StaleEvidenceFenceResult{{Fenced: 1}}}
	qTx := NewProjectorQueue(txDB, "owner", time.Minute)
	qTx.GoEvidenceFencer = stubRetry
	if _, err := qTx.execTerminalFail(ctx, goWork, now, "cls", "msg", "{}"); err != nil || txDB.commits != 1 || txDB.rollbacks != 1 || len(stubRetry.calls) != 1 {
		t.Fatalf("tx retry = (err=%v commits=%d rollbacks=%d calls=%d), want nil/1/1/1", err, txDB.commits, txDB.rollbacks, len(stubRetry.calls))
	}

	alwaysActive := &goFenceTestTxDB{
		goFenceTestDB: goFenceTestDB{queryFn: func(string, ...any) (db.Rows, error) { return &goFenceTestRows{data: [][]any{{false}}}, nil }},
		txQueryFn:     func(string, ...any) (db.Rows, error) { return &goFenceTestRows{data: [][]any{{true}}}, nil },
	}
	qExhaust := NewProjectorQueue(alwaysActive, "owner", time.Minute)
	qExhaust.GoEvidenceFencer = &stubGoEvidenceFencer{}
	if _, err := qExhaust.execTerminalFail(ctx, goWork, now, "cls", "msg", "{}"); err == nil || alwaysActive.commits != 0 {
		t.Fatalf("exhaustion = (err=%v commits=%d), want error/0", err, alwaysActive.commits)
	}

	boom := errors.New("db boom")
	for _, tc := range []struct {
		name string
		db   *goFenceTestDB
	}{
		{"query", &goFenceTestDB{queryFn: func(string, ...any) (db.Rows, error) { return nil, boom }}},
		{"scan", &goFenceTestDB{queryFn: func(string, ...any) (db.Rows, error) {
			return &goFenceTestRows{data: [][]any{{true}}, scanErr: boom}, nil
		}}},
		{"rows", &goFenceTestDB{queryFn: func(string, ...any) (db.Rows, error) { return &goFenceTestRows{rowsErr: boom}, nil }}},
	} {
		if active, err := queryGoScopeActiveForFail(ctx, tc.db, goScopeActiveForFailQuery, goWork, "owner"); active || !errors.Is(err, boom) {
			t.Errorf("queryGoScopeActiveForFail %s = (%v, %v), want (false, boom)", tc.name, active, err)
		}
		q := NewProjectorQueue(tc.db, "owner", time.Minute)
		q.GoEvidenceFencer = &stubGoEvidenceFencer{}
		if _, err := q.execTerminalFail(ctx, goWork, now, "cls", "msg", "{}"); !errors.Is(err, boom) {
			t.Errorf("execTerminalFail %s err = %v, want boom", tc.name, err)
		}
	}

	failArgs := []any{now, "cls", "msg", "{}", goWork.Scope.ScopeID, goWork.Generation.GenerationID, "owner", goWork.AttemptCount, goWork.WorkItemID}
	for _, tc := range []struct {
		name string
		db   *goFenceTestTxDB
	}{
		{"begin", &goFenceTestTxDB{beginErr: boom}},
		{"lock_timeout", &goFenceTestTxDB{txExecFn: func(string, ...any) (sql.Result, error) { return nil, boom }}},
		{"recheck", &goFenceTestTxDB{txQueryFn: func(string, ...any) (db.Rows, error) { return nil, boom }}},
		{"fail_exec", &goFenceTestTxDB{
			txQueryFn: func(string, ...any) (db.Rows, error) { return &goFenceTestRows{data: [][]any{{false}}}, nil },
			txExecFn: func(query string, _ ...any) (sql.Result, error) {
				if query == FailProjectorWorkQuery {
					return nil, boom
				}
				return goFenceTestResult{rows: 1}, nil
			},
		}},
		{"commit", &goFenceTestTxDB{
			commitErr: boom,
			txQueryFn: func(string, ...any) (db.Rows, error) { return &goFenceTestRows{data: [][]any{{false}}}, nil },
		}},
	} {
		q := NewProjectorQueue(tc.db, "owner", time.Minute)
		q.GoEvidenceFencer = &stubGoEvidenceFencer{}
		if _, retry, err := q.execTerminalFailUnderScopeLock(ctx, tc.db, goWork, failArgs); retry || !errors.Is(err, boom) {
			t.Errorf("underScopeLock %s = (retry=%v, err=%v), want (false, boom)", tc.name, retry, err)
		}
		if _, err := q.execTerminalFail(ctx, goWork, now, "cls", "msg", "{}"); !errors.Is(err, boom) {
			t.Errorf("execTerminalFail underScopeLock %s err = %v, want boom", tc.name, err)
		}
	}
}

func TestProjectorQueueUnwiredGoFailWarning(t *testing.T) {
	goWork := projector.ScopeGenerationWork{
		Scope:        scope.IngestionScope{ScopeID: "go-reachability://repository:r_00000002"},
		Generation:   scope.ScopeGeneration{ScopeID: "go-reachability://repository:r_00000002", GenerationID: "g1"},
		WorkItemID:   "refinalize_go_g1",
		AttemptCount: 1,
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		queryFn   func(string, ...any) (db.Rows, error)
		wantWarns int
	}{
		{"active_warns", func(string, ...any) (db.Rows, error) { return &goFenceTestRows{data: [][]any{{true}}}, nil }, 1},
		{"inactive_silent", func(string, ...any) (db.Rows, error) { return &goFenceTestRows{data: [][]any{{false}}}, nil }, 0},
		{"error_silent", func(string, ...any) (db.Rows, error) { return nil, errors.New("probe err") }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
				return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn})
			})
			q := NewProjectorQueue(&goFenceTestDB{queryFn: tc.queryFn}, "owner", time.Minute)
			if _, err := q.execTerminalFail(context.Background(), goWork, now, "cls", "msg", "{}"); err != nil {
				t.Fatalf("%s: err = %v", tc.name, err)
			}
			if got := strings.Count(buf.String(), "level=WARN"); got != tc.wantWarns {
				t.Errorf("%s: warns = %d, want %d (log=%q)", tc.name, got, tc.wantWarns, buf.String())
			}
		})
	}
}

// Go fence test fakes copied from the retirement store tests, which
// moved with the fence; this projector proof drives the same fakes
// through the root compat surface.

type stubGoEvidenceFencer struct {
	calls   [][]scannercomponent.StaleEvidenceFence
	results []scannercomponent.StaleEvidenceFenceResult
	errs    []error
}

func (s *stubGoEvidenceFencer) FenceStaleGoEvidence(
	_ context.Context,
	fences []scannercomponent.StaleEvidenceFence,
	_ time.Time,
) (scannercomponent.StaleEvidenceFenceResult, error) {
	idx := len(s.calls)
	s.calls = append(s.calls, append([]scannercomponent.StaleEvidenceFence(nil), fences...))
	var res scannercomponent.StaleEvidenceFenceResult
	if idx < len(s.results) {
		res = s.results[idx]
	}
	var err error
	if idx < len(s.errs) {
		err = s.errs[idx]
	}
	return res, err
}

type goFenceTestRows struct {
	data    [][]any
	idx     int
	scanErr error
	rowsErr error
}

func (r *goFenceTestRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *goFenceTestRows) Scan(dest ...any) error {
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
		case *int64:
			*d = row[i].(int64)
		}
	}
	return nil
}

func (r *goFenceTestRows) Err() error   { return r.rowsErr }
func (r *goFenceTestRows) Close() error { return nil }

type goFenceTestResult struct{ rows int64 }

func (r goFenceTestResult) LastInsertId() (int64, error) { return 0, nil }
func (r goFenceTestResult) RowsAffected() (int64, error) { return r.rows, nil }

type goFenceTestDB struct {
	queryFn func(query string, args ...any) (db.Rows, error)
	execFn  func(query string, args ...any) (sql.Result, error)
}

func (s *goFenceTestDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	if s.queryFn != nil {
		return s.queryFn(query, args...)
	}
	return &goFenceTestRows{}, nil
}

func (s *goFenceTestDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	if s.execFn != nil {
		return s.execFn(query, args...)
	}
	return goFenceTestResult{rows: 1}, nil
}

type goFenceTestTxDB struct {
	goFenceTestDB
	beginErr  error
	commitErr error
	txQueryFn func(query string, args ...any) (db.Rows, error)
	txExecFn  func(query string, args ...any) (sql.Result, error)
	commits   int
	rollbacks int
}

func (s *goFenceTestTxDB) Begin(_ context.Context) (db.Transaction, error) {
	if s.beginErr != nil {
		return nil, s.beginErr
	}
	return &goFenceTestTx{parent: s}, nil
}

type goFenceTestTx struct{ parent *goFenceTestTxDB }

func (t *goFenceTestTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	if t.parent.txQueryFn != nil {
		return t.parent.txQueryFn(query, args...)
	}
	return &goFenceTestRows{}, nil
}

func (t *goFenceTestTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	if t.parent.txExecFn != nil {
		return t.parent.txExecFn(query, args...)
	}
	return goFenceTestResult{rows: 1}, nil
}

func (t *goFenceTestTx) Commit() error {
	t.parent.commits++
	return t.parent.commitErr
}

func (t *goFenceTestTx) Rollback() error {
	t.parent.rollbacks++
	return nil
}
