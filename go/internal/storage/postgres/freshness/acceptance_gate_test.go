// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
	reducerroot "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestRepoDependencyLeaseOwnerActiveUsesWallClockTimestamp(t *testing.T) {
	if !strings.Contains(repoDependencyLeaseOwnerActiveSQL, "clock_timestamp()") {
		t.Fatal("lease validation must use wall-clock time after waiting for the repository lock")
	}
	if strings.Contains(repoDependencyLeaseOwnerActiveSQL, "CURRENT_TIMESTAMP") {
		t.Fatal("transaction-start time can accept a lease that expired while the repository lock was blocked")
	}
}

type fakeGateBeginner struct {
	tx       *fakeGateTx
	beginErr error
}

func (b *fakeGateBeginner) Begin(context.Context) (db.Transaction, error) {
	if b.beginErr != nil {
		return nil, b.beginErr
	}
	return b.tx, nil
}

type fakeGateTx struct {
	execErr      error
	queryErr     error
	rows         db.Rows
	commitErr    error
	committed    bool
	rolledBack   bool
	execCalls    int
	queryCalls   int
	lastQueryArg []any
}

func (tx *fakeGateTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	tx.execCalls++
	return nil, tx.execErr
}

func (tx *fakeGateTx) QueryContext(_ context.Context, _ string, args ...any) (db.Rows, error) {
	tx.queryCalls++
	tx.lastQueryArg = append([]any(nil), args...)
	if tx.queryErr != nil {
		return nil, tx.queryErr
	}
	return tx.rows, nil
}

func (tx *fakeGateTx) Commit() error {
	if tx.commitErr != nil {
		return tx.commitErr
	}
	tx.committed = true
	return nil
}

func (tx *fakeGateTx) Rollback() error {
	tx.rolledBack = true
	return nil
}

