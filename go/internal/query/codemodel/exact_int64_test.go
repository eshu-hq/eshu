// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codemodel

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/code"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// staticCodeFlowReader serves one canned result set to the code-flow store.
type staticCodeFlowReader struct {
	rows *fake.Rows
}

func (r staticCodeFlowReader) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return r.rows, nil
}

// TestListCodeFlowPreservesExactInt64LineNumber proves the persisted-fact
// payload decode keeps a >2^53 line_number exact through IntVal instead of
// rounding it through float64 (9007199254740993 -> 9007199254740992).
func TestListCodeFlowPreservesExactInt64LineNumber(t *testing.T) {
	t.Parallel()

	const wantLine = 9007199254740993
	raw := []byte(`{"repo_id":"repo-1","function_name":"F","line_number":9007199254740993}`)
	rows := &fake.Rows{Data: [][]any{{
		"fact-1", "gen-1", code.DataflowFunctionFactKind,
		time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), raw,
	}}}
	store := NewPostgresCodeFlowStoreWithReadStore(staticCodeFlowReader{rows: rows})
	model, err := store.ListCodeFlow(t.Context(), CodeFlowFilter{
		Kind:   CodeFlowKindReachingDef,
		RepoID: "repo-1",
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("ListCodeFlow() error = %v", err)
	}
	if len(model.Functions) != 1 {
		t.Fatalf("ListCodeFlow() functions = %d, want 1", len(model.Functions))
	}
	if got := model.Functions[0].LineNumber; got != wantLine {
		t.Fatalf("LineNumber = %d, want %d", got, wantLine)
	}
}
