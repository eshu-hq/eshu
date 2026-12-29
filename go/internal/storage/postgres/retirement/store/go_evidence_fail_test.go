// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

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

func TestListActiveGoEvidenceFencesAndHasActiveScopes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	boom := errors.New("boom")

	skippedQuery := false
	none, err := listActiveGoEvidenceFences(ctx, &goFenceTestDB{
		queryFn: func(string, ...any) (db.Rows, error) { skippedQuery = true; return &goFenceTestRows{}, nil },
	}, []string{"git-scope:repository:r_00000001", "go-reachability://not-canonical"})
	if err != nil || len(none) != 0 || skippedQuery {
		t.Fatalf("non-canonical listActiveGoEvidenceFences = (%+v, %v, queried=%v), want empty/nil/false", none, err, skippedQuery)
	}
	fences, err := listActiveGoEvidenceFences(ctx, &goFenceTestDB{
		queryFn: func(string, ...any) (db.Rows, error) {
			return &goFenceTestRows{data: [][]any{
				{"go-reachability://repository:r_00000001", "g1"},
			}}, nil
		},
	}, []string{"go-reachability://not-canonical", "go-reachability://repository:r_00000001"})
	if err != nil || len(fences) != 1 || fences[0].ScopeID != "go-reachability://repository:r_00000001" || fences[0].GenerationID != "g1" {
		t.Fatalf("listActiveGoEvidenceFences = %+v, %v, want 1 canonical fence", fences, err)
	}
	if _, err := listActiveGoEvidenceFences(ctx, &goFenceTestDB{queryFn: func(string, ...any) (db.Rows, error) { return nil, boom }}, []string{"go-reachability://repository:r_00000001"}); !errors.Is(err, boom) {
		t.Fatalf("query error = %v, want boom", err)
	}
	if _, err := listActiveGoEvidenceFences(ctx, &goFenceTestDB{queryFn: func(string, ...any) (db.Rows, error) {
		return &goFenceTestRows{data: [][]any{{"a", "b"}}, scanErr: boom}, nil
	}}, []string{"go-reachability://repository:r_00000001"}); !errors.Is(err, boom) {
		t.Fatalf("scan error = %v, want boom", err)
	}
	if _, err := listActiveGoEvidenceFences(ctx, &goFenceTestDB{queryFn: func(string, ...any) (db.Rows, error) {
		return &goFenceTestRows{rowsErr: boom}, nil
	}}, []string{"go-reachability://repository:r_00000001"}); !errors.Is(err, boom) {
		t.Fatalf("rows error = %v, want boom", err)
	}

	queried := false
	got, err := hasActiveGoEvidenceScopes(ctx, &goFenceTestDB{
		queryFn: func(string, ...any) (db.Rows, error) {
			queried = true
			return &goFenceTestRows{data: [][]any{{true}}}, nil
		},
	}, []string{"git-scope:repository:r_00000001", "go-reachability://non-canonical"})
	if err != nil || got || queried {
		t.Fatalf("hasActiveGoEvidenceScopes non-canonical = (%v, %v, queried=%v), want (false, nil, false)", got, err, queried)
	}
	got, err = hasActiveGoEvidenceScopes(ctx, &goFenceTestDB{
		queryFn: func(string, ...any) (db.Rows, error) { return &goFenceTestRows{data: [][]any{{true}}}, nil },
	}, []string{"go-reachability://repository:r_00000001"})
	if err != nil || !got {
		t.Fatalf("hasActiveGoEvidenceScopes active = (%v, %v), want (true, nil)", got, err)
	}
	if got, err := hasActiveGoEvidenceScopes(ctx, &goFenceTestDB{queryFn: func(string, ...any) (db.Rows, error) { return nil, boom }}, []string{"go-reachability://repository:r_00000001"}); got || !errors.Is(err, boom) {
		t.Fatalf("hasActive query = (%v, %v), want (false, boom)", got, err)
	}
	if got, err := hasActiveGoEvidenceScopes(ctx, &goFenceTestDB{queryFn: func(string, ...any) (db.Rows, error) {
		return &goFenceTestRows{data: [][]any{{true}}, scanErr: boom}, nil
	}}, []string{"go-reachability://repository:r_00000001"}); got || !errors.Is(err, boom) {
		t.Fatalf("hasActive scan = (%v, %v), want (false, boom)", got, err)
	}
	if got, err := hasActiveGoEvidenceScopes(ctx, &goFenceTestDB{queryFn: func(string, ...any) (db.Rows, error) {
		return &goFenceTestRows{rowsErr: boom}, nil
	}}, []string{"go-reachability://repository:r_00000001"}); got || !errors.Is(err, boom) {
		t.Fatalf("hasActive rows = (%v, %v), want (false, boom)", got, err)
	}
}

