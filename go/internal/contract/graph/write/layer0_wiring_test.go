// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package write

import "testing"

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
	if IsWorkloadRunsOnReplayGroup(nil) {
		t.Fatalf("IsWorkloadRunsOnReplayGroup(nil) must be false")
	}
}
