// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"testing"
)

// TestWriteReadsRemoteStateEdgesAcceptsUniqueKeyFallback pins issue #12701:
// a remote-state read resolved through the unique (backend_kind, key)
// fallback is a legal READS_REMOTE_STATE resolution_mode, while an unknown
// mode still fails closed.
func TestWriteReadsRemoteStateEdgesAcceptsUniqueKeyFallback(t *testing.T) {
	t.Parallel()

	writer := NewCrossStackEdgeWriter(&recordingGroupExecutor{}, 100)
	row := map[string]any{
		"source_uid":      "tsr-rs-1",
		"target_uid":      "tb-net",
		"backend_kind":    "s3",
		"locator_hash":    "hash-net",
		"output_names":    []string{"vpc_id"},
		"resolution_mode": "unique_key_fallback",
	}
	if err := writer.WriteReadsRemoteStateEdges(context.Background(), []map[string]any{row},
		"aws:111:us-east-1", "gen-1", EvidenceSourceCrossStack); err != nil {
		t.Fatalf("WriteReadsRemoteStateEdges(unique_key_fallback) error = %v", err)
	}
	row["resolution_mode"] = "key_guess"
	if err := writer.WriteReadsRemoteStateEdges(context.Background(), []map[string]any{row},
		"aws:111:us-east-1", "gen-1", EvidenceSourceCrossStack); err == nil {
		t.Fatal("WriteReadsRemoteStateEdges(key_guess) error = nil, want rejection")
	}
}