func TestRetirementFenceGoEvidenceBeforeAttempt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repoID := "repository:r_00000001"
	goScope := "go-reachability://" + repoID
	activeDB := &goFenceTestDB{
		queryFn: func(string, ...any) (db.Rows, error) {
			return &goFenceTestRows{data: [][]any{{goScope, "gen-1"}}}, nil
		},
	}
	opts := FenceOptions{}.withDefaults()

	fUnwired := NewRetirementFencer(activeDB, nil)
	res, restart, err := fUnwired.fenceGoEvidenceBeforeAttempt(ctx, opts, []string{repoID}, []string{goScope})
	if err != nil || restart || res.Fenced != 0 {
		t.Fatalf("unwired = (%+v, %v, %v), want zero/false/nil", res, restart, err)
	}

	lockBusy := &pgconn.PgError{Code: "55P03"}
	fRetry := NewRetirementFencer(activeDB, nil).WithGoEvidenceFencer(&stubGoEvidenceFencer{errs: []error{lockBusy}})
	_, restart, err = fRetry.fenceGoEvidenceBeforeAttempt(ctx, opts, []string{repoID}, []string{goScope})
	if err != nil || !restart {
		t.Fatalf("55P03 = (restart=%v, err=%v), want (true, nil)", restart, err)
	}

	notReady := errors.New("supports not ready")
	fFail := NewRetirementFencer(activeDB, nil).WithGoEvidenceFencer(&stubGoEvidenceFencer{errs: []error{notReady}})
	_, restart, err = fFail.fenceGoEvidenceBeforeAttempt(ctx, opts, []string{repoID}, []string{goScope})
	if restart || !errors.Is(err, notReady) {
		t.Fatalf("terminal error = (restart=%v, err=%v), want (false, notReady)", restart, err)
	}

	stub := &stubGoEvidenceFencer{results: []scannercomponent.StaleEvidenceFenceResult{{Fenced: 1, HoldersReopened: 2}}}
	fOK := NewRetirementFencer(activeDB, nil).WithGoEvidenceFencer(stub)
	res, restart, err = fOK.fenceGoEvidenceBeforeAttempt(ctx, opts, []string{repoID}, []string{goScope})
	if err != nil || restart || res.Fenced != 1 || res.HoldersReopened != 2 {
		t.Fatalf("success = (%+v, %v, %v), want 1/2/false/nil", res, restart, err)
	}

	tick := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	emptyPrecheck := &goFenceTestDB{
		queryFn: func(query string, _ ...any) (db.Rows, error) {
			switch query {
			case fenceResolveScopesQuery:
				return &goFenceTestRows{data: [][]any{{"git:" + repoID, repoID}, {goScope, "fairness"}}}, nil
			case fenceActiveGoScopesForReposQuery:
				return &goFenceTestRows{data: [][]any{{goScope, "gen-1"}}}, nil
			default:
				return &goFenceTestRows{}, nil
			}
		},
	}
	fExhaust := NewRetirementFencer(emptyPrecheck, &goFenceTestTxDB{}).WithGoEvidenceFencer(&stubGoEvidenceFencer{
		errs: []error{lockBusy, lockBusy},
	})
	fExhaust.Options = FenceOptions{
		Deadline:      time.Minute,
		RetryMinSleep: time.Millisecond,
		RetryMaxSleep: time.Millisecond,
		Sleep:         func(time.Duration) {},
		Now: func() time.Time {
			tick = tick.Add(20 * time.Second)
			return tick
		},
	}
	_, err = fExhaust.FenceRepository(ctx, FenceRequest{
		Retirements:        []FenceRetirement{{RetirementID: "r1", RepoID: repoID, ScopeID: "git:" + repoID}},
		ReasonCode:         RetirementReasonOperatorRetired,
		IdempotencyKeyHash: "k1",
	})
	var blocked *FenceBlockedError
	if !errors.As(err, &blocked) || blocked.Reason != FenceReasonClaimFenceBusy {
		t.Fatalf("budget exhaustion err = %v, want FenceBlockedError(%s)", err, FenceReasonClaimFenceBusy)
	}
}

