// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

type affectedResult int64

func (r affectedResult) LastInsertId() (int64, error) { return 0, nil }
func (r affectedResult) RowsAffected() (int64, error) { return int64(r), nil }

// recordingExecutor records each statement's bound key array length and
// reports every row of the batch deleted.
type recordingExecutor struct{ batches []int }

func (e *recordingExecutor) ExecContext(_ context.Context, _ string, args ...any) (sql.Result, error) {
	keys, ok := args[1].(array.StringArray)
	if !ok {
		return nil, fmt.Errorf("arg 1 = %T, want array.StringArray", args[1])
	}
	e.batches = append(e.batches, len(keys))
	return affectedResult(len(keys)), nil
}

// TestExecDeletesChunksAtTheUpsertBatchSize proves a large deletion wave is
// split into statements of at most upsertBatchSize keys, so no statement
// grows an unbounded ANY array, and the counts of every chunk are summed.
func TestExecDeletesChunksAtTheUpsertBatchSize(t *testing.T) {
	const total = 2*upsertBatchSize + 7
	rows := make([][]string, total)
	for i := range rows {
		rows[i] = []string{"github_actions", fmt.Sprint(i), "1", "1", "2026-12-13T05:00:00Z"}
	}
	exec := &recordingExecutor{}
	deleted, err := execDeletes(context.Background(), exec, cicdRunsSpec, "scope", rows)
	if err != nil {
		t.Fatalf("execDeletes: %v", err)
	}
	if deleted != total {
		t.Fatalf("deleted = %d, want %d", deleted, total)
	}
	want := []int{upsertBatchSize, upsertBatchSize, 7}
	if fmt.Sprint(exec.batches) != fmt.Sprint(want) {
		t.Fatalf("statement batch sizes = %v, want %v", exec.batches, want)
	}
}
