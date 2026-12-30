// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

func TestEdgeWriterRetractEdgesPropagatesExecutorError(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{errAtCall: errors.New("connection refused")}
	writer := NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{IntentID: "i1", RepositoryID: "repo-a", Payload: map[string]any{"repo_id": "repo-a"}},
	}

	err := writer.RetractEdges(context.Background(), reducercontract.DomainRepoDependency, rows, "finalization/workloads")
	if err == nil {
		t.Fatal("RetractEdges() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("error = %q, want executor error propagated", err.Error())
	}
}

func TestEdgeWriterRequiresExecutor(t *testing.T) {
	t.Parallel()

	writer := NewEdgeWriter(nil, 0)

	rows := []sharedintent.Row{
		{IntentID: "i1", RepositoryID: "repo-a", Payload: map[string]any{"repo_id": "repo-a", "target_repo_id": "repo-b"}},
	}

	_, err := writer.WriteEdges(context.Background(), reducercontract.DomainRepoDependency, rows, "finalization/workloads")
	if err == nil {
		t.Fatal("WriteEdges() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "executor is required") {
		t.Fatalf("error = %q, want 'executor is required'", err.Error())
	}
}

func TestBatchedWriteEdgesRespectsBatchSize(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewEdgeWriter(executor, 2) // batch size = 2

	rows := []sharedintent.Row{
		{IntentID: "i1", RepositoryID: "r1", Payload: map[string]any{"repo_id": "r1", "target_repo_id": "r2"}},
		{IntentID: "i2", RepositoryID: "r1", Payload: map[string]any{"repo_id": "r1", "target_repo_id": "r3"}},
		{IntentID: "i3", RepositoryID: "r1", Payload: map[string]any{"repo_id": "r1", "target_repo_id": "r4"}},
		{IntentID: "i4", RepositoryID: "r1", Payload: map[string]any{"repo_id": "r1", "target_repo_id": "r5"}},
		{IntentID: "i5", RepositoryID: "r1", Payload: map[string]any{"repo_id": "r1", "target_repo_id": "r6"}},
	}

	_, err := writer.WriteEdges(context.Background(), reducercontract.DomainRepoDependency, rows, "finalization/workloads")
	if err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	// 5 rows at batch_size=2 → 3 batches (2, 2, 1)
	if got, want := len(executor.calls), 3; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	// First two batches have 2 rows each
	for i := 0; i < 2; i++ {
		batchRows := executor.calls[i].Parameters["rows"].([]map[string]any)
		if got, want := len(batchRows), 2; got != want {
			t.Fatalf("batch %d rows = %d, want %d", i, got, want)
		}
	}
	// Last batch has 1 row
	lastRows := executor.calls[2].Parameters["rows"].([]map[string]any)
	if got, want := len(lastRows), 1; got != want {
		t.Fatalf("last batch rows = %d, want %d", got, want)
	}
}

func TestBatchedWriteEdgesDefaultBatchSize(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewEdgeWriter(executor, 0) // uses DefaultBatchSize (500)

	// Create 1000 rows — should produce 2 batches of 500
	rows := make([]sharedintent.Row, 1000)
	for i := range rows {
		rows[i] = sharedintent.Row{
			IntentID:     fmt.Sprintf("i%d", i),
			RepositoryID: "r1",
			Payload:      map[string]any{"repo_id": "r1", "target_repo_id": fmt.Sprintf("r%d", i+2)},
		}
	}

	_, err := writer.WriteEdges(context.Background(), reducercontract.DomainRepoDependency, rows, "finalization/workloads")
	if err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if got, want := len(executor.calls), 2; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
}

func TestBatchedWriteEdgesSkipsEmptyRequiredFields(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		// Valid row
		{IntentID: "i1", RepositoryID: "r1", Payload: map[string]any{"repo_id": "r1", "target_repo_id": "r2"}},
		// Missing repo_id — should be skipped
		{IntentID: "i2", RepositoryID: "r1", Payload: map[string]any{"repo_id": "", "target_repo_id": "r3"}},
		// Missing target_repo_id — should be skipped
		{IntentID: "i3", RepositoryID: "r1", Payload: map[string]any{"repo_id": "r1", "target_repo_id": ""}},
		// Valid row
		{IntentID: "i4", RepositoryID: "r1", Payload: map[string]any{"repo_id": "r1", "target_repo_id": "r4"}},
	}

	_, err := writer.WriteEdges(context.Background(), reducercontract.DomainRepoDependency, rows, "finalization/workloads")
	if err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if got, want := len(executor.calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	batchRows := executor.calls[0].Parameters["rows"].([]map[string]any)
	if got, want := len(batchRows), 2; got != want {
		t.Fatalf("batch rows = %d, want %d (invalid rows filtered)", got, want)
	}
}

// TestBatchedWriteEdgesAllRowsInvalidFailsIntent used to assert this case was a
// silent no-op. It is not: no edge is written, so reporting success completes
// the intent for work that never happened (#5984).
func TestBatchedWriteEdgesAllRowsInvalidFailsIntent(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{IntentID: "i1", RepositoryID: "r1", Payload: map[string]any{"repo_id": "", "target_repo_id": ""}},
		{IntentID: "i2", RepositoryID: "r1", Payload: map[string]any{}},
	}

	report, err := writer.WriteEdges(context.Background(), reducercontract.DomainRepoDependency, rows, "finalization/workloads")
	assertAllRowsUnroutable(t, report, err, len(executor.calls), reducercontract.DomainRepoDependency, 2)
}