func TestRetirementFenceAcquireRestartsOnActiveGoScopeUnderLock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repoID := "repository:r_00000003"
	gitScope := "git:" + repoID
	goScope := "go-reachability://" + repoID
	req := FenceRequest{
		Retirements:        []FenceRetirement{{RetirementID: "r3", RepoID: repoID, ScopeID: gitScope}},
		ReasonCode:         RetirementReasonOperatorRetired,
		IdempotencyKeyHash: "k3",
	}

	txActive := &goFenceTestTx{parent: &goFenceTestTxDB{
		txQueryFn: func(query string, _ ...any) (db.Rows, error) {
			switch query {
			case fenceLockScopesQuery:
				return &goFenceTestRows{data: [][]any{{gitScope}, {goScope}}}, nil
			case fenceHasActiveGoScopesQuery:
				return &goFenceTestRows{data: [][]any{{true}}}, nil
			default:
				return &goFenceTestRows{}, nil
			}
		},
	}}
	f := NewRetirementFencer(&goFenceTestDB{}, &goFenceTestTxDB{}).WithGoEvidenceFencer(&stubGoEvidenceFencer{})
	_, restart, err := f.fenceAcquire(ctx, txActive, req, []string{repoID}, time.Minute)
	if err != nil || !restart {
		t.Fatalf("active go under lock = (restart=%v, err=%v), want (true, nil)", restart, err)
	}

	boom := errors.New("under-lock check boom")
	txErr := &goFenceTestTx{parent: &goFenceTestTxDB{
		txQueryFn: func(query string, _ ...any) (db.Rows, error) {
			if query == fenceLockScopesQuery {
				return &goFenceTestRows{data: [][]any{{gitScope}, {goScope}}}, nil
			}
			return nil, boom
		},
	}}
	if _, restart, err := f.fenceAcquire(ctx, txErr, req, []string{repoID}, time.Minute); restart || !errors.Is(err, boom) {
		t.Fatalf("under-lock check err = (restart=%v, err=%v), want (false, boom)", restart, err)
	}
}

func TestFenceGoEvidenceListErrorReturnsNoRestart(t *testing.T) {
	t.Parallel()
	boom := errors.New("list fences boom")
	failingDB := &goFenceTestDB{
		queryFn: func(string, ...any) (db.Rows, error) { return nil, boom },
	}
	fencer := NewRetirementFencer(failingDB, nil)
	_, restart, err := fencer.fenceGoEvidenceBeforeAttempt(
		context.Background(), FenceOptions{}.withDefaults(),
		[]string{"repository:r_00000001"}, []string{"go-reachability://repository:r_00000001"},
	)
	if restart || !errors.Is(err, boom) {
		t.Fatalf("list error = (restart=%v, err=%v), want (false, boom)", restart, err)
	}
}

func TestRecordRetirementPurgedToleratesNilInstruments(t *testing.T) {
	t.Parallel()
	recordRetirementPurged(context.Background(), nil)
	recordRetirementPurged(context.Background(), &telemetry.Instruments{})
}
