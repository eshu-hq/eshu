// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fake_test

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func TestBeginnerServesStagedTransactionsInOrder(t *testing.T) {
	t.Parallel()

	first, second := &fake.Tx{}, &fake.Tx{}
	beginner := &fake.Beginner{Txs: []*fake.Tx{first, second}}
	var _ db.Beginner = beginner

	for i, want := range []*fake.Tx{first, second} {
		tx, err := beginner.Begin(context.Background())
		if err != nil {
			t.Fatalf("Begin() #%d error = %v, want nil", i, err)
		}
		if tx != db.Transaction(want) {
			t.Fatalf("Begin() #%d returned %p, want staged tx %p", i, tx, want)
		}
	}
	if got, want := beginner.BeginCalls, 2; got != want {
		t.Fatalf("BeginCalls = %d, want %d", got, want)
	}
}

func TestBeginnerFailsWhenNoTransactionIsStaged(t *testing.T) {
	t.Parallel()

	beginner := &fake.Beginner{}
	tx, err := beginner.Begin(context.Background())
	if err == nil {
		t.Fatal("Begin() error = nil, want an error naming the empty fixture")
	}
	if tx != nil {
		t.Fatalf("Begin() tx = %v, want nil", tx)
	}
	if got, want := beginner.BeginCalls, 1; got != want {
		t.Fatalf("BeginCalls = %d, want %d (a failed Begin still counts)", got, want)
	}
}

func TestBeginnerReturnsInjectedBeginErrorBeforeAnyTransaction(t *testing.T) {
	t.Parallel()

	boom := errors.New("begin boom")
	beginner := &fake.Beginner{Txs: []*fake.Tx{{}}, BeginErr: boom}
	tx, err := beginner.Begin(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("Begin() error = %v, want %v", err, boom)
	}
	if tx != nil {
		t.Fatalf("Begin() tx = %v, want nil", tx)
	}
	if got, want := len(beginner.Txs), 1; got != want {
		t.Fatalf("staged txs after failed Begin = %d, want %d (not consumed)", got, want)
	}
}

func TestTxRecordsItsOwnCallsAndOutcome(t *testing.T) {
	t.Parallel()

	tx := &fake.Tx{
		ExecQueryer: fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{"v"}}}}},
	}
	if _, err := tx.QueryContext(context.Background(), "SELECT 1", 7); err != nil {
		t.Fatalf("QueryContext() error = %v, want nil", err)
	}
	if _, err := tx.ExecContext(context.Background(), "UPDATE t SET x = $1", 9); err != nil {
		t.Fatalf("ExecContext() error = %v, want nil", err)
	}
	if got, want := len(tx.Queries), 1; got != want {
		t.Fatalf("Queries = %d, want %d", got, want)
	}
	if got, want := len(tx.Execs), 1; got != want {
		t.Fatalf("Execs = %d, want %d", got, want)
	}
	if tx.Committed || tx.RolledBack {
		t.Fatalf("Committed=%v RolledBack=%v before any outcome, want both false", tx.Committed, tx.RolledBack)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit() error = %v, want nil", err)
	}
	if !tx.Committed {
		t.Fatal("Committed = false after Commit, want true")
	}
	if tx.RolledBack {
		t.Fatal("RolledBack = true after Commit only, want false")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback() error = %v, want nil", err)
	}
	if !tx.RolledBack {
		t.Fatal("RolledBack = false after Rollback, want true")
	}
}

func TestTxReturnsInjectedCommitAndRollbackErrors(t *testing.T) {
	t.Parallel()

	commitErr, rollbackErr := errors.New("commit boom"), errors.New("rollback boom")
	tx := &fake.Tx{CommitErr: commitErr, RollbackErr: rollbackErr}
	if err := tx.Commit(); !errors.Is(err, commitErr) {
		t.Fatalf("Commit() error = %v, want %v", err, commitErr)
	}
	if err := tx.Rollback(); !errors.Is(err, rollbackErr) {
		t.Fatalf("Rollback() error = %v, want %v", err, rollbackErr)
	}
	if !tx.Committed || !tx.RolledBack {
		t.Fatalf("Committed=%v RolledBack=%v, want both true even when the call errors", tx.Committed, tx.RolledBack)
	}
}