func TestEdgeWriterWriteEdgesCodeCallsChunkManagedGroups(t *testing.T) {
	t.Parallel()

	executor := &recordingGroupExecutor{}
	writer := NewEdgeWriter(executor, 500)
	writer.CodeCallBatchSize = 2
	writer.CodeCallGroupBatchSize = 1

	rows := []sharedintent.Row{
		{IntentID: "i1", RepositoryID: "repo-a", Payload: map[string]any{"caller_entity_id": "caller-1", "callee_entity_id": "callee-1"}},
		{IntentID: "i2", RepositoryID: "repo-a", Payload: map[string]any{"caller_entity_id": "caller-2", "callee_entity_id": "callee-2"}},
		{IntentID: "i3", RepositoryID: "repo-a", Payload: map[string]any{"caller_entity_id": "caller-3", "callee_entity_id": "callee-3"}},
	}

	if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainCodeCalls, rows, "parser/code-calls"); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if got, want := len(executor.groupCalls), 2; got != want {
		t.Fatalf("ExecuteGroup calls = %d, want %d", got, want)
	}
	if got, want := len(executor.groupCalls[0]), 1; got != want {
		t.Fatalf("len(groupCalls[0]) = %d, want %d", got, want)
	}
	if got, want := len(executor.groupCalls[1]), 1; got != want {
		t.Fatalf("len(groupCalls[1]) = %d, want %d", got, want)
	}
	firstBatchRows := executor.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	if got, want := len(firstBatchRows), 2; got != want {
		t.Fatalf("len(first batch rows) = %d, want %d", got, want)
	}
	secondBatchRows := executor.groupCalls[1][0].Parameters["rows"].([]map[string]any)
	if got, want := len(secondBatchRows), 1; got != want {
		t.Fatalf("len(second batch rows) = %d, want %d", got, want)
	}
}

func TestEdgeWriterWriteEdgesNonCodeCallsKeepSingleManagedGroup(t *testing.T) {
	t.Parallel()

	executor := &recordingGroupExecutor{}
	writer := NewEdgeWriter(executor, 2)
	writer.CodeCallBatchSize = 1
	writer.CodeCallGroupBatchSize = 1

	rows := []sharedintent.Row{
		{IntentID: "i1", RepositoryID: "r1", Payload: map[string]any{"repo_id": "r1", "target_repo_id": "r2"}},
		{IntentID: "i2", RepositoryID: "r1", Payload: map[string]any{"repo_id": "r1", "target_repo_id": "r3"}},
		{IntentID: "i3", RepositoryID: "r1", Payload: map[string]any{"repo_id": "r1", "target_repo_id": "r4"}},
	}

	if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainRepoDependency, rows, "finalization/workloads"); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if got, want := len(executor.groupCalls), 1; got != want {
		t.Fatalf("ExecuteGroup calls = %d, want %d", got, want)
	}
	if got, want := len(executor.groupCalls[0]), 2; got != want {
		t.Fatalf("len(groupCalls[0]) = %d, want %d statements", got, want)
	}
}

