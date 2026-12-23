// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import "testing"

// TestDecodeRunCorrelationRowPreservesExactInt64 proves a numeric run_id
// above 2^53 renders exactly through StringVal instead of the float64
// scientific form (9.007199254740992e+15) a plain json.Unmarshal produces.
func TestDecodeRunCorrelationRowPreservesExactInt64(t *testing.T) {
	t.Parallel()

	row, err := decodeRunCorrelationRow("fact-1", []byte(`{"provider":"github","run_id":9007199254740993}`))
	if err != nil {
		t.Fatalf("decodeRunCorrelationRow() error = %v", err)
	}
	if row.RunID != "9007199254740993" {
		t.Fatalf("RunID = %q, want %q", row.RunID, "9007199254740993")
	}
}
