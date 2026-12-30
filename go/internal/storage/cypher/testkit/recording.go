// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testkit

import (
	"context"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// RecordingExecutor records single-statement and counted-write executions for
// unit tests across storage/cypher leaf packages.
type RecordingExecutor struct {
	Calls     []sourcecypher.Statement
	ErrAtCall error

	ReadCalls      []sourcecypher.Statement
	ReadCandidates []string
	ReadConnected  map[string]bool
	ReadErr        error
}

// Execute records statement and returns ErrAtCall when set.
func (r *RecordingExecutor) Execute(_ context.Context, statement sourcecypher.Statement) error {
	r.Calls = append(r.Calls, statement)
	if r.ErrAtCall != nil {
		return r.ErrAtCall
	}
	return nil
}

// ExecuteCountedWrite mirrors Execute with a full matched count matching the
// statement's UNWIND row count.
func (r *RecordingExecutor) ExecuteCountedWrite(_ context.Context, statement sourcecypher.Statement) (int64, error) {
	r.Calls = append(r.Calls, statement)
	if r.ErrAtCall != nil {
		return 0, r.ErrAtCall
	}
	rows, _ := sourcecypher.StatementRowsCount(statement)
	return int64(rows), nil
}

// Run implements the reader seam for orphan-cleanup retract tests.
func (r *RecordingExecutor) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	r.ReadCalls = append(r.ReadCalls, sourcecypher.Statement{Cypher: cypher, Parameters: params})
	if r.ReadErr != nil {
		return nil, r.ReadErr
	}
	if keys, ok := params["keys"].([]string); ok {
		rows := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			if r.ReadConnected[k] {
				rows = append(rows, map[string]any{"key": k})
			}
		}
		return rows, nil
	}
	rows := make([]map[string]any, 0, len(r.ReadCandidates))
	for _, k := range r.ReadCandidates {
		rows = append(rows, map[string]any{"key": k})
	}
	return rows, nil
}

// RecordingGroupExecutor records both single-statement Execute calls and
// grouped ExecuteGroup calls.
type RecordingGroupExecutor struct {
	ExecuteCalls []sourcecypher.Statement
	GroupCalls   [][]sourcecypher.Statement
}

// Execute records one single-statement call.
func (r *RecordingGroupExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	r.ExecuteCalls = append(r.ExecuteCalls, stmt)
	return nil
}

// ExecuteGroup records a cloned copy of one statement group.
func (r *RecordingGroupExecutor) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	cloned := make([]sourcecypher.Statement, len(stmts))
	copy(cloned, stmts)
	r.GroupCalls = append(r.GroupCalls, cloned)
	return nil
}

// NoopGroupExecutor is a no-op executor for benchmarks that implements
// Executor, GroupExecutor, and CountedWriteGroupExecutor.
type NoopGroupExecutor struct{}

// Execute is a no-op.
func (NoopGroupExecutor) Execute(_ context.Context, _ sourcecypher.Statement) error { return nil }

// ExecuteGroup is a no-op.
func (NoopGroupExecutor) ExecuteGroup(_ context.Context, _ []sourcecypher.Statement) error {
	return nil
}

// ExecuteCountedWriteGroup reports every submitted row as matched.
func (NoopGroupExecutor) ExecuteCountedWriteGroup(_ context.Context, stmts []sourcecypher.Statement) ([]int64, error) {
	counts := make([]int64, 0, len(stmts))
	for _, stmt := range stmts {
		rows, _ := sourcecypher.StatementRowsCount(stmt)
		counts = append(counts, int64(rows))
	}
	return counts, nil
}
