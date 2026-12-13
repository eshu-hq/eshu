// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import "testing"

// TestBuildReadsRemoteStateRowsCarriesResolutionMode pins issue #12701: a
// read resolved through the unique-key fallback keeps that mode on its
// READS_REMOTE_STATE row, and a read with no mode keeps the historical
// locator_hash_exact default.
func TestBuildReadsRemoteStateRowsCarriesResolutionMode(t *testing.T) {
	t.Parallel()

	rows, ambiguous, unresolved := buildReadsRemoteStateRows([]RemoteStateReadEvidence{
		{StateResourceUID: "tsr-exact", TargetBackendUID: "tb-1", BackendKind: "s3", LocatorHash: "h1"},
		{StateResourceUID: "tsr-key", TargetBackendUID: "tb-2", BackendKind: "s3", LocatorHash: "h2", ResolutionMode: "unique_key_fallback"},
	})
	if ambiguous != 0 || unresolved != 0 || len(rows) != 2 {
		t.Fatalf("rows=%d ambiguous=%d unresolved=%d, want 2/0/0", len(rows), ambiguous, unresolved)
	}
	want := map[string]string{"tsr-exact": "locator_hash_exact", "tsr-key": "unique_key_fallback"}
	for _, row := range rows {
		source, _ := row["source_uid"].(string)
		if got := row["resolution_mode"]; got != want[source] {
			t.Fatalf("row %q resolution_mode = %#v, want %q", source, got, want[source])
		}
	}
}
