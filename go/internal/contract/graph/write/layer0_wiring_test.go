// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package write

import (
	"context"
	"testing"
)

func TestLayer0WriteContract(t *testing.T) {
	if DefaultBatchSize <= 0 {
		t.Fatalf("DefaultBatchSize must be positive, got %d", DefaultBatchSize)
	}
	if MatchedCountColumn == "" {
		t.Fatalf("MatchedCountColumn must not be empty")
	}
	if OperationUpsertNode == "" || OperationDeleteNode == "" {
		t.Fatalf("operation constants must not be empty")
	}
	if OperationUpsertNode == OperationDeleteNode {
		t.Fatalf("upsert and delete operations must differ")
	}
	if v, ok := CountProbeIntValue(int64(7)); !ok || v != 7 {
		t.Fatalf("CountProbeIntValue(int64(7)) = %d,%v, want 7,true", v, ok)
	}
	if _, ok := CountProbeIntValue("nope"); ok {
		t.Fatalf("CountProbeIntValue(string) must return ok=false")
	}
	if err := CountedWriteCounts([]Statement{{Operation: OperationUpsertNode}}, []int64{1}); err != nil {
		t.Fatalf("CountedWriteCounts valid = %v, want nil", err)
	}
	if err := CountedWriteCounts([]Statement{{}}, []int64{1, 2}); err == nil {
		t.Fatalf("CountedWriteCounts short slice must return error")
	}
	rec := Record{RecordID: "r1", Kind: "k", Attributes: map[string]string{"a": "b"}}
	cloned := rec.Clone()
	cloned.Attributes["a"] = "mutated"
	if rec.Attributes["a"] != "b" {
		t.Fatalf("Record.Clone must be copy-safe")
	}
	mat := Materialization{ScopeID: "s", GenerationID: "g"}
	if got := mat.ScopeGenerationKey(); got != "s:g" {
		t.Fatalf("ScopeGenerationKey = %q, want %q", got, "s:g")
	}
	w := &MemoryWriter{}
	res, err := w.Write(context.Background(), Materialization{ScopeID: "s", GenerationID: "g", Records: []Record{{RecordID: "r1"}}})
	if err != nil {
		t.Fatalf("MemoryWriter.Write = %v, want nil", err)
	}
	if res.RecordCount != 1 {
		t.Fatalf("MemoryWriter RecordCount = %d, want 1", res.RecordCount)
	}
	if IsWorkloadRunsOnReplayGroup(nil) {
		t.Fatalf("IsWorkloadRunsOnReplayGroup(nil) must be false")
	}
}
