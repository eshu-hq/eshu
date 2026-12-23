// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import "testing"

// TestDecodeKubernetesCorrelationRowPreservesExactInt64 proves a numeric
// workload_uid above 2^53 renders exactly through StringVal instead of the
// float64 scientific form a plain json.Unmarshal produces.
func TestDecodeKubernetesCorrelationRowPreservesExactInt64(t *testing.T) {
	t.Parallel()

	row, err := decodeKubernetesCorrelationRow("fact-1", []byte(`{"cluster_id":"c1","workload_uid":9007199254740993}`))
	if err != nil {
		t.Fatalf("decodeKubernetesCorrelationRow() error = %v", err)
	}
	if row.WorkloadUID != "9007199254740993" {
		t.Fatalf("WorkloadUID = %q, want %q", row.WorkloadUID, "9007199254740993")
	}
}
