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

func TestBuildReadsRemoteStateRowsNormalizesExactModePreservesIndexedAndFailsClosed(t *testing.T) {
	t.Parallel()

	rows, ambiguous, unresolved := buildReadsRemoteStateRows([]RemoteStateReadEvidence{
		{
			StateScopeID:     "state_snapshot:s3:qa-app",
			Lineage:          "lin-qa",
			Address:          `data.terraform_remote_state.stack_a["qa"]`,
			TargetBackendUID: "tb-qa-net",
			BackendKind:      "s3",
			LocatorHash:      "h-qa",
			ResolutionMode:   "exact_locator",
		},
		{
			StateScopeID:     "state_snapshot:s3:qa-app",
			Lineage:          "lin-qa",
			Address:          "data.terraform_remote_state.stack_a[0]",
			TargetBackendUID: "tb-qa-net",
			BackendKind:      "s3",
			LocatorHash:      "h-qa",
			ResolutionMode:   "unique_key_fallback",
		},
		{
			StateScopeID: "state_snapshot:s3:staging-app",
			Lineage:      "lin-staging",
			Address:      "data.terraform_remote_state.stack_a",
			Ambiguous:    true,
		},
		{
			StateScopeID: "state_snapshot:s3:dev-app",
			Lineage:      "lin-dev",
			Address:      "data.terraform_remote_state.stack_a",
			BackendKind:  "s3",
		},
	})
	if len(rows) != 2 || ambiguous != 1 || unresolved != 1 {
		t.Fatalf("rows=%d ambiguous=%d unresolved=%d, want 2/1/1", len(rows), ambiguous, unresolved)
	}
	if rows[0]["source_uid"] == rows[1]["source_uid"] {
		t.Fatalf("indexed remote state reads collided on source_uid %q", rows[0]["source_uid"])
	}
	if got := rows[0]["resolution_mode"]; got != "backend_config_exact" {
		t.Fatalf("rows[0].resolution_mode = %#v, want backend_config_exact", got)
	}
	if got := rows[1]["resolution_mode"]; got != "unique_key_fallback" {
		t.Fatalf("rows[1].resolution_mode = %#v, want unique_key_fallback", got)
	}
}
