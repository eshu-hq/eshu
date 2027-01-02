// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic_test

import (
	"context"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type recordingExecutor struct {
	calls []sourcecypher.Statement
	err   error
}

func (r *recordingExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	r.calls = append(r.calls, stmt)
	return r.err
}

type recordingGroupExecutor struct {
	executeCalls []sourcecypher.Statement
	groupCalls   [][]sourcecypher.Statement
	executeErr   error
	groupErr     error
}

func (r *recordingGroupExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	r.executeCalls = append(r.executeCalls, stmt)
	return r.executeErr
}

func (r *recordingGroupExecutor) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	cloned := make([]sourcecypher.Statement, len(stmts))
	copy(cloned, stmts)
	r.groupCalls = append(r.groupCalls, cloned)
	return r.groupErr
}

type noopGroupExecutor struct{}

func (noopGroupExecutor) Execute(context.Context, sourcecypher.Statement) error { return nil }

func (noopGroupExecutor) ExecuteGroup(context.Context, []sourcecypher.Statement) error { return nil }

type echoingExistenceReader struct {
	existing map[any]bool
	err      error
	calls    []struct {
		cypher string
		params map[string]any
	}
}

func (r *echoingExistenceReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	r.calls = append(r.calls, struct {
		cypher string
		params map[string]any
	}{cypher: cypher, params: params})
	if r.err != nil {
		return nil, r.err
	}
	candidates, _ := params["candidate_ids"].([]any)
	rows := make([]map[string]any, 0, len(candidates))
	for _, candidate := range candidates {
		if r.existing != nil && !r.existing[candidate] {
			continue
		}
		rows = append(rows, map[string]any{"existing_id": candidate})
	}
	return rows, nil
}
