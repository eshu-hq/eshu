// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secrets

import "testing"

// TestDecodeTrustChainRowPreservesExactInt64 proves a numeric
// workload_object_id above 2^53 renders exactly through StringVal instead
// of the float64 scientific form a plain json.Unmarshal produces.
func TestDecodeTrustChainRowPreservesExactInt64(t *testing.T) {
	t.Parallel()

	row, err := decodeSecretsIAMIdentityTrustChainRow(
		"fact-1",
		[]byte(`{"state":"complete","workload_object_id":9007199254740993}`),
		"role", "mount", nil,
	)
	if err != nil {
		t.Fatalf("decodeSecretsIAMIdentityTrustChainRow() error = %v", err)
	}
	if row.WorkloadObjectID != "9007199254740993" {
		t.Fatalf("WorkloadObjectID = %q, want %q", row.WorkloadObjectID, "9007199254740993")
	}
}
