// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type timeoutStubRows struct {
	rows [][]string
	idx  int
}

func (r *timeoutStubRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *timeoutStubRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	for i := range dest {
		*dest[i].(*string) = row[i]
	}
	return nil
}

func (r *timeoutStubRows) Err() error   { return nil }
func (r *timeoutStubRows) Close() error { return nil }

type timeoutStubTx struct {
	keys       [][]string
	execCalls  []string
	committed  bool
	rolledBack bool
}

func (t *timeoutStubTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	t.execCalls = append(t.execCalls, query)
	return fakeResult(0), nil
}

func (t *timeoutStubTx) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	return &timeoutStubRows{rows: t.keys}, nil
}

func (t *timeoutStubTx) Commit() error {
	t.committed = true
	return nil
}

func (t *timeoutStubTx) Rollback() error {
	t.rolledBack = true
	return nil
}

type timeoutStubDB struct{ tx *timeoutStubTx }

func (d *timeoutStubDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, nil
}

func (d *timeoutStubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult(0), nil
}

func (d *timeoutStubDB) Begin(context.Context) (db.Transaction, error) { return d.tx, nil }

func TestReconcileExposureBoundsResolverContextAndRollsBackOnTimeout(t *testing.T) {
	orig := postureExposureResolveTimeout
	postureExposureResolveTimeout = 25 * time.Millisecond
	t.Cleanup(func() { postureExposureResolveTimeout = orig })

	tx := &timeoutStubTx{keys: [][]string{{"aws_ec2_instance", "i-0123456789abcdef0", "arn:aws:ec2:us-east-1:111111111111:instance/i-0123456789abcdef0"}}}
	store := NewPostureStore(&timeoutStubDB{tx: tx})

	var sawDeadline bool
	_, err := store.ReconcileExposure(context.Background(), "111111111111", "us-east-1", func(ctx context.Context, _ string, _ []ExposureResourceKey) (map[ExposureResourceKey]ResourceExposure, error) {
		_, sawDeadline = ctx.Deadline()
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if !sawDeadline {
		t.Fatal("expected ReconcileExposure to attach a bounded deadline to resolve ctx")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want wrapped context.DeadlineExceeded", err)
	}
	if tx.committed || !tx.rolledBack {
		t.Fatalf("committed=%v rolledBack=%v, want false/true", tx.committed, tx.rolledBack)
	}
	if len(tx.execCalls) != 1 {
		t.Fatalf("execCalls = %d, want only advisory lock (no UPDATE after resolve timeout)", len(tx.execCalls))
	}
}
