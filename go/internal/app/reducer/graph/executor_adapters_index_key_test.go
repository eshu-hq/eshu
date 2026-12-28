// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"strings"
	"testing"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
)

// TestReducerCypherExecutorSkipsOversizedIndexKeys covers the one reducer
// write chain with no sourcecypher.InstrumentedExecutor: the workload and
// platform materializers. An oversized Workload.id row must not reach the
// backend, and the rest of the batch must (#7058). It exercises both the
// legacy ExecuteCypher/ExecuteCypherGroup entry points and the live
// Execute/ExecuteGroup contractwrite entry points the Layer 0 materializer
// uses: every path must guard.
func TestReducerCypherExecutorSkipsOversizedIndexKeys(t *testing.T) {
	t.Parallel()

	session := &runCypherOnlySession{}
	exec := NewReducerCypherExecutor(session, nil)
	cypher := "UNWIND $rows AS row\nMERGE (w:Workload {id: row.workload_id})\nSET w.name = row.name"
	big := strings.Repeat("w", 9000)
	rows := []map[string]any{
		{"workload_id": "workload:ok", "name": "ok"},
		{"workload_id": big, "name": "big"},
	}
	if err := exec.ExecuteCypher(context.Background(), cypher, map[string]any{"rows": rows}); err != nil {
		t.Fatalf("ExecuteCypher() error = %v", err)
	}
	if err := exec.ExecuteCypherGroup(context.Background(), []contractwrite.Statement{
		{Cypher: cypher, Parameters: map[string]any{"rows": rows}},
		{Cypher: "MERGE (w:Workload {id: $id})", Parameters: map[string]any{"id": big}},
	}); err != nil {
		t.Fatalf("ExecuteCypherGroup() error = %v", err)
	}
	if err := exec.Execute(context.Background(), contractwrite.Statement{
		Operation:  contractwrite.OperationCanonicalUpsert,
		Cypher:     cypher,
		Parameters: map[string]any{"rows": rows},
	}); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if err := exec.ExecuteGroup(context.Background(), []contractwrite.Statement{
		{
			Operation:  contractwrite.OperationCanonicalUpsert,
			Cypher:     cypher,
			Parameters: map[string]any{"rows": rows},
		},
		{
			Operation:  contractwrite.OperationCanonicalUpsert,
			Cypher:     "MERGE (w:Workload {id: $id})",
			Parameters: map[string]any{"id": big},
		},
	}); err != nil {
		t.Fatalf("ExecuteGroup() error = %v", err)
	}
	if len(session.calls) != 4 {
		t.Fatalf("runner calls = %d, want 4 (one guarded write per entry point; scalar oversized members skipped)", len(session.calls))
	}
	for _, call := range session.calls {
		got := call.Parameters["rows"].([]map[string]any)
		if len(got) != 1 || got[0]["workload_id"] != "workload:ok" {
			t.Fatalf("rows reaching the runner = %v, want only workload:ok", got)
		}
	}
}
