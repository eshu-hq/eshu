// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import "testing"

// TestDecodeFindingRowPreservesExactInt64 proves a reachability trace_count
// above 2^53 stays exact through intPointerVal instead of rounding through
// the float64 a plain json.Unmarshal produces.
func TestDecodeFindingRowPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantTraces = 9007199254740993
	raw := []byte(`{"cve_id":"CVE-2026-0001","reachability":{"state":"reachable","trace_count":9007199254740993}}`)
	row, err := DecodeFindingRow("fact-1", "reported", raw)
	if err != nil {
		t.Fatalf("DecodeFindingRow() error = %v", err)
	}
	if row.Reachability == nil {
		t.Fatal("Reachability = nil, want decoded reachability")
	}
	if row.Reachability.TraceCount == nil || *row.Reachability.TraceCount != wantTraces {
		t.Fatalf("TraceCount = %v, want %d", row.Reachability.TraceCount, wantTraces)
	}
}
