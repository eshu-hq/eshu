// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// execQueryerOnly is a store handle that cannot begin a transaction, like the
// db.Transaction the repo-dependency acceptance gate builds its store over.
type execQueryerOnly struct{ statements int }

func (e *execQueryerOnly) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	e.statements++
	return sharedIntentResult{}, nil
}

func (e *execQueryerOnly) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	e.statements++
	return nil, errors.New("unexpected query")
}

// TestReleasePartitionLeaseRequiresBeginner pins the release's handle
// requirement (#12508 review): over a handle that cannot begin a transaction,
// release fails with a typed error and runs no statement, instead of falling
// back to an unordered single UPDATE.
func TestReleasePartitionLeaseRequiresBeginner(t *testing.T) {
	t.Parallel()

	handle := &execQueryerOnly{}
	err := NewSharedIntentStore(handle).ReleasePartitionLease(
		context.Background(), "repo_dependency", 0, 4, "worker-1")
	if !errors.Is(err, errPartitionLeaseReleaseNeedsBeginner) {
		t.Fatalf("ReleasePartitionLease() error = %v, want errPartitionLeaseReleaseNeedsBeginner", err)
	}
	if handle.statements != 0 {
		t.Fatalf("ReleasePartitionLease() ran %d statements, want 0", handle.statements)
	}
}
