// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"fmt"
	"testing"
	"time"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

type recordingGroupExecutor struct {
	executeCalls []sourcecypher.Statement
	groupCalls   [][]sourcecypher.Statement
}

func (r *recordingGroupExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	r.executeCalls = append(r.executeCalls, stmt)
	return nil
}

func (r *recordingGroupExecutor) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	cloned := make([]sourcecypher.Statement, len(stmts))
	copy(cloned, stmts)
	r.groupCalls = append(r.groupCalls, cloned)
	return nil
}

// ExecuteCountedWriteGroup mirrors ExecuteGroup with a full matched count
// per statement (#10938): the shared fake stands in for production grouped
// executors, which all report full matches on success. Tests that need a
// shortfall script their own fake.
func (r *recordingGroupExecutor) ExecuteCountedWriteGroup(_ context.Context, stmts []sourcecypher.Statement) ([]int64, error) {
	cloned := make([]sourcecypher.Statement, len(stmts))
	copy(cloned, stmts)
	r.groupCalls = append(r.groupCalls, cloned)
	counts := make([]int64, 0, len(stmts))
	for _, stmt := range stmts {
		rows, _ := sourcecypher.StatementRowsCount(stmt)
		counts = append(counts, int64(rows))
	}
	return counts, nil
}

func TestEdgeWriterSQLRelationshipSequentialWritesBypassManagedTransactions(t *testing.T) {
	t.Parallel()

	executor := &recordingGroupExecutor{}
	writer := NewEdgeWriter(executor, 0)
	writer.SQLRelationshipSequentialWrites = true
	rows := []sharedintent.Row{{
		IntentID:     "sql-edge",
		RepositoryID: "repo-a",
		Payload: map[string]any{
			"source_entity_id":   "sql:function",
			"source_entity_type": "SqlFunction",
			"target_entity_id":   "sql:table",
			"target_entity_type": "SqlTable",
			"relationship_type":  "WRITES_TO",
		},
	}}

	if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainSQLRelationships, rows, "test"); err != nil {
		t.Fatalf("WriteEdges: %v", err)
	}
	if len(executor.groupCalls) != 0 {
		t.Fatalf("ExecuteGroup calls = %d, want 0", len(executor.groupCalls))
	}
	if len(executor.executeCalls) != 1 {
		t.Fatalf("Execute calls = %d, want 1", len(executor.executeCalls))
	}
}

func TestEdgeWriterSQLRelationshipSequentialWritesPreserveWorkerConcurrency(t *testing.T) {
	t.Parallel()

	const writers = 2
	probe := &concurrencyProbeExecutor{release: make(chan struct{})}
	writer := NewEdgeWriter(probe, 0)
	writer.SQLRelationshipSequentialWrites = true
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		go func(i int) {
			row := sharedintent.Row{
				IntentID:     "sql-edge",
				RepositoryID: "repo-a",
				Payload: map[string]any{
					"source_entity_id":   fmt.Sprintf("sql:function:%c", 'a'+i),
					"source_entity_type": "SqlFunction",
					"target_entity_id":   "sql:table",
					"target_entity_type": "SqlTable",
					"relationship_type":  "WRITES_TO",
				},
			}
			_, writeErr := writer.WriteEdges(context.Background(), reducercontract.DomainSQLRelationships, []sharedintent.Row{row}, "test")
			errs <- writeErr
		}(i)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && probe.currentConcurrency() < writers {
		time.Sleep(time.Millisecond)
	}
	if got := probe.currentConcurrency(); got != writers {
		close(probe.release)
		t.Fatalf("concurrent auto-commit writes = %d, want %d", got, writers)
	}
	close(probe.release)
	for range writers {
		if err := <-errs; err != nil {
			t.Fatalf("WriteEdges: %v", err)
		}
	}
	if got := probe.peakConcurrency(); got != writers {
		t.Fatalf("peak concurrent auto-commit writes = %d, want %d", got, writers)
	}
}

func TestEdgeWriterSQLRelationshipDefaultUsesManagedTransactions(t *testing.T) {
	t.Parallel()

	executor := &recordingGroupExecutor{}
	writer := NewEdgeWriter(executor, 0)
	rows := []sharedintent.Row{{
		IntentID:     "sql-edge",
		RepositoryID: "repo-a",
		Payload: map[string]any{
			"source_entity_id":   "sql:function",
			"source_entity_type": "SqlFunction",
			"target_entity_id":   "sql:table",
			"target_entity_type": "SqlTable",
			"relationship_type":  "WRITES_TO",
		},
	}}

	if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainSQLRelationships, rows, "test"); err != nil {
		t.Fatalf("WriteEdges: %v", err)
	}
	if len(executor.executeCalls) != 0 {
		t.Fatalf("Execute calls = %d, want 0", len(executor.executeCalls))
	}
	if len(executor.groupCalls) != 1 {
		t.Fatalf("ExecuteGroup calls = %d, want 1", len(executor.groupCalls))
	}
}