func TestRepoDependencyAcceptanceUnitGateValidationAndLifecycle(t *testing.T) {
	t.Parallel()

	validKey := reducerroot.RepoDependencyAcceptanceUnitGateKey{
		Domain:           "repo_dep",
		AcceptanceUnitID: "repo:1",
		PartitionID:      0,
		PartitionCount:   4,
		LeaseOwner:       "owner-1",
	}
	noop := func(context.Context, reducerroot.RepoDependencyProjectionIntentReader[sharedintent.Row]) error {
		return nil
	}

	var nilGate *RepoDependencyAcceptanceUnitGate
	if ran, err := nilGate.WithAcceptanceUnit(context.Background(), validKey, noop); ran || err == nil {
		t.Fatalf("nil gate = (%v, %v), want (false, error)", ran, err)
	}
	if ran, err := NewRepoDependencyAcceptanceUnitGate(nil).WithAcceptanceUnit(context.Background(), validKey, noop); ran || err == nil {
		t.Fatalf("nil db = (%v, %v), want (false, error)", ran, err)
	}

	gate := NewRepoDependencyAcceptanceUnitGate(&fakeGateBeginner{})
	for _, tc := range []struct {
		name string
		key  reducerroot.RepoDependencyAcceptanceUnitGateKey
	}{
		{"blank domain", reducerroot.RepoDependencyAcceptanceUnitGateKey{Domain: " ", AcceptanceUnitID: "r", PartitionID: 0, PartitionCount: 1, LeaseOwner: "o"}},
		{"blank unit", reducerroot.RepoDependencyAcceptanceUnitGateKey{Domain: "d", AcceptanceUnitID: " ", PartitionID: 0, PartitionCount: 1, LeaseOwner: "o"}},
		{"negative partition", reducerroot.RepoDependencyAcceptanceUnitGateKey{Domain: "d", AcceptanceUnitID: "r", PartitionID: -1, PartitionCount: 1, LeaseOwner: "o"}},
		{"zero partition count", reducerroot.RepoDependencyAcceptanceUnitGateKey{Domain: "d", AcceptanceUnitID: "r", PartitionID: 0, PartitionCount: 0, LeaseOwner: "o"}},
		{"blank owner", reducerroot.RepoDependencyAcceptanceUnitGateKey{Domain: "d", AcceptanceUnitID: "r", PartitionID: 0, PartitionCount: 1, LeaseOwner: " "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ran, err := gate.WithAcceptanceUnit(context.Background(), tc.key, noop); ran || err == nil {
				t.Fatalf("invalid key %s = (%v, %v), want (false, error)", tc.name, ran, err)
			}
		})
	}
	if ran, err := gate.WithAcceptanceUnit(context.Background(), validKey, nil); ran || err == nil {
		t.Fatalf("nil callback = (%v, %v), want (false, error)", ran, err)
	}

	beginSentinel := errors.New("begin boom")
	if ran, err := NewRepoDependencyAcceptanceUnitGate(&fakeGateBeginner{beginErr: beginSentinel}).WithAcceptanceUnit(context.Background(), validKey, noop); ran || !errors.Is(err, beginSentinel) {
		t.Fatalf("begin error = (%v, %v), want (false, wrapped %v)", ran, err, beginSentinel)
	}

	lockSentinel := errors.New("lock boom")
	lockTx := &fakeGateTx{execErr: lockSentinel}
	if ran, err := NewRepoDependencyAcceptanceUnitGate(&fakeGateBeginner{tx: lockTx}).WithAcceptanceUnit(context.Background(), validKey, noop); ran || !errors.Is(err, lockSentinel) || !lockTx.rolledBack {
		t.Fatalf("lock error = (%v, %v, rolledBack=%v), want (false, wrapped %v, true)", ran, err, lockTx.rolledBack, lockSentinel)
	}

	leaseQuerySentinel := errors.New("lease query boom")
	leaseQueryTx := &fakeGateTx{queryErr: leaseQuerySentinel}
	if ran, err := NewRepoDependencyAcceptanceUnitGate(&fakeGateBeginner{tx: leaseQueryTx}).WithAcceptanceUnit(context.Background(), validKey, noop); ran || !errors.Is(err, leaseQuerySentinel) || !leaseQueryTx.rolledBack {
		t.Fatalf("lease query error = (%v, %v, rolledBack=%v)", ran, err, leaseQueryTx.rolledBack)
	}

	noRowTx := &fakeGateTx{rows: &fakeRows{}}
	if ran, err := NewRepoDependencyAcceptanceUnitGate(&fakeGateBeginner{tx: noRowTx}).WithAcceptanceUnit(context.Background(), validKey, noop); ran || err == nil || !noRowTx.rolledBack {
		t.Fatalf("no lease row = (%v, %v, rolledBack=%v)", ran, err, noRowTx.rolledBack)
	}

	scanSentinel := errors.New("lease scan boom")
	scanTx := &fakeGateTx{rows: &fakeRows{rows: [][]any{{true}}, scanErr: scanSentinel}}
	if ran, err := NewRepoDependencyAcceptanceUnitGate(&fakeGateBeginner{tx: scanTx}).WithAcceptanceUnit(context.Background(), validKey, noop); ran || !errors.Is(err, scanSentinel) {
		t.Fatalf("lease scan error = (%v, %v)", ran, err)
	}

	iterSentinel := errors.New("lease iter boom")
	iterTx := &fakeGateTx{rows: &fakeRows{rows: [][]any{{true}}, rowsErr: iterSentinel}}
	if ran, err := NewRepoDependencyAcceptanceUnitGate(&fakeGateBeginner{tx: iterTx}).WithAcceptanceUnit(context.Background(), validKey, noop); ran || !errors.Is(err, iterSentinel) {
		t.Fatalf("lease iter error = (%v, %v)", ran, err)
	}

	notOwnedTx := &fakeGateTx{rows: &fakeRows{rows: [][]any{{false}}}}
	called := false
	if ran, err := NewRepoDependencyAcceptanceUnitGate(&fakeGateBeginner{tx: notOwnedTx}).WithAcceptanceUnit(context.Background(), validKey, func(context.Context, reducerroot.RepoDependencyProjectionIntentReader[sharedintent.Row]) error {
		called = true
		return nil
	}); ran || err != nil || called || !notOwnedTx.rolledBack || notOwnedTx.committed {
		t.Fatalf("not owned = (ran=%v, err=%v, called=%v, rolledBack=%v, committed=%v)", ran, err, called, notOwnedTx.rolledBack, notOwnedTx.committed)
	}

	cbSentinel := errors.New("callback boom")
	cbTx := &fakeGateTx{rows: &fakeRows{rows: [][]any{{true}}}}
	if ran, err := NewRepoDependencyAcceptanceUnitGate(&fakeGateBeginner{tx: cbTx}).WithAcceptanceUnit(context.Background(), validKey, func(context.Context, reducerroot.RepoDependencyProjectionIntentReader[sharedintent.Row]) error {
		return cbSentinel
	}); !ran || !errors.Is(err, cbSentinel) || !cbTx.rolledBack || cbTx.committed {
		t.Fatalf("callback error = (ran=%v, err=%v, rolledBack=%v, committed=%v)", ran, err, cbTx.rolledBack, cbTx.committed)
	}

	commitSentinel := errors.New("commit boom")
	commitTx := &fakeGateTx{rows: &fakeRows{rows: [][]any{{true}}}, commitErr: commitSentinel}
	if ran, err := NewRepoDependencyAcceptanceUnitGate(&fakeGateBeginner{tx: commitTx}).WithAcceptanceUnit(context.Background(), validKey, noop); !ran || !errors.Is(err, commitSentinel) || !commitTx.rolledBack {
		t.Fatalf("commit error = (ran=%v, err=%v, rolledBack=%v)", ran, err, commitTx.rolledBack)
	}

	okTx := &fakeGateTx{rows: &fakeRows{rows: [][]any{{true}}}}
	if ran, err := NewRepoDependencyAcceptanceUnitGate(&fakeGateBeginner{tx: okTx}).WithAcceptanceUnit(context.Background(), validKey, noop); !ran || err != nil || !okTx.committed || okTx.rolledBack {
		t.Fatalf("success = (ran=%v, err=%v, committed=%v, rolledBack=%v)", ran, err, okTx.committed, okTx.rolledBack)
	}
}

