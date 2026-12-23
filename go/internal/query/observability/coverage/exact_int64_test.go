// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import "testing"

// TestDecodeCoverageCorrelationRowPreservesExactInt64 proves a numeric
// target_uid above 2^53 renders exactly through StringVal instead of the
// float64 scientific form a plain json.Unmarshal produces.
func TestDecodeCoverageCorrelationRowPreservesExactInt64(t *testing.T) {
	t.Parallel()

	row, err := decodeObservabilityCoverageCorrelationRow("fact-1", []byte(`{"provider":"grafana","target_uid":9007199254740993}`))
	if err != nil {
		t.Fatalf("decodeObservabilityCoverageCorrelationRow() error = %v", err)
	}
	if row.TargetUID != "9007199254740993" {
		t.Fatalf("TargetUID = %q, want %q", row.TargetUID, "9007199254740993")
	}
}