func TestEdgeWriterWriteEdgesInheritanceChunkManagedGroups(t *testing.T) {
	t.Parallel()

	executor := &recordingGroupExecutor{}
	writer := NewEdgeWriter(executor, 2)
	writer.InheritanceGroupBatchSize = 1

	rows := []sharedintent.Row{
		{
			IntentID:     "i1",
			RepositoryID: "repo-a",
			Payload: map[string]any{
				"child_entity_id":   "entity:class:child-1",
				"parent_entity_id":  "entity:class:parent-1",
				"repo_id":           "repo-a",
				"relationship_type": "INHERITS",
			},
		},
		{
			IntentID:     "i2",
			RepositoryID: "repo-a",
			Payload: map[string]any{
				"child_entity_id":   "entity:class:child-2",
				"parent_entity_id":  "entity:class:parent-2",
				"repo_id":           "repo-a",
				"relationship_type": "INHERITS",
			},
		},
		{
			IntentID:     "i3",
			RepositoryID: "repo-a",
			Payload: map[string]any{
				"child_entity_id":   "entity:class:child-3",
				"parent_entity_id":  "entity:class:parent-3",
				"repo_id":           "repo-a",
				"relationship_type": "INHERITS",
			},
		},
	}

	if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainInheritanceEdges, rows, "reducer/inheritance"); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if got, want := len(executor.groupCalls), 2; got != want {
		t.Fatalf("ExecuteGroup calls = %d, want %d", got, want)
	}
	if got, want := len(executor.groupCalls[0]), 1; got != want {
		t.Fatalf("len(groupCalls[0]) = %d, want %d", got, want)
	}
	if got, want := len(executor.groupCalls[1]), 1; got != want {
		t.Fatalf("len(groupCalls[1]) = %d, want %d", got, want)
	}
	firstBatchRows := executor.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	if got, want := len(firstBatchRows), 2; got != want {
		t.Fatalf("len(first batch rows) = %d, want %d", got, want)
	}
	secondBatchRows := executor.groupCalls[1][0].Parameters["rows"].([]map[string]any)
	if got, want := len(secondBatchRows), 1; got != want {
		t.Fatalf("len(second batch rows) = %d, want %d", got, want)
	}
}

func TestEdgeWriterWriteEdgesSQLRelationshipsChunkManagedGroups(t *testing.T) {
	t.Parallel()

	executor := &recordingGroupExecutor{}
	writer := NewEdgeWriter(executor, 2)
	writer.SQLRelationshipGroupBatchSize = 1

	rows := []sharedintent.Row{
		{
			IntentID:     "i1",
			RepositoryID: "repo-a",
			Payload: map[string]any{
				"source_entity_id":  "entity:sql:view:1",
				"target_entity_id":  "entity:sql:table:1",
				"repo_id":           "repo-a",
				"relationship_type": "HAS_COLUMN",
			},
		},
		{
			IntentID:     "i2",
			RepositoryID: "repo-a",
			Payload: map[string]any{
				"source_entity_id":  "entity:sql:view:2",
				"target_entity_id":  "entity:sql:table:2",
				"repo_id":           "repo-a",
				"relationship_type": "HAS_COLUMN",
			},
		},
		{
			IntentID:     "i3",
			RepositoryID: "repo-a",
			Payload: map[string]any{
				"source_entity_id":  "entity:sql:view:3",
				"target_entity_id":  "entity:sql:table:3",
				"repo_id":           "repo-a",
				"relationship_type": "HAS_COLUMN",
			},
		},
	}

	if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainSQLRelationships, rows, "reducer/sql-relationships"); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if got, want := len(executor.groupCalls), 2; got != want {
		t.Fatalf("ExecuteGroup calls = %d, want %d", got, want)
	}
	if got, want := len(executor.groupCalls[0]), 1; got != want {
		t.Fatalf("len(groupCalls[0]) = %d, want %d", got, want)
	}
	if got, want := len(executor.groupCalls[1]), 1; got != want {
		t.Fatalf("len(groupCalls[1]) = %d, want %d", got, want)
	}
	firstBatchRows := executor.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	if got, want := len(firstBatchRows), 2; got != want {
		t.Fatalf("len(first batch rows) = %d, want %d", got, want)
	}
	secondBatchRows := executor.groupCalls[1][0].Parameters["rows"].([]map[string]any)
	if got, want := len(secondBatchRows), 1; got != want {
		t.Fatalf("len(second batch rows) = %d, want %d", got, want)
	}
}