func TestRepoScopeResolverBranches(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	if got, err := (RepoScopeResolver{}).ResolveRepoActiveGenerations(ctx, []string{"repo-1"}); got != nil || err != nil {
		t.Fatalf("nil DB = (%v, %v), want (nil, nil)", got, err)
	}
	if got, err := (RepoScopeResolver{DB: &fakeQueryer{}}).ResolveRepoActiveGenerations(ctx, nil); got != nil || err != nil {
		t.Fatalf("empty repoIDs = (%v, %v), want (nil, nil)", got, err)
	}

	queryErr := errors.New("resolver query boom")
	if _, err := (RepoScopeResolver{DB: &fakeQueryer{responses: []fakeRows{{err: queryErr}}}}).ResolveRepoActiveGenerations(ctx, []string{"repo-1"}); !errors.Is(err, queryErr) {
		t.Fatalf("query error = %v, want %v", err, queryErr)
	}

	scanErr := errors.New("resolver scan boom")
	if _, err := (RepoScopeResolver{DB: &fakeQueryer{responses: []fakeRows{{rows: [][]any{{"repo-1", "scope-1", "gen-1"}}, scanErr: scanErr}}}}).ResolveRepoActiveGenerations(ctx, []string{"repo-1"}); !errors.Is(err, scanErr) {
		t.Fatalf("scan error = %v, want %v", err, scanErr)
	}

	rowsErr := errors.New("resolver rows boom")
	if _, err := (RepoScopeResolver{DB: &fakeQueryer{responses: []fakeRows{{rows: [][]any{{"repo-1", "scope-1", "gen-1"}}, rowsErr: rowsErr}}}}).ResolveRepoActiveGenerations(ctx, []string{"repo-1"}); !errors.Is(err, rowsErr) {
		t.Fatalf("rows error = %v, want %v", err, rowsErr)
	}

	got, err := (RepoScopeResolver{DB: &fakeQueryer{responses: []fakeRows{{rows: [][]any{
		{"   ", "scope-blank", "gen-blank"},
		{" repo-1 ", "scope-1", "gen-1"},
	}}}}}).ResolveRepoActiveGenerations(ctx, []string{"repo-1"})
	if err != nil {
		t.Fatalf("ResolveRepoActiveGenerations() error = %v", err)
	}
	if len(got) != 1 || got["repo-1"] != (reducerroot.RepoScopeIdentity{ScopeID: "scope-1", GenerationID: "gen-1"}) {
		t.Fatalf("resolved = %+v, want repo-1 -> scope-1/gen-1 only", got)
	}
}
