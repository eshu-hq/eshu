// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package write

import "testing"

func TestLayer0WriteContract(t *testing.T) {
	if DefaultBatchSize != 500 {
		t.Fatalf("DefaultBatchSize = %d, want 500", DefaultBatchSize)
	}
	if MatchedCountColumn != "matched" {
		t.Fatalf("MatchedCountColumn = %q, want %q", MatchedCountColumn, "matched")
	}
	if OperationUpsertNode != "upsert_node" {
		t.Fatalf("OperationUpsertNode = %q, want %q", OperationUpsertNode, "upsert_node")
	}
	if OperationDeleteNode != "delete_node" {
		t.Fatalf("OperationDeleteNode = %q, want %q", OperationDeleteNode, "delete_node")
	}
	if OperationCanonicalUpsert != "canonical_upsert" {
		t.Fatalf("OperationCanonicalUpsert = %q, want %q", OperationCanonicalUpsert, "canonical_upsert")
	}
	if OperationCanonicalRetract != "canonical_retract" {
		t.Fatalf("OperationCanonicalRetract = %q, want %q", OperationCanonicalRetract, "canonical_retract")
	}
	if OperationCanonicalProbe != "canonical_probe" {
		t.Fatalf("OperationCanonicalProbe = %q, want %q", OperationCanonicalProbe, "canonical_probe")
	}
	if OperationCanonicalCountProbe != "canonical_count_probe" {
		t.Fatalf("OperationCanonicalCountProbe = %q, want %q", OperationCanonicalCountProbe, "canonical_count_probe")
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
