// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion/reopen"
)

// fifoExecQueryer is a minimal ExecQueryer that answers QueryContext calls
// from a strict FIFO queue with no query-text special-casing. It exists
// because the shared fakeExecQueryer unconditionally intercepts
// LookupDeferredBackfillPartitionMemosQuery and always answers "no memo rows"
// independent of staged responses.
type fifoExecQueryer struct {
	responses []queueFakeRows
}

func (f *fifoExecQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("fifoExecQueryer: unexpected ExecContext")
}

func (f *fifoExecQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	if len(f.responses) == 0 {
		return nil, errors.New("fifoExecQueryer: no more staged responses")
	}
	rows := f.responses[0]
	f.responses = f.responses[1:]
	if rows.err != nil {
		return nil, rows.err
	}
	return &rows, nil
}

// TestListSucceededDeploymentMappingWorkItemsQueryIncludesPartitionColumns
// locks the schema-shape change (issue #4770): the reopen listing query MUST
// select scope_id and generation_id alongside work_item_id so the reopen
// partition-memo gate can key on the work item's partition — fact_work_items
// already carries both columns directly on the row. It also pins the #7637
// replay floor fragments the listing composes from the shared fragments.
func TestListSucceededDeploymentMappingWorkItemsQueryIncludesPartitionColumns(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"SELECT work.work_item_id, work.scope_id, work.generation_id",
		"FROM fact_work_items AS work",
		"domain = 'deployment_mapping'",
		"status = 'succeeded'",
		"WITH scope_replay_floor AS MATERIALIZED",
		"work_generation.status <> 'failed'",
		">= (floor.floor_ingested_at, floor.floor_generation_id)",
	} {
		if !strings.Contains(listSucceededDeploymentMappingWorkItemsQuery, want) {
			t.Fatalf("listSucceededDeploymentMappingWorkItemsQuery missing %q:\n%s", want, listSucceededDeploymentMappingWorkItemsQuery)
		}
	}
}

// TestListSucceededCodeImportRepoEdgeWorkItemsQueryIncludesPartitionColumns is
// the code_import_repo_edge sibling of the schema-shape lock above.
func TestListSucceededCodeImportRepoEdgeWorkItemsQueryIncludesPartitionColumns(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"SELECT work.work_item_id, work.scope_id, work.generation_id",
		"FROM fact_work_items AS work",
		"domain = 'code_import_repo_edge'",
		"status = 'succeeded'",
		"WITH scope_replay_floor AS MATERIALIZED",
		"work_generation.status <> 'failed'",
		">= (floor.floor_ingested_at, floor.floor_generation_id)",
	} {
		if !strings.Contains(listSucceededCodeImportRepoEdgeWorkItemsQuery, want) {
			t.Fatalf("listSucceededCodeImportRepoEdgeWorkItemsQuery missing %q:\n%s", want, listSucceededCodeImportRepoEdgeWorkItemsQuery)
		}
	}
}

// TestListSucceededDeploymentMappingWorkItemsScansPartitionColumns proves
// listSucceededDeploymentMappingWorkItems (the Go scan side) actually reads
// back the scope_id/generation_id columns into reopen.WorkItemRef.Partition,
// not just that the query text asks for them.
func TestListSucceededDeploymentMappingWorkItemsScansPartitionColumns(t *testing.T) {
	t.Parallel()

	queryer := &fifoExecQueryer{
		responses: []queueFakeRows{
			{rows: [][]any{{"work-1", "scope-a", "gen-a"}}},
		},
	}
	items, err := listSucceededDeploymentMappingWorkItems(context.Background(), queryer)
	if err != nil {
		t.Fatalf("listSucceededDeploymentMappingWorkItems() error = %v, want nil", err)
	}
	want := []reopen.WorkItemRef{
		{WorkItemID: "work-1", Partition: backfill.ScopeGenerationPartition{ScopeID: "scope-a", GenerationID: "gen-a"}},
	}
	if len(items) != 1 || items[0] != want[0] {
		t.Fatalf("listSucceededDeploymentMappingWorkItems() = %+v, want %+v", items, want)
	}
}

// TestListSucceededCodeImportRepoEdgeWorkItemsScansPartitionColumns is the
// code_import_repo_edge sibling of the scan proof above.
func TestListSucceededCodeImportRepoEdgeWorkItemsScansPartitionColumns(t *testing.T) {
	t.Parallel()

	queryer := &fifoExecQueryer{
		responses: []queueFakeRows{
			{rows: [][]any{{"work-2", "scope-b", "gen-b"}}},
		},
	}
	items, err := listSucceededCodeImportRepoEdgeWorkItems(context.Background(), queryer)
	if err != nil {
		t.Fatalf("listSucceededCodeImportRepoEdgeWorkItems() error = %v, want nil", err)
	}
	want := []reopen.WorkItemRef{
		{WorkItemID: "work-2", Partition: backfill.ScopeGenerationPartition{ScopeID: "scope-b", GenerationID: "gen-b"}},
	}
	if len(items) != 1 || items[0] != want[0] {
		t.Fatalf("listSucceededCodeImportRepoEdgeWorkItems() = %+v, want %+v", items, want)
	}
}
